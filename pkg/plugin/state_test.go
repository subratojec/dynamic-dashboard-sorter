package plugin

import (
	"testing"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

func TestStateStoreConfigsAndBackupsPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStateStore(dir)
	if err != nil {
		t.Fatalf("NewStateStore: %v", err)
	}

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

	loaded, err := st.LoadConfigs()
	if err != nil || len(loaded) != 1 || loaded[0].Enabled {
		t.Fatalf("expected 1 disabled config, got %+v err=%v", loaded, err)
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

	// Second call must preserve original backup without overwriting.
	snap.RawDocument["spec"].(map[string]any)["title"] = "Mutated"
	if err := st.SaveBackupIfMissing(snap); err != nil {
		t.Fatalf("SaveBackupIfMissing second call: %v", err)
	}

	backups := dashboard.NewBackupStore()
	n, err := st.LoadAllBackups(backups)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 loaded backup, got n=%d err=%v", n, err)
	}
	rec, ok := backups.Get("suvzdz9")
	if !ok || rec.Title != "Infrastructure" {
		t.Fatalf("expected original title Infrastructure preserved, got %+v ok=%v", rec, ok)
	}
}
