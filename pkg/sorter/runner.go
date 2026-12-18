package sorter

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/layout"
)

// RowEvaluation summarizes the Prometheus health checks and decision for one Dashboard v2 row.
type RowEvaluation struct {
	TabTitle string               `json:"tabTitle"`
	RowTitle string               `json:"rowTitle"`
	Pinned   bool                 `json:"pinned"`
	Status   health.Status        `json:"status"`
	Checks   []health.CheckResult `json:"checks"`
}

// CycleReport captures the full result of one evaluation + layout pass on a dashboard.
type CycleReport struct {
	UID             string                      `json:"uid"`
	Title           string                      `json:"title"`
	SchemaKind      string                      `json:"schemaKind"` // "v2" or "classic"
	Timestamp       time.Time                   `json:"timestamp"`
	DryRun          bool                        `json:"dryRun"`
	Changed         bool                        `json:"changed"`
	Skipped         bool                        `json:"skipped"`
	Reason          string                      `json:"reason,omitempty"`
	Error           string                      `json:"error,omitempty"`
	DiscoveredRows  []string                    `json:"discoveredRows,omitempty"`
	RowEvaluations  []RowEvaluation             `json:"rowEvaluations,omitempty"`
	V2TabResults    []dashboard.V2TabSortResult `json:"v2TabResults,omitempty"`
	ClassicResult   *dashboard.MoveResult       `json:"classicResult,omitempty"`
}

// RunOnce executes a single safe read -> Prometheus evaluate -> layout compute -> conditional write cycle.
func RunOnce(
	ctx context.Context,
	updater *dashboard.SafeUpdater,
	prom *health.PrometheusClient,
	cfg health.DashboardSortConfig,
) (*CycleReport, error) {
	return RunOnceWithSync(ctx, updater, prom, cfg, nil)
}

// RunOnceWithSync executes one cycle and optionally notifies onConfigUpdated if new v2 rows were auto-discovered.
func RunOnceWithSync(
	ctx context.Context,
	updater *dashboard.SafeUpdater,
	prom *health.PrometheusClient,
	cfg health.DashboardSortConfig,
	onConfigUpdated func(health.DashboardSortConfig) error,
) (*CycleReport, error) {
	report := &CycleReport{
		UID:       cfg.UID,
		Timestamp: time.Now().UTC(),
		DryRun:    cfg.DryRun,
	}

	if !cfg.Enabled {
		report.Skipped = true
		report.Reason = "dashboard sorting disabled"
		return report, nil
	}
	if updater == nil || prom == nil {
		return nil, errors.New("both dashboard updater and prometheus client are required")
	}

	snap, err := updater.Inspect(ctx, cfg.UID)
	if err != nil {
		report.Error = err.Error()
		return report, err
	}
	report.Title = snap.Title

	if dashboard.IsV2Snapshot(snap) {
		report.SchemaKind = "v2"
		if cfg.ShouldAutoDiscoverRows() {
			if st, err := dashboard.ExtractV2Structure(snap); err == nil {
				if added, synced := health.SyncMissingV2Rows(&cfg, st); synced {
					report.DiscoveredRows = added
					updater.Backups().AppendMissingV2BaselineRows(cfg.UID, st)
					if onConfigUpdated != nil && !cfg.DryRun {
						if syncErr := onConfigUpdated(cfg); syncErr != nil {
							report.Error = syncErr.Error()
							return report, syncErr
						}
					}
				}
			}
		}
		return runV2Cycle(ctx, updater, prom, cfg, report)
	}

	report.SchemaKind = "classic"
	return runClassicCycle(ctx, updater, prom, cfg, report)
}

