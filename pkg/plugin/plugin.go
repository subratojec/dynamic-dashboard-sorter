package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/sorter"
	"github.com/grafana/grafana-plugin-sdk-go/backend"
	"github.com/grafana/grafana-plugin-sdk-go/backend/instancemgmt"
	"github.com/grafana/grafana-plugin-sdk-go/backend/log"
	"github.com/grafana/grafana-plugin-sdk-go/backend/resource/httpadapter"
)

var (
	_ backend.CallResourceHandler   = (*App)(nil)
	_ backend.CheckHealthHandler    = (*App)(nil)
	_ instancemgmt.InstanceDisposer = (*App)(nil)
)

// AppSettings stores non-secret plugin settings configured in Grafana's App Config page.
type AppSettings struct {
	GrafanaURL         string            `json:"grafanaUrl"`
	PrometheusURL      string            `json:"prometheusUrl"`
	Namespace          string            `json:"namespace"`
	APIMode            dashboard.APIMode `json:"apiMode"`
	StateDir           string            `json:"stateDir,omitempty"`
	InsecureSkipVerify bool              `json:"insecureSkipVerify"`
}

type pluginLogger struct{}

func (pluginLogger) Info(msg string, kv ...any)  { log.DefaultLogger.Info(msg, kv...) }
func (pluginLogger) Error(msg string, kv ...any) { log.DefaultLogger.Error(msg, kv...) }

// App is the backend instance for subrato-dashboardsorter-app.
type App struct {
	backend.CallResourceHandler

	mu        sync.RWMutex
	settings  AppSettings
	hasToken  bool
	backups   *dashboard.BackupStore
	state     *StateStore
	updater   *dashboard.SafeUpdater
	prom      *health.PrometheusClient
	scheduler *sorter.SchedulerManager
	rootCtx   context.Context
	cancelCtx context.CancelFunc
	initErr   error
}

// NewApp initializes the plugin backend from Grafana's app instance settings,
// reloads persisted backups/configs, and resumes enabled 30-second schedulers.
func NewApp(_ context.Context, instSettings backend.AppInstanceSettings) (instancemgmt.Instance, error) {
	rootCtx, cancelCtx := context.WithCancel(context.Background())
	a := &App{
		backups:   dashboard.NewBackupStore(),
		rootCtx:   rootCtx,
		cancelCtx: cancelCtx,
	}

	cfg := AppSettings{
		GrafanaURL:    envOrDefault("GRAFANA_URL", "http://localhost:3000"),
		PrometheusURL: envOrDefault("PROMETHEUS_URL", "http://localhost:9090"),
		Namespace:     "default",
		APIMode:       dashboard.APIModeResourceV2,
	}
	if len(instSettings.JSONData) > 0 {
		_ = json.Unmarshal(instSettings.JSONData, &cfg)
	}
	if strings.TrimSpace(cfg.GrafanaURL) == "" {
		cfg.GrafanaURL = envOrDefault("GRAFANA_URL", "http://localhost:3000")
	}
	if strings.TrimSpace(cfg.PrometheusURL) == "" {
		cfg.PrometheusURL = envOrDefault("PROMETHEUS_URL", "http://localhost:9090")
	}
	if strings.TrimSpace(cfg.Namespace) == "" {
		cfg.Namespace = "default"
	}
	if cfg.APIMode == "" {
		cfg.APIMode = dashboard.APIModeResourceV2
	}

	if err := validateHTTPURL(cfg.GrafanaURL); err != nil {
		a.initErr = fmt.Errorf("invalid grafanaUrl: %w", err)
	}
	if err := validateHTTPURL(cfg.PrometheusURL); err != nil && a.initErr == nil {
		a.initErr = fmt.Errorf("invalid prometheusUrl: %w", err)
	}

	token := strings.TrimSpace(instSettings.DecryptedSecureJSONData["serviceAccountToken"])
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GRAFANA_TOKEN"))
	}

	a.settings = cfg
	a.hasToken = token != ""

	stateStore, stateErr := NewStateStore(cfg.StateDir)
	if stateErr != nil {
		log.DefaultLogger.Error("state store init failed; running in memory-only mode", "error", stateErr)
	} else {
		a.state = stateStore
		if n, loadErr := stateStore.LoadAllBackups(a.backups); loadErr != nil {
			log.DefaultLogger.Error("failed loading persisted backups", "error", loadErr)
		} else if n > 0 {
			log.DefaultLogger.Info("loaded persisted baseline backups", "count", n, "dir", stateStore.Dir())
		}
	}

	if a.initErr == nil {
		client, err := dashboard.NewClient(dashboard.ClientConfig{
			BaseURL:            cfg.GrafanaURL,
			Token:              token,
			Namespace:          cfg.Namespace,
			APIMode:            cfg.APIMode,
			Timeout:            10 * time.Second,
			InsecureSkipVerify: cfg.InsecureSkipVerify,
		})
		if err != nil {
			a.initErr = err
		} else {
			a.updater = dashboard.NewSafeUpdater(client, a.backups)
		}

		promClient, promErr := health.NewPrometheusClient(health.PrometheusConfig{
			BaseURL: cfg.PrometheusURL,
			Timeout: 5 * time.Second,
		})
		if promErr != nil && a.initErr == nil {
			a.initErr = promErr
		} else {
			a.prom = promClient
		}
	}

	if a.updater != nil && a.prom != nil {
		a.scheduler = sorter.NewSchedulerManager(a.updater, a.prom, pluginLogger{})
		if a.state != nil {
			a.scheduler.SetConfigSyncer(func(updated health.DashboardSortConfig) error {
				return a.state.UpsertConfig(updated)
			})
		}
		a.resumeSavedSchedulers()
	}

	mux := http.NewServeMux()
	a.registerRoutes(mux)
	a.CallResourceHandler = httpadapter.New(mux)

	return a, nil
}

