package health

import (
	"testing"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
)

func TestSyncMissingV2RowsPreservesCustomAndAddsNew(t *testing.T) {
	cfg := DashboardSortConfig{
		UID:     "suvzdz9",
		Enabled: true,
		Tabs: []TabRuleConfig{
			{
				TabTitle: "Production",
				Enabled:  true,
				Rows: []RowRuleConfig{
					{
						RowTitle: "Prod-Exam",
						Pinned:   true,
						Checks: []CheckRule{
							{Name: "Custom Disk", Expr: "disk_pct", Kind: RuleThresholdHigh, WarningThreshold: 85, CriticalThreshold: 95},
						},
					},
					{
						RowTitle: "Prod-Empty",
						Checks:   nil,
					},
				},
			},
		},
	}

	st := &dashboard.V2Structure{
		Elements: map[string]dashboard.V2ElementInfo{
			"panel-99": {
				Key:      "panel-99",
				ID:       99,
				Title:    "New Server",
				VizGroup: "stat",
				Queries: []dashboard.V2QueryInfo{
					{RefID: "A", Group: "prometheus", Expr: `up{server_name="prod-new"}`, LegendFormat: "Server Status"},
				},
			},
			"panel-100": {
				Key:      "panel-100",
				ID:       100,
				Title:    "Empty Now Populated",
				VizGroup: "stat",
				Queries: []dashboard.V2QueryInfo{
					{RefID: "A", Group: "prometheus", Expr: `probe_http_status_code{website_name="NewSite"}`},
				},
			},
		},
		Tabs: []dashboard.V2TabInfo{
			{
				Title: "Production",
				Rows: []dashboard.V2RowInfo{
					{Index: 0, Title: "Prod-Exam"},
					{Index: 1, Title: "Prod-Empty", ElementNames: []string{"panel-100"}},
					{Index: 2, Title: "Prod-NewServer", ElementNames: []string{"panel-99"}},
				},
			},
		},
	}

	added, changed := SyncMissingV2Rows(&cfg, st)
	if !changed || len(added) != 2 {
		t.Fatalf("expected 2 additions, got changed=%v added=%v", changed, added)
	}

	// Existing custom row must retain Pinned=true and custom 85/95 thresholds.
	exam := cfg.Tabs[0].Rows[0]
	if !exam.Pinned || exam.Checks[0].CriticalThreshold != 95 {
		t.Fatalf("custom row overwritten: %+v", exam)
	}

	// Previously empty row must now have inferred HTTP check.
	emptyPopulated := cfg.Tabs[0].Rows[1]
	if len(emptyPopulated.Checks) != 1 || emptyPopulated.Checks[0].Kind != RuleHTTPStatus {
		t.Fatalf("expected populated checks on Prod-Empty, got %+v", emptyPopulated)
	}

	// Brand-new row must be appended with inferred UpOne check.
	newRow := cfg.Tabs[0].Rows[2]
	if newRow.RowTitle != "Prod-NewServer" || len(newRow.Checks) != 1 || newRow.Checks[0].Kind != RuleUpOne {
		t.Fatalf("expected Prod-NewServer appended, got %+v", newRow)
	}

	// Second call must be a no-op.
	if _, changed2 := SyncMissingV2Rows(&cfg, st); changed2 {
		t.Fatal("expected second sync to be unchanged")
	}
}
