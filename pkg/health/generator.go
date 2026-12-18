package health

import (
	"fmt"
	"strings"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
)

// RowRuleConfig configures health evaluation for one RowsLayoutRow inside a Dashboard v2 tab.
type RowRuleConfig struct {
	RowTitle string      `json:"rowTitle"`
	Pinned   bool        `json:"pinned,omitempty"`
	Checks   []CheckRule `json:"checks"`
}

// TabRuleConfig configures sorting for one Dashboard v2 tab.
type TabRuleConfig struct {
	TabTitle string          `json:"tabTitle"`
	Enabled  bool            `json:"enabled"`
	Rows     []RowRuleConfig `json:"rows"`
}

// DashboardSortConfig defines how one Grafana dashboard (v2 row-sorted or classic panel-sorted) is evaluated and sorted.
type DashboardSortConfig struct {
	UID              string            `json:"uid"`
	Enabled          bool              `json:"enabled"`
	APIMode          dashboard.APIMode `json:"apiMode"`
	Namespace        string            `json:"namespace,omitempty"`
	IntervalSeconds  int               `json:"intervalSeconds,omitempty"`
	DryRun           bool              `json:"dryRun,omitempty"`
	AutoDiscoverRows *bool             `json:"autoDiscoverRows,omitempty"`
	Tabs             []TabRuleConfig   `json:"tabs,omitempty"`
	PanelChecks      []CheckRule       `json:"panelChecks,omitempty"`
}

// SorterFileConfig is the standalone configuration file used by the CLI and 30s sorter daemon.
type SorterFileConfig struct {
	GrafanaURL         string                `json:"grafanaUrl"`
	PrometheusURL      string                `json:"prometheusUrl"`
	Namespace          string                `json:"namespace,omitempty"`
	InsecureSkipVerify bool                  `json:"insecureSkipVerify,omitempty"`
	Dashboards         []DashboardSortConfig `json:"dashboards"`
}

// ShouldAutoDiscoverRows reports whether missing rows in enabled tabs should be appended automatically.
func (c DashboardSortConfig) ShouldAutoDiscoverRows() bool {
	if c.AutoDiscoverRows == nil {
		return false
	}
	return *c.AutoDiscoverRows
}

// GenerateV2DashboardConfig inspects a Dashboard v2 structure and builds a ready-to-edit DashboardSortConfig
// with inferred Prometheus CheckRules for every tab and row.
func GenerateV2DashboardConfig(uid string, apiMode dashboard.APIMode, st *dashboard.V2Structure) DashboardSortConfig {
	auto := true
	cfg := DashboardSortConfig{
		UID:              uid,
		Enabled:          true,
		APIMode:          apiMode,
		Namespace:        "default",
		IntervalSeconds:  30,
		DryRun:           true,
		AutoDiscoverRows: &auto,
		Tabs:             make([]TabRuleConfig, 0, len(st.Tabs)),
	}

	for _, tab := range st.Tabs {
		tabCfg := TabRuleConfig{
			TabTitle: tab.Title,
			Enabled:  len(tab.Rows) > 1,
			Rows:     make([]RowRuleConfig, 0, len(tab.Rows)),
		}

		for _, row := range tab.Rows {
			tabCfg.Rows = append(tabCfg.Rows, BuildV2RowConfig(row, st.Elements))
		}

		cfg.Tabs = append(cfg.Tabs, tabCfg)
	}

	return cfg
}

// BuildV2RowConfig infers Prometheus health CheckRules for a single Dashboard v2 row.
func BuildV2RowConfig(row dashboard.V2RowInfo, elements map[string]dashboard.V2ElementInfo) RowRuleConfig {
	rowCfg := RowRuleConfig{
		RowTitle: row.Title,
		Pinned:   false,
		Checks:   make([]CheckRule, 0),
	}

	for _, elemName := range row.ElementNames {
		el, ok := elements[elemName]
		if !ok {
			continue
		}
		if isInformationalPanel(el) {
			continue
		}

		for _, q := range el.Queries {
			if q.Group != "" && q.Group != "prometheus" {
				continue
			}
			expr := strings.TrimSpace(q.Expr)
			if expr == "" {
				continue
			}
			rowCfg.Checks = append(rowCfg.Checks, inferCheckRule(el, q, expr))
		}
	}
	return rowCfg
}

