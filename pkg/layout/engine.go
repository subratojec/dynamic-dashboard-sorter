package layout

import (
	"fmt"
	"sort"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

// RowOrderDecision explains why a row moved or stayed in place.
type RowOrderDecision struct {
	Title         string        `json:"title"`
	OriginalIndex int           `json:"originalIndex"`
	NewIndex      int           `json:"newIndex"`
	Pinned        bool          `json:"pinned"`
	Status        health.Status `json:"status"`
}

// ComputeV2RowPermutation calculates a stable row permutation for a Dashboard v2 RowsLayout.
// Pinned rows stay in their original positions at the top; remaining rows sort by Critical -> Warning -> Healthy -> NoData.
// When baselineOrder is provided (rowTitle -> original index), ties return rows to their original baseline structure
// once issues resolve; otherwise current row order is preserved on ties.
func ComputeV2RowPermutation(
	rows []dashboard.V2RowInfo,
	rowStatus map[string]health.Status,
	pinnedTitles map[string]bool,
	baselineOrder map[string]int,
) ([]int, []RowOrderDecision) {
	type entry struct {
		origIdx     int
		baselineIdx int
		title       string
		pinned      bool
		status      health.Status
	}

	pinned := make([]entry, 0)
	sortable := make([]entry, 0, len(rows))

	for i, r := range rows {
		st, ok := rowStatus[r.Title]
		if !ok || st == "" {
			st = health.StatusNoData
		}
		baseIdx := i
		if b, found := baselineOrder[r.Title]; found {
			baseIdx = b
		}
		e := entry{
			origIdx:     i,
			baselineIdx: baseIdx,
			title:       r.Title,
			pinned:      pinnedTitles[r.Title],
			status:      st,
		}
		if e.pinned {
			pinned = append(pinned, e)
		} else {
			sortable = append(sortable, e)
		}
	}

	sort.SliceStable(pinned, func(i, j int) bool {
		if pinned[i].baselineIdx != pinned[j].baselineIdx {
			return pinned[i].baselineIdx < pinned[j].baselineIdx
		}
		return pinned[i].origIdx < pinned[j].origIdx
	})

	sort.SliceStable(sortable, func(i, j int) bool {
		pi := health.Priority(sortable[i].status)
		pj := health.Priority(sortable[j].status)
		if pi != pj {
			return pi < pj
		}
		if sortable[i].baselineIdx != sortable[j].baselineIdx {
			return sortable[i].baselineIdx < sortable[j].baselineIdx
		}
		return sortable[i].origIdx < sortable[j].origIdx
	})

	combined := make([]entry, 0, len(rows))
	combined = append(combined, pinned...)
	combined = append(combined, sortable...)

	perm := make([]int, len(combined))
	decisions := make([]RowOrderDecision, len(combined))
	for newIdx, e := range combined {
		perm[newIdx] = e.origIdx
		decisions[newIdx] = RowOrderDecision{
			Title:         e.title,
			OriginalIndex: e.origIdx,
			NewIndex:      newIdx,
			Pinned:        e.pinned,
			Status:        e.status,
		}
	}
	return perm, decisions
}

// ComputeClassicGridLayout sorts eligible classic panels by health priority (tie-breaking on baseline or current Y, X)
// and packs them into the 24-column classic grid without overlaps or resizing, leaving ineligible panels fixed.
func ComputeClassicGridLayout(
	panels []dashboard.PanelInfo,
	panelStatus map[int]health.Status,
	baselinePos map[int]dashboard.GridPos,
) ([]dashboard.PanelInfo, error) {
	result := make([]dashboard.PanelInfo, len(panels))
	copy(result, panels)

	type sortablePanel struct {
		sliceIdx int
		panel    dashboard.PanelInfo
		basePos  dashboard.GridPos
		status   health.Status
	}

	var fixed []dashboard.GridPos
	var eligible []sortablePanel

	for i, p := range panels {
		if !p.Eligible {
			if p.GridPos.W > 0 && p.GridPos.H > 0 {
				fixed = append(fixed, p.GridPos)
			}
			continue
		}
		st, ok := panelStatus[p.ID]
		if !ok || st == "" {
			st = health.StatusNoData
		}
		base := p.GridPos
		if b, found := baselinePos[p.ID]; found {
			base = b
		}
		eligible = append(eligible, sortablePanel{
			sliceIdx: i,
			panel:    p,
			basePos:  base,
			status:   st,
		})
	}

	sort.SliceStable(eligible, func(i, j int) bool {
		pi := health.Priority(eligible[i].status)
		pj := health.Priority(eligible[j].status)
		if pi != pj {
			return pi < pj
		}
		if eligible[i].basePos.Y != eligible[j].basePos.Y {
			return eligible[i].basePos.Y < eligible[j].basePos.Y
		}
		return eligible[i].basePos.X < eligible[j].basePos.X
	})

	placed := make([]dashboard.GridPos, len(fixed), len(fixed)+len(eligible))
	copy(placed, fixed)

	for _, item := range eligible {
		w := item.panel.GridPos.W
		h := item.panel.GridPos.H
		if w <= 0 || w > dashboard.GridColumns {
			return nil, fmt.Errorf("panel %d has invalid width %d", item.panel.ID, w)
		}
		if h <= 0 {
			return nil, fmt.Errorf("panel %d has invalid height %d", item.panel.ID, h)
		}

		pos := findFirstFit(placed, w, h)
		result[item.sliceIdx].GridPos = pos
		placed = append(placed, pos)
	}

	if err := dashboard.ValidateClassicGridLayout(result); err != nil {
		return nil, err
	}
	return result, nil
}

func findFirstFit(occupied []dashboard.GridPos, w, h int) dashboard.GridPos {
	for y := 0; ; y++ {
		for x := 0; x <= dashboard.GridColumns-w; x++ {
			cand := dashboard.GridPos{X: x, Y: y, W: w, H: h}
			if !overlapsAny(cand, occupied) {
				return cand
			}
		}
	}
}

func overlapsAny(cand dashboard.GridPos, occupied []dashboard.GridPos) bool {
	for _, o := range occupied {
		if cand.X < o.X+o.W &&
			cand.X+cand.W > o.X &&
			cand.Y < o.Y+o.H &&
			cand.Y+cand.H > o.Y {
			return true
		}
	}
	return false
}
