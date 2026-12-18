package dashboard

import (
	"errors"
	"fmt"
)

// V2QueryInfo describes a single data query inside a Dashboard v2 Panel element.
type V2QueryInfo struct {
	RefID        string `json:"refId"`
	Group        string `json:"group"`
	Datasource   string `json:"datasource,omitempty"`
	Expr         string `json:"expr"`
	LegendFormat string `json:"legendFormat,omitempty"`
}

// V2ElementInfo describes a Panel element declared in spec.elements of a Dashboard v2 document.
type V2ElementInfo struct {
	Key      string        `json:"key"`
	ID       int           `json:"id"`
	Title    string        `json:"title"`
	VizGroup string        `json:"vizGroup"`
	Queries  []V2QueryInfo `json:"queries"`
}

// V2RowInfo describes a RowsLayoutRow inside a Dashboard v2 tab or root RowsLayout.
type V2RowInfo struct {
	Index        int      `json:"index"`
	Title        string   `json:"title"`
	Collapse     bool     `json:"collapse"`
	ElementNames []string `json:"elementNames"`
	PanelIDs     []int    `json:"panelIds"`
}

// V2TabInfo describes a tab inside TabsLayout (or a synthetic default tab for root RowsLayout).
type V2TabInfo struct {
	Title string      `json:"title"`
	Rows  []V2RowInfo `json:"rows"`
}

// V2Structure captures the parsed elements and layout hierarchy of a Dashboard v2 document.
type V2Structure struct {
	LayoutKind string                   `json:"layoutKind"`
	Elements   map[string]V2ElementInfo `json:"elements"`
	Tabs       []V2TabInfo              `json:"tabs"`
}

// IsV2Snapshot reports whether snap holds a Dashboard v2 document (spec.elements + spec.layout).
func IsV2Snapshot(snap *DashboardSnapshot) bool {
	if snap == nil || snap.RawDashboard == nil {
		return false
	}
	_, hasElements := snap.RawDashboard["elements"].(map[string]any)
	_, hasLayout := snap.RawDashboard["layout"].(map[string]any)
	return hasElements && hasLayout
}

// ExtractV2Structure parses elements, queries, tabs, and rows from a Dashboard v2 snapshot.
func ExtractV2Structure(snap *DashboardSnapshot) (*V2Structure, error) {
	if !IsV2Snapshot(snap) {
		return nil, errors.New("snapshot is not a Dashboard v2 document")
	}

	elementsMap, _ := snap.RawDashboard["elements"].(map[string]any)
	elements := make(map[string]V2ElementInfo, len(elementsMap))
	for key, raw := range elementsMap {
		elemMap, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		elemSpec, _ := elemMap["spec"].(map[string]any)
		vizCfg, _ := elemSpec["vizConfig"].(map[string]any)

		info := V2ElementInfo{
			Key:      key,
			ID:       intField(elemSpec, "id"),
			Title:    stringField(elemSpec, "title"),
			VizGroup: stringField(vizCfg, "group"),
			Queries:  extractV2Queries(elemSpec),
		}
		elements[key] = info
	}

	layoutMap, _ := snap.RawDashboard["layout"].(map[string]any)
	layoutKind := stringField(layoutMap, "kind")
	layoutSpec, _ := layoutMap["spec"].(map[string]any)

	out := &V2Structure{
		LayoutKind: layoutKind,
		Elements:   elements,
	}

	switch layoutKind {
	case "TabsLayout":
		rawTabs, _ := layoutSpec["tabs"].([]any)
		for _, t := range rawTabs {
			tMap, ok := t.(map[string]any)
			if !ok {
				continue
			}
			tSpec, _ := tMap["spec"].(map[string]any)
			tabTitle := stringField(tSpec, "title")
			innerLayout, _ := tSpec["layout"].(map[string]any)
			rows, err := extractV2Rows(innerLayout, elements)
			if err != nil {
				return nil, fmt.Errorf("tab %q: %w", tabTitle, err)
			}
			out.Tabs = append(out.Tabs, V2TabInfo{
				Title: tabTitle,
				Rows:  rows,
			})
		}
	case "RowsLayout":
		rows, err := extractV2Rows(layoutMap, elements)
		if err != nil {
			return nil, err
		}
		out.Tabs = append(out.Tabs, V2TabInfo{
			Title: "",
			Rows:  rows,
		})
	default:
		return nil, fmt.Errorf("unsupported Dashboard v2 root layout kind %q (expected TabsLayout or RowsLayout)", layoutKind)
	}

	return out, nil
}