// SyncMissingV2Rows non-destructively adds newly created Grafana rows (and populates checks for previously empty rows)
// inside enabled tabs without overwriting existing customized rows, thresholds, or pinned flags.
func SyncMissingV2Rows(cfg *DashboardSortConfig, st *dashboard.V2Structure) ([]string, bool) {
	if cfg == nil || st == nil {
		return nil, false
	}

	liveTabs := make(map[string]dashboard.V2TabInfo, len(st.Tabs))
	for _, t := range st.Tabs {
		liveTabs[t.Title] = t
	}

	var added []string
	for ti := range cfg.Tabs {
		tabCfg := &cfg.Tabs[ti]
		if !tabCfg.Enabled {
			continue
		}
		liveTab, ok := liveTabs[tabCfg.TabTitle]
		if !ok {
			continue
		}

		rowIdxByTitle := make(map[string]int, len(tabCfg.Rows))
		for ri, r := range tabCfg.Rows {
			rowIdxByTitle[r.RowTitle] = ri
		}

		for _, liveRow := range liveTab.Rows {
			existingIdx, exists := rowIdxByTitle[liveRow.Title]
			if !exists {
				newRowCfg := BuildV2RowConfig(liveRow, st.Elements)
				tabCfg.Rows = append(tabCfg.Rows, newRowCfg)
				rowIdxByTitle[liveRow.Title] = len(tabCfg.Rows) - 1
				added = append(added, fmt.Sprintf("%s/%s", tabCfg.TabTitle, liveRow.Title))
				continue
			}
			// If a row was previously discovered while still empty, populate its checks once panels are added.
			if len(tabCfg.Rows[existingIdx].Checks) == 0 {
				inferred := BuildV2RowConfig(liveRow, st.Elements)
				if len(inferred.Checks) > 0 {
					tabCfg.Rows[existingIdx].Checks = inferred.Checks
					added = append(added, fmt.Sprintf("%s/%s (checks)", tabCfg.TabTitle, liveRow.Title))
				}
			}
		}
	}

	return added, len(added) > 0
}

func isInformationalPanel(el dashboard.V2ElementInfo) bool {
	if el.VizGroup == "gauge" {
		return true
	}
	title := strings.ToLower(strings.TrimSpace(el.Title))
	switch title {
	case "running containers", "total active services", "aws bill payment (14th)":
		return true
	}
	return false
}

func inferCheckRule(el dashboard.V2ElementInfo, q dashboard.V2QueryInfo, expr string) CheckRule {
	label := el.Title
	if label == "" {
		label = el.Key
	}
	if q.LegendFormat != "" && q.LegendFormat != "__auto" {
		label = fmt.Sprintf("%s (%s)", label, q.LegendFormat)
	} else if q.RefID != "" {
		label = fmt.Sprintf("%s [%s]", label, q.RefID)
	}

	rule := CheckRule{
		Name:    label,
		PanelID: el.ID,
		Expr:    expr,
		Kind:    RuleUpOne,
	}

	lowerExpr := strings.ToLower(expr)
	switch {
	case strings.Contains(lowerExpr, "fgvwlhealthchecklinkstate"):
		rule.Kind = RuleISPLink
	case strings.Contains(lowerExpr, "probe_http_status_code"):
		rule.Kind = RuleHTTPStatus
	case strings.Contains(lowerExpr, "node_cpu_seconds_total") ||
		strings.Contains(lowerExpr, "node_memory_") ||
		strings.Contains(lowerExpr, "node_filesystem_"):
		rule.Kind = RuleThresholdHigh
		rule.WarningThreshold = 70
		rule.CriticalThreshold = 80
	default:
		rule.Kind = RuleUpOne
	}

	return rule
}
