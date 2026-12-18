package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
)

func main() {
	var (
		grafanaURL  = flag.String("url", envOrDefault("GRAFANA_URL", "http://localhost:3002"), "Grafana base URL")
		token       = flag.String("token", os.Getenv("GRAFANA_TOKEN"), "Grafana service account token")
		namespace   = flag.String("namespace", "default", "Grafana resource API namespace")
		apiMode     = flag.String("api-mode", string(dashboard.APIModeAuto), "API mode: auto, resource-v1, resource-v1beta1, or legacy")
		uid         = flag.String("uid", "", "Target dashboard UID (required)")
		action      = flag.String("action", "inspect", "Action: inspect, move, or backup-dump")
		panelID     = flag.Int("panel-id", 0, "Panel ID to move")
		targetX     = flag.Int("x", -1, "Destination gridPos.x")
		targetY     = flag.Int("y", -1, "Destination gridPos.y")
		swapWithID  = flag.Int("swap-with", 0, "Panel ID to swap gridPos.x/y with")
		dryRun      = flag.Bool("dry-run", false, "Simulate move without writing to Grafana")
		backupFile  = flag.String("backup-file", "", "Optional path to write raw dashboard JSON backup before modifying")
		insecureTLS = flag.Bool("insecure", false, "Skip TLS verification for self-signed dev instances")
	)
	flag.Parse()

	if *uid == "" {
		fmt.Fprintln(os.Stderr, "error: -uid is required")
		flag.Usage()
		os.Exit(2)
	}

	client, err := dashboard.NewClient(dashboard.ClientConfig{
		BaseURL:            *grafanaURL,
		Token:              *token,
		Namespace:          *namespace,
		APIMode:            dashboard.APIMode(*apiMode),
		Timeout:            10 * time.Second,
		InsecureSkipVerify: *insecureTLS,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "client init failed: %v\n", err)
		os.Exit(1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	updater := dashboard.NewSafeUpdater(client, nil)

	switch *action {
	case "inspect":
		snap, err := updater.Inspect(ctx, *uid)
		if err != nil {
			fmt.Fprintf(os.Stderr, "inspect failed: %v\n", err)
			os.Exit(1)
		}
		printJSON(map[string]any{
			"uid":             snap.UID,
			"title":           snap.Title,
			"folderUid":       snap.FolderUID,
			"apiMode":         snap.APIMode,
			"version":         snap.Version,
			"resourceVersion": snap.ResourceVersion,
			"panels":          snap.Panels,
		})

	case "backup-dump":
		snap, err := updater.Inspect(ctx, *uid)
		if err != nil {
			fmt.Fprintf(os.Stderr, "inspect failed: %v\n", err)
			os.Exit(1)
		}
		outPath := *backupFile
		if outPath == "" {
			outPath = fmt.Sprintf("backup-%s-v%d.json", snap.UID, snap.Version)
		}
		raw, err := json.MarshalIndent(snap.RawDocument, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshal backup failed: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "write backup failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Saved backup of %s (apiMode=%s, version=%d, resourceVersion=%s) to %s\n",
			snap.UID, snap.APIMode, snap.Version, snap.ResourceVersion, outPath)

	case "move":
		if *backupFile != "" && !*dryRun {
			snap, err := updater.Inspect(ctx, *uid)
			if err != nil {
				fmt.Fprintf(os.Stderr, "pre-move inspect failed: %v\n", err)
				os.Exit(1)
			}
			raw, _ := json.MarshalIndent(snap.RawDocument, "", "  ")
			if err := os.WriteFile(*backupFile, raw, 0o600); err != nil {
				fmt.Fprintf(os.Stderr, "write backup failed: %v\n", err)
				os.Exit(1)
			}
		}

		req := dashboard.MoveRequest{
			UID:     *uid,
			PanelID: *panelID,
			DryRun:  *dryRun,
			Message: "phase1-poc safe panel move",
		}
		if *swapWithID > 0 {
			req.SwapWithPanelID = swapWithID
		} else {
			if *targetX >= 0 {
				req.TargetX = targetX
			}
			if *targetY >= 0 {
				req.TargetY = targetY
			}
		}

		res, err := updater.MovePanel(ctx, req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "move failed: %v\n", err)
			os.Exit(1)
		}
		printJSON(res)

	default:
		fmt.Fprintf(os.Stderr, "unknown -action %q (expected inspect, move, or backup-dump)\n", *action)
		os.Exit(2)
	}
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
