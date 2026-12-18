package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

func TestResolveBackupPathAndMergeConfig(t *testing.T) {
	if got := resolveBackupPath("/var/lib/dynamic-dashboard-sorter", "", "suvzdz9", 2); got != filepath.Join("/var/lib/dynamic-dashboard-sorter", "backup-suvzdz9.json") {
		t.Fatalf("unexpected backup-dir path: %s", got)
	}
	if got := resolveBackupPath("", "/var/lib/dynamic-dashboard-sorter/backup-v2.json", "grafana_testing_infra", 1); got != "/var/lib/dynamic-dashboard-sorter/backup-v2.json" {
		t.Fatalf("unexpected single backup-file path: %s", got)
	}
	if got := resolveBackupPath("", "/var/lib/dynamic-dashboard-sorter/backup-v2.json", "suvzdz9", 2); got != filepath.Join("/var/lib/dynamic-dashboard-sorter", "backup-suvzdz9.json") {
		t.Fatalf("unexpected multi backup-file path: %s", got)
	}

	existing := health.SorterFileConfig{
		GrafanaURL:    "http://localhost:3001",
		PrometheusURL: "http://localhost:9090",
		Dashboards:    []health.DashboardSortConfig{{UID: "grafana_testing_infra", Enabled: true}},
	}
	merged := mergeSorterConfig(existing, health.DashboardSortConfig{UID: "suvzdz9", Enabled: true}, "", "", "")
	if len(merged.Dashboards) != 2 || merged.Dashboards[1].UID != "suvzdz9" {
		t.Fatalf("expected 2 dashboards after merge, got %+v", merged.Dashboards)
	}
	updated := mergeSorterConfig(merged, health.DashboardSortConfig{UID: "suvzdz9", Enabled: false}, "", "", "")
	if len(updated.Dashboards) != 2 || updated.Dashboards[1].Enabled != false {
		t.Fatalf("expected suvzdz9 updated in-place, got %+v", updated.Dashboards)
	}

	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "sorter-config.json")
	raw, _ := json.MarshalIndent(existing, "", "  ")
	if err := os.WriteFile(cfgPath, raw, 0o640); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	var mu sync.Mutex
	if err := persistDashboardConfig(&mu, cfgPath, health.DashboardSortConfig{UID: "suvzdz9", Enabled: true}, "", "", ""); err != nil {
		t.Fatalf("persistDashboardConfig: %v", err)
	}
	savedRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	var saved health.SorterFileConfig
	if err := json.Unmarshal(savedRaw, &saved); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(saved.Dashboards) != 2 || saved.Dashboards[1].UID != "suvzdz9" {
		t.Fatalf("expected persisted suvzdz9 in %+v", saved.Dashboards)
	}
}