// ReorderV2Rows reorders the RowsLayoutRow slice in the specified tab (empty tabTitle for root RowsLayout).
// Returns changed=false if the permutation is already the identity order.
func ReorderV2Rows(snap *DashboardSnapshot, tabTitle string, newOrder []int) (bool, error) {
	if !IsV2Snapshot(snap) {
		return false, errors.New("snapshot is not a Dashboard v2 document")
	}

	rowsLayoutSpec, err := findRowsLayoutSpec(snap.RawDashboard, tabTitle)
	if err != nil {
		return false, err
	}

	rawRows, ok := rowsLayoutSpec["rows"].([]any)
	if !ok {
		return false, fmt.Errorf("tab %q rows missing or invalid", tabTitle)
	}
	if len(newOrder) != len(rawRows) {
		return false, fmt.Errorf("row permutation length %d does not match row count %d", len(newOrder), len(rawRows))
	}

	seen := make([]bool, len(rawRows))
	identity := true
	reordered := make([]any, len(rawRows))
	for dstIdx, srcIdx := range newOrder {
		if srcIdx < 0 || srcIdx >= len(rawRows) {
			return false, fmt.Errorf("row index %d out of range [0,%d)", srcIdx, len(rawRows))
		}
		if seen[srcIdx] {
			return false, fmt.Errorf("duplicate row index %d in permutation", srcIdx)
		}
		seen[srcIdx] = true
		if dstIdx != srcIdx {
			identity = false
		}
		reordered[dstIdx] = rawRows[srcIdx]
	}

	if identity {
		return false, nil
	}

	rowsLayoutSpec["rows"] = reordered
	return true, nil
}

func findRowsLayoutSpec(dash map[string]any, tabTitle string) (map[string]any, error) {
	layoutMap, _ := dash["layout"].(map[string]any)
	layoutKind := stringField(layoutMap, "kind")
	layoutSpec, _ := layoutMap["spec"].(map[string]any)

	switch layoutKind {
	case "RowsLayout":
		if tabTitle != "" {
			return nil, fmt.Errorf("dashboard uses root RowsLayout, not tab %q", tabTitle)
		}
		return layoutSpec, nil
	case "TabsLayout":
		rawTabs, _ := layoutSpec["tabs"].([]any)
		for _, t := range rawTabs {
			tMap, ok := t.(map[string]any)
			if !ok {
				continue
			}
			tSpec, _ := tMap["spec"].(map[string]any)
			if stringField(tSpec, "title") != tabTitle {
				continue
			}
			inner, _ := tSpec["layout"].(map[string]any)
			if stringField(inner, "kind") != "RowsLayout" {
				return nil, fmt.Errorf("tab %q layout kind is %q, expected RowsLayout", tabTitle, stringField(inner, "kind"))
			}
			innerSpec, _ := inner["spec"].(map[string]any)
			return innerSpec, nil
		}
		return nil, fmt.Errorf("tab %q not found in TabsLayout", tabTitle)
	default:
		return nil, fmt.Errorf("unsupported root layout kind %q", layoutKind)
	}
}

func extractV2Rows(layoutMap map[string]any, elements map[string]V2ElementInfo) ([]V2RowInfo, error) {
	if layoutMap == nil {
		return nil, nil
	}
	if stringField(layoutMap, "kind") != "RowsLayout" {
		return nil, fmt.Errorf("expected RowsLayout, got %q", stringField(layoutMap, "kind"))
	}
	spec, _ := layoutMap["spec"].(map[string]any)
	rawRows, _ := spec["rows"].([]any)

	rows := make([]V2RowInfo, 0, len(rawRows))
	for idx, r := range rawRows {
		rMap, ok := r.(map[string]any)
		if !ok {
			continue
		}
		rSpec, _ := rMap["spec"].(map[string]any)
		collapse, _ := rSpec["collapse"].(bool)
		innerLayout, _ := rSpec["layout"].(map[string]any)

		elemNames := extractElementNames(innerLayout)
		panelIDs := make([]int, 0, len(elemNames))
		for _, name := range elemNames {
			if el, ok := elements[name]; ok && el.ID > 0 {
				panelIDs = append(panelIDs, el.ID)
			}
		}

		rows = append(rows, V2RowInfo{
			Index:        idx,
			Title:        stringField(rSpec, "title"),
			Collapse:     collapse,
			ElementNames: elemNames,
			PanelIDs:     panelIDs,
		})
	}
	return rows, nil
}

func extractElementNames(layoutMap map[string]any) []string {
	if layoutMap == nil {
		return nil
	}
	spec, _ := layoutMap["spec"].(map[string]any)
	if spec == nil {
		return nil
	}

	var names []string
	// GridLayout / AutoGridLayout both use spec.items[].spec.element.name.
	if items, ok := spec["items"].([]any); ok {
		for _, item := range items {
			iMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			iSpec, _ := iMap["spec"].(map[string]any)
			el, _ := iSpec["element"].(map[string]any)
			if name := stringField(el, "name"); name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

func extractV2Queries(elemSpec map[string]any) []V2QueryInfo {
	dataMap, _ := elemSpec["data"].(map[string]any)
	dataSpec, _ := dataMap["spec"].(map[string]any)
	rawQueries, _ := dataSpec["queries"].([]any)

	var out []V2QueryInfo
	for _, q := range rawQueries {
		qMap, ok := q.(map[string]any)
		if !ok {
			continue
		}
		qSpec, _ := qMap["spec"].(map[string]any)
		innerQuery, _ := qSpec["query"].(map[string]any)
		innerSpec, _ := innerQuery["spec"].(map[string]any)
		ds, _ := innerQuery["datasource"].(map[string]any)

		out = append(out, V2QueryInfo{
			RefID:        stringField(qSpec, "refId"),
			Group:        stringField(innerQuery, "group"),
			Datasource:   stringField(ds, "name"),
			Expr:         stringField(innerSpec, "expr"),
			LegendFormat: stringField(innerSpec, "legendFormat"),
		})
	}
	return out
}
