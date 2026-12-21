package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/sorter"
)

type stdLogger struct{ l *slog.Logger }

func (s stdLogger) Info(msg string, kv ...any)  { s.l.Info(msg, kv...) }
func (s stdLogger) Error(msg string, kv ...any) { s.l.Error(msg, kv...) }

func main() {
	var (
		action     = flag.String("action", "once", "Action: generate-config, once, daemon (30s loop), or restore")
		configPath = flag.String("config", "sorter-config.json", "Path to sorter JSON config file")
		grafanaURL = flag.String("grafana-url", envOrDefault("GRAFANA_URL", "http://localhost:3002"), "Grafana base URL")
		promURL    = flag.String("prom-url", envOrDefault("PROMETHEUS_URL", "http://localhost:9090"), "Prometheus base URL")
		token      = flag.String("token", os.Getenv("GRAFANA_TOKEN"), "Grafana service account token")
		uid        = flag.String("uid", "", "Dashboard UID (for generate-config or restore)")
		apiMode    = flag.String("api-mode", string(dashboard.APIModeResourceV2), "API mode: resource-v2, resource-v1, legacy, auto")
		namespace  = flag.String("namespace", "default", "Grafana resource namespace")
		dryRun     = flag.Bool("dry-run", false, "Force dry-run (never writes to Grafana)")
		live       = flag.Bool("live", false, "Override config dryRun=false to allow live dashboard writes")
		backupFile   = flag.String("backup-file", "", "Optional file to write initial raw dashboard backup before running (single-dashboard)")
		backupDir    = flag.String("backup-dir", "", "Optional directory to store per-dashboard backups as backup-<uid>.json")
		appendCfg    = flag.Bool("append", false, "For generate-config: append or update dashboard UID in existing -config file")
		autoDiscover = flag.Bool("auto-discover", true, "Automatically add newly created Grafana v2 rows to the saved config")
	)
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	switch *action {
	case "generate-config":
		if err := runGenerateConfig(*grafanaURL, *promURL, *token, *namespace, *uid, dashboard.APIMode(*apiMode), *configPath, *appendCfg); err != nil {
			logger.Error("generate-config failed", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Wrote %s — review pinned rows / thresholds and test with -action once -dry-run\n", *configPath)

	case "once", "daemon":
		cfgBytes, err := os.ReadFile(*configPath)
		if err != nil {
			logger.Error("failed to read config", "path", *configPath, "error", err)
			os.Exit(1)
		}
		var fileCfg health.SorterFileConfig
		if err := json.Unmarshal(cfgBytes, &fileCfg); err != nil {
			logger.Error("invalid config JSON", "error", err)
			os.Exit(1)
		}
		if fileCfg.GrafanaURL == "" {
			fileCfg.GrafanaURL = *grafanaURL
		}
		if fileCfg.PrometheusURL == "" {
			fileCfg.PrometheusURL = *promURL
		}
		if fileCfg.Namespace == "" {
			fileCfg.Namespace = *namespace
		}

		promClient, err := health.NewPrometheusClient(health.PrometheusConfig{
			BaseURL: fileCfg.PrometheusURL,
			Timeout: 5 * time.Second,
		})
		if err != nil {
			logger.Error("prometheus client init failed", "error", err)
			os.Exit(1)
		}

		backups := dashboard.NewBackupStore()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		var cfgFileMu sync.Mutex
		syncConfigToDisk := func(updated health.DashboardSortConfig) error {
			return persistDashboardConfig(&cfgFileMu, *configPath, updated, fileCfg.GrafanaURL, fileCfg.PrometheusURL, fileCfg.Namespace)
		}

		if *action == "once" {
			for _, dCfg := range fileCfg.Dashboards {
				if *dryRun {
					dCfg.DryRun = true
				} else if *live {
					dCfg.DryRun = false
				}
				if dCfg.AutoDiscoverRows == nil {
					auto := *autoDiscover
					dCfg.AutoDiscoverRows = &auto
				}
				client, err := newDashClient(fileCfg, dCfg, *token)
				if err != nil {
					logger.Error("grafana client init failed", "uid", dCfg.UID, "error", err)
					os.Exit(1)
				}
				updater := dashboard.NewSafeUpdater(client, backups)
				if bPath := resolveBackupPath(*backupDir, *backupFile, dCfg.UID, len(fileCfg.Dashboards)); bPath != "" {
					if err := dumpBackupIfMissing(ctx, updater, backups, dCfg.UID, bPath, logger); err != nil {
						logger.Error("backup load/dump failed", "uid", dCfg.UID, "error", err)
						os.Exit(1)
					}
				}
				rep, err := sorter.RunOnceWithSync(ctx, updater, promClient, dCfg, syncConfigToDisk)
				enc := json.NewEncoder(os.Stdout)
				enc.SetIndent("", "  ")
				_ = enc.Encode(rep)
				if err != nil {
					os.Exit(1)
				}
			}
			return
		}

		// Daemon mode: start one 30-second scheduler per enabled dashboard.
		var managers []*sorter.SchedulerManager
		for _, dCfg := range fileCfg.Dashboards {
			if !dCfg.Enabled {
				continue
			}
			if *dryRun {
				dCfg.DryRun = true
			} else if *live {
				dCfg.DryRun = false
			}
			if dCfg.AutoDiscoverRows == nil {
				auto := *autoDiscover
				dCfg.AutoDiscoverRows = &auto
			}
			client, err := newDashClient(fileCfg, dCfg, *token)
			if err != nil {
				logger.Error("grafana client init failed", "uid", dCfg.UID, "error", err)
				os.Exit(1)
			}
			updater := dashboard.NewSafeUpdater(client, backups)
			if bPath := resolveBackupPath(*backupDir, *backupFile, dCfg.UID, len(fileCfg.Dashboards)); bPath != "" {
				if err := dumpBackupIfMissing(ctx, updater, backups, dCfg.UID, bPath, logger); err != nil {
					logger.Error("backup load/dump failed", "uid", dCfg.UID, "error", err)
					os.Exit(1)
				}
			}
			mgr := sorter.NewSchedulerManager(updater, promClient, stdLogger{l: logger})
			mgr.SetConfigSyncer(syncConfigToDisk)
			if err := mgr.Start(ctx, dCfg); err != nil {
				logger.Error("failed to start scheduler", "uid", dCfg.UID, "error", err)
				os.Exit(1)
			}
			managers = append(managers, mgr)
		}

		if len(managers) == 0 {
			logger.Info("no enabled dashboards in config; exiting")
			return
		}

		<-ctx.Done()
		logger.Info("shutdown signal received; stopping schedulers")
		for _, mgr := range managers {
			mgr.StopAll()
		}

	case "restore":
		if *backupFile == "" {
			logger.Error("restore requires -backup-file")
			os.Exit(2)
		}
		rawBackup, err := os.ReadFile(*backupFile)
		if err != nil {
			logger.Error("failed to read backup file", "path", *backupFile, "error", err)
			os.Exit(1)
		}
		client, err := dashboard.NewClient(dashboard.ClientConfig{
			BaseURL:   *grafanaURL,
			Token:     *token,
			Namespace: *namespace,
			APIMode:   dashboard.APIMode(*apiMode),
			Timeout:   10 * time.Second,
		})
		if err != nil {
			logger.Error("grafana client init failed", "error", err)
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		updater := dashboard.NewSafeUpdater(client, nil)
		res, err := updater.RestoreV2FromBackupJSON(ctx, *uid, rawBackup)
		if err != nil {
			logger.Error("restore failed", "uid", *uid, "error", err)
			os.Exit(1)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)

	default:
		fmt.Fprintf(os.Stderr, "unknown -action %q (expected generate-config, once, daemon, or restore)\n", *action)
		os.Exit(2)
	}
}

func runGenerateConfig(grafanaURL, promURL, token, namespace, uid string, apiMode dashboard.APIMode, outPath string, appendMode bool) error {
	client, err := dashboard.NewClient(dashboard.ClientConfig{
		BaseURL:   grafanaURL,
		Token:     token,
		Namespace: namespace,
		APIMode:   apiMode,
		Timeout:   10 * time.Second,
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	snap, err := client.GetDashboard(ctx, uid)
	if err != nil {
		return err
	}
	if !dashboard.IsV2Snapshot(snap) {
		return fmt.Errorf("dashboard %q is classic schema; add panelChecks manually in %s", uid, outPath)
	}
	st, err := dashboard.ExtractV2Structure(snap)
	if err != nil {
		return err
	}

	dCfg := health.GenerateV2DashboardConfig(uid, snap.APIMode, st)
	dCfg.Namespace = namespace

	fileCfg := health.SorterFileConfig{
		GrafanaURL:    grafanaURL,
		PrometheusURL: promURL,
		Namespace:     namespace,
		Dashboards:    []health.DashboardSortConfig{dCfg},
	}

	if appendMode {
		if existingBytes, err := os.ReadFile(outPath); err == nil {
			var existing health.SorterFileConfig
			if err := json.Unmarshal(existingBytes, &existing); err != nil {
				return fmt.Errorf("parse existing config %s: %w", outPath, err)
			}
			fileCfg = mergeSorterConfig(existing, dCfg, grafanaURL, promURL, namespace)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	raw, err := json.MarshalIndent(fileCfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, raw, 0o644)
}

func mergeSorterConfig(existing health.SorterFileConfig, dCfg health.DashboardSortConfig, grafanaURL, promURL, namespace string) health.SorterFileConfig {
	if existing.GrafanaURL == "" {
		existing.GrafanaURL = grafanaURL
	}
	if existing.PrometheusURL == "" {
		existing.PrometheusURL = promURL
	}
	if existing.Namespace == "" {
		existing.Namespace = namespace
	}
	replaced := false
	for i := range existing.Dashboards {
		if existing.Dashboards[i].UID == dCfg.UID {
			existing.Dashboards[i] = dCfg
			replaced = true
			break
		}
	}
	if !replaced {
		existing.Dashboards = append(existing.Dashboards, dCfg)
	}
	return existing
}

func safeBackupUID(uid string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			return r
		default:
			return '_'
		}
	}, uid)
}

func resolveBackupPath(backupDir, backupFile, uid string, totalDashboards int) string {
	safeUID := safeBackupUID(uid)
	if backupDir != "" {
		return filepath.Join(backupDir, fmt.Sprintf("backup-%s.json", safeUID))
	}
	if backupFile == "" {
		return ""
	}
	if totalDashboards <= 1 {
		return backupFile
	}
	return filepath.Join(filepath.Dir(backupFile), fmt.Sprintf("backup-%s.json", safeUID))
}

func newDashClient(fileCfg health.SorterFileConfig, dCfg health.DashboardSortConfig, token string) (*dashboard.Client, error) {
	ns := dCfg.Namespace
	if ns == "" {
		ns = fileCfg.Namespace
	}
	return dashboard.NewClient(dashboard.ClientConfig{
		BaseURL:   fileCfg.GrafanaURL,
		Token:     token,
		Namespace: ns,
		APIMode:   dCfg.APIMode,
		Timeout:   10 * time.Second,
	})
}

func dumpBackupIfMissing(ctx context.Context, updater *dashboard.SafeUpdater, backups *dashboard.BackupStore, uid, path string, logger *slog.Logger) error {
	cleanPath := filepath.Clean(path)
	root, err := os.OpenRoot(filepath.Dir(cleanPath))
	if err != nil {
		return err
	}
	defer root.Close()

	base := filepath.Base(cleanPath)
	if rawExisting, err := root.ReadFile(base); err == nil {
		if loadErr := backups.LoadBackupJSON(uid, rawExisting); loadErr != nil {
			return fmt.Errorf("load existing backup %s: %w", cleanPath, loadErr)
		}
		logger.Info("loaded existing baseline backup; preserving original order", "uid", uid, "path", cleanPath)
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	snap, err := updater.Inspect(ctx, uid)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(snap.RawDocument, "", "  ")
	if err != nil {
		return err
	}
	if err := root.WriteFile(base, raw, 0o600); err != nil {
		return err
	}
	backups.CaptureOnce(snap)
	logger.Info("saved initial dashboard backup", "uid", uid, "path", cleanPath)
	return nil
}

func persistDashboardConfig(mu *sync.Mutex, configPath string, updated health.DashboardSortConfig, grafanaURL, promURL, namespace string) error {
	mu.Lock()
	defer mu.Unlock()

	rawBytes, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config for sync: %w", err)
	}
	var fileCfg health.SorterFileConfig
	if err := json.Unmarshal(rawBytes, &fileCfg); err != nil {
		return fmt.Errorf("decode config for sync: %w", err)
	}

	merged := mergeSorterConfig(fileCfg, updated, grafanaURL, promURL, namespace)
	out, err := json.MarshalIndent(merged, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(configPath)
	tmp, err := os.CreateTemp(dir, ".sorter-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o640); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		return fmt.Errorf("replace %s: %w", configPath, err)
	}
	cleanup = false
	return nil
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
