package plugin

import (
	"encoding/json"
	"testing"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

func TestStateStoreConfigsAndBackupsPersistence(t *testing.T) {
	var persistedConfigs []health.DashboardSortConfig
	var persistedBackups map[string]json.RawMessage
	persistCalls := 0

	st := NewStateStore(nil, nil, func(cfgs []health.DashboardSortConfig, bks map[string]json.RawMessage) error {
		persistCalls++
		persistedConfigs = cfgs
		persistedBackups = bks
		return nil
	})

	auto := true
	cfg := health.DashboardSortConfig{
		UID:              "suvzdz9",
		Enabled:          true,
		APIMode:          dashboard.APIModeResourceV2,
		IntervalSeconds:  30,
		AutoDiscoverRows: &auto,
	}
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatalf("UpsertConfig: %v", err)
	}
	if err := st.SetEnabled("suvzdz9", false); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	// Identical UpsertConfig should be a no-op without calling persist again.
	cfg.Enabled = false
	if err := st.UpsertConfig(cfg); err != nil {
		t.Fatalf("idempotent UpsertConfig: %v", err)
	}
	if persistCalls != 2 {
		t.Fatalf("expected 2 persist calls before backup, got %d", persistCalls)
	}

	loaded := st.LoadConfigs()
	if len(loaded) != 1 || loaded[0].Enabled {
		t.Fatalf("expected 1 disabled config, got %+v", loaded)
	}

	snap := &dashboard.DashboardSnapshot{
		UID: "suvzdz9",
		RawDocument: map[string]any{
			"apiVersion": "dashboard.grafana.app/v2",
			"kind":       "Dashboard",
			"metadata":   map[string]any{"name": "suvzdz9"},
			"spec": map[string]any{
				"title":    "Infrastructure",
				"elements": map[string]any{},
				"layout": map[string]any{
					"kind": "RowsLayout",
					"spec": map[string]any{"rows": []any{}},
				},
			},
		},
	}
	if err := st.SaveBackupIfMissing(snap); err != nil {
		t.Fatalf("SaveBackupIfMissing: %v", err)
	}

	// Second call must preserve original backup without overwriting or persisting again.
	snap.RawDocument["spec"].(map[string]any)["title"] = "Mutated"
	if err := st.SaveBackupIfMissing(snap); err != nil {
		t.Fatalf("SaveBackupIfMissing second call: %v", err)
	}
	if persistCalls != 3 {
		t.Fatalf("expected 3 total persist calls, got %d", persistCalls)
	}

	// Rehydrate a fresh StateStore from persisted snapshots (simulating plugin restart).
	rehydrated := NewStateStore(persistedConfigs, persistedBackups, nil)
	backups := dashboard.NewBackupStore()
	n := rehydrated.LoadAllBackups(backups)
	if n != 1 {
		t.Fatalf("expected 1 loaded backup, got n=%d", n)
	}
	rec, ok := backups.Get("suvzdz9")
	if !ok || rec.Title != "Infrastructure" {
		t.Fatalf("expected original title Infrastructure preserved, got %+v ok=%v", rec, ok)
	}
}