func runV2Cycle(
	ctx context.Context,
	updater *dashboard.SafeUpdater,
	prom *health.PrometheusClient,
	cfg health.DashboardSortConfig,
	report *CycleReport,
) (*CycleReport, error) {
	rowStatusesByTab := make(map[string]map[string]health.Status)
	pinnedByTab := make(map[string]map[string]bool)
	enabledTabs := make([]health.TabRuleConfig, 0)

	for _, tabCfg := range cfg.Tabs {
		if !tabCfg.Enabled {
			continue
		}
		enabledTabs = append(enabledTabs, tabCfg)
		rowStatuses := make(map[string]health.Status, len(tabCfg.Rows))
		pinned := make(map[string]bool, len(tabCfg.Rows))

		for _, rowCfg := range tabCfg.Rows {
			pinned[rowCfg.RowTitle] = rowCfg.Pinned
			results := make([]health.CheckResult, 0, len(rowCfg.Checks))
			for _, rule := range rowCfg.Checks {
				res, err := prom.EvaluateRule(ctx, rule)
				if err != nil {
					// Fail safe: never write dashboard layout when Prometheus is unreachable or fails.
					err = fmt.Errorf("aborted write due to prometheus check error (%s / %s): %w", tabCfg.TabTitle, rowCfg.RowTitle, err)
					report.Error = err.Error()
					return report, err
				}
				results = append(results, res)
			}
			agg := health.AggregateChecks(results)
			rowStatuses[rowCfg.RowTitle] = agg
			report.RowEvaluations = append(report.RowEvaluations, RowEvaluation{
				TabTitle: tabCfg.TabTitle,
				RowTitle: rowCfg.RowTitle,
				Pinned:   rowCfg.Pinned,
				Status:   agg,
				Checks:   results,
			})
		}

		rowStatusesByTab[tabCfg.TabTitle] = rowStatuses
		pinnedByTab[tabCfg.TabTitle] = pinned
	}

	if len(enabledTabs) == 0 {
		report.Skipped = true
		report.Reason = "no enabled tabs configured"
		return report, nil
	}

	tabResults, err := updater.ApplyV2TabReorders(
		ctx,
		cfg.UID,
		cfg.DryRun,
		"dynamic-dashboard-sorter health-based row sort",
		func(st *dashboard.V2Structure) (map[string][]int, error) {
			tabByTitle := make(map[string]dashboard.V2TabInfo, len(st.Tabs))
			for _, t := range st.Tabs {
				tabByTitle[t.Title] = t
			}
			backupRec, hasBackup := updater.Backups().Get(cfg.UID)
			perms := make(map[string][]int, len(enabledTabs))
			for _, tabCfg := range enabledTabs {
				tInfo, ok := tabByTitle[tabCfg.TabTitle]
				if !ok {
					return nil, fmt.Errorf("configured tab %q not found in dashboard %q", tabCfg.TabTitle, cfg.UID)
				}
				baselineOrder := buildV2BaselineOrder(tabCfg, backupRec, hasBackup)
				perm, _ := layout.ComputeV2RowPermutation(
					tInfo.Rows,
					rowStatusesByTab[tabCfg.TabTitle],
					pinnedByTab[tabCfg.TabTitle],
					baselineOrder,
				)
				perms[tabCfg.TabTitle] = perm
			}
			return perms, nil
		},
	)
	if err != nil {
		report.Error = err.Error()
		return report, err
	}

	report.V2TabResults = tabResults
	anyChanged := false
	allSkipped := true
	for _, tr := range tabResults {
		if tr.Changed {
			anyChanged = true
		}
		if !tr.Skipped {
			allSkipped = false
		}
	}
	report.Changed = anyChanged
	report.Skipped = allSkipped
	if !anyChanged {
		report.Reason = "all tab row orders unchanged; write skipped"
	} else if cfg.DryRun {
		report.Reason = "dry-run enabled; write skipped"
	}
	return report, nil
}

func runClassicCycle(
	ctx context.Context,
	updater *dashboard.SafeUpdater,
	prom *health.PrometheusClient,
	cfg health.DashboardSortConfig,
	report *CycleReport,
) (*CycleReport, error) {
	checksByPanel := make(map[int][]health.CheckResult)
	for _, rule := range cfg.PanelChecks {
		if rule.PanelID <= 0 {
			continue
		}
		res, err := prom.EvaluateRule(ctx, rule)
		if err != nil {
			err = fmt.Errorf("aborted write due to prometheus check error (panel %d): %w", rule.PanelID, err)
			report.Error = err.Error()
			return report, err
		}
		checksByPanel[rule.PanelID] = append(checksByPanel[rule.PanelID], res)
	}

	panelStatuses := make(map[int]health.Status, len(checksByPanel))
	for pid, list := range checksByPanel {
		panelStatuses[pid] = health.AggregateChecks(list)
	}

	var baselinePos map[int]dashboard.GridPos
	if rec, ok := updater.Backups().Get(cfg.UID); ok {
		baselinePos = rec.Positions
	}

	res, err := updater.ApplyClassicLayout(ctx, cfg.UID, cfg.DryRun, "dynamic-dashboard-sorter classic grid sort", func(panels []dashboard.PanelInfo) ([]dashboard.PanelInfo, error) {
		return layout.ComputeClassicGridLayout(panels, panelStatuses, baselinePos)
	})
	if err != nil {
		report.Error = err.Error()
		return report, err
	}
	report.ClassicResult = res
	report.Changed = res.Changed
	report.Skipped = res.Skipped
	report.Reason = res.Reason
	return report, nil
}

// buildV2BaselineOrder returns rowTitle -> original index so resolved issues automatically
// return rows to their pre-incident positions. Prefers captured backup keys and falls back
// to the configured row order in sorter-config.json.
func buildV2BaselineOrder(tabCfg health.TabRuleConfig, rec dashboard.BackupRecord, hasBackup bool) map[string]int {
	order := make(map[string]int, len(tabCfg.Rows))
	if hasBackup {
		if keys, ok := rec.V2TabRowKeys[tabCfg.TabTitle]; ok && len(keys) > 0 {
			for idx, k := range keys {
				title := k
				if sep := strings.Index(k, "::"); sep >= 0 {
					title = k[:sep]
				}
				if _, exists := order[title]; !exists {
					order[title] = idx
				}
			}
			return order
		}
	}
	for idx, r := range tabCfg.Rows {
		if _, exists := order[r.RowTitle]; !exists {
			order[r.RowTitle] = idx
		}
	}
	return order
}