func (a *App) resumeSavedSchedulers() {
	if a.state == nil || a.scheduler == nil {
		return
	}
	configs, err := a.state.LoadConfigs()
	if err != nil {
		log.DefaultLogger.Error("failed to load persisted sorter configs", "error", err)
		return
	}
	for _, dCfg := range configs {
		if !dCfg.Enabled {
			continue
		}
		if err := a.ensureDiskBackup(a.rootCtx, dCfg.UID); err != nil {
			log.DefaultLogger.Error("failed capturing baseline backup on resume", "uid", dCfg.UID, "error", err)
		}
		if err := a.scheduler.Start(a.rootCtx, dCfg); err != nil {
			log.DefaultLogger.Error("failed resuming scheduler", "uid", dCfg.UID, "error", err)
		}
	}
}

func (a *App) ensureDiskBackup(ctx context.Context, uid string) error {
	if a.state == nil || a.updater == nil || uid == "" {
		return nil
	}
	if _, exists := a.backups.Get(uid); exists {
		return nil
	}
	snap, err := a.updater.Inspect(ctx, uid)
	if err != nil {
		return err
	}
	if err := a.state.SaveBackupIfMissing(snap); err != nil {
		return err
	}
	a.backups.CaptureOnce(snap)
	return nil
}

// Dispose stops active schedulers and releases resources on reload or shutdown.
func (a *App) Dispose() {
	if a.scheduler != nil {
		a.scheduler.StopAll()
	}
	if a.cancelCtx != nil {
		a.cancelCtx()
	}
}

// CheckHealth reports backend readiness and token configuration status without exposing secrets.
func (a *App) CheckHealth(_ context.Context, _ *backend.CheckHealthRequest) (*backend.CheckHealthResult, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if a.initErr != nil {
		return &backend.CheckHealthResult{
			Status:  backend.HealthStatusError,
			Message: "Configuration error: " + a.initErr.Error(),
		}, nil
	}
	if !a.hasToken {
		return &backend.CheckHealthResult{
			Status:  backend.HealthStatusError,
			Message: "No Grafana service account token is configured yet.",
		}, nil
	}
	return &backend.CheckHealthResult{
		Status:  backend.HealthStatusOk,
		Message: "Dynamic Dashboard Sorter backend is ready (persisted state + v2/classic + 30s scheduler).",
	}, nil
}

func validateHTTPURL(raw string) error {
	u, err := url.ParseRequestURI(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("URL host is required")
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
