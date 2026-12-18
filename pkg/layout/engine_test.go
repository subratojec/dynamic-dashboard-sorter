package layout

import (
	"testing"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

func TestComputeV2RowPermutationPinnedAndStableOrder(t *testing.T) {
	rows := []dashboard.V2RowInfo{
		{Index: 0, Title: "ON PREM"},
		{Index: 1, Title: "Cloud Apps"},
		{Index: 2, Title: "Prod-Web-01"},
		{Index: 3, Title: "Prod-App-02"},
		{Index: 4, Title: "Prod-Exam"},
		{Index: 5, Title: "Prod-API-03"},
	}

	statuses := map[string]health.Status{
		"ON PREM":     health.StatusHealthy,
		"Cloud Apps":  health.StatusHealthy,
		"Prod-Web-01": health.StatusHealthy,
		"Prod-App-02": health.StatusWarning,
		"Prod-Exam":   health.StatusCritical,
		"Prod-API-03": health.StatusNoData,
	}
	pinned := map[string]bool{
		"ON PREM":    true,
		"Cloud Apps": true,
	}

	perm, decisions := ComputeV2RowPermutation(rows, statuses, pinned, nil)
	// Expected: ON PREM (0), Cloud Apps (1), Prod-Exam (4, critical), Prod-App-02 (3, warning), Prod-Web-01 (2, healthy), Prod-API-03 (5, no-data)
	want := []int{0, 1, 4, 3, 2, 5}
	for i := range want {
		if perm[i] != want[i] {
			t.Fatalf("perm[%d] = %d, want %d (full perm=%v, decisions=%+v)", i, perm[i], want[i], perm, decisions)
		}
	}
}

func TestComputeV2RowPermutationRestoresBaselineWhenRecovered(t *testing.T) {
	// Live Grafana currently has Prod-Exam at index 0 because of a previous critical incident.
	currentRows := []dashboard.V2RowInfo{
		{Index: 0, Title: "Prod-Exam"},
		{Index: 1, Title: "ON PREM"},
		{Index: 2, Title: "Prod-Web-01"},
	}
	baseline := map[string]int{
		"ON PREM":     0,
		"Prod-Web-01": 1,
		"Prod-Exam":   2,
	}
	allHealthy := map[string]health.Status{
		"Prod-Exam":   health.StatusHealthy,
		"ON PREM":     health.StatusHealthy,
		"Prod-Web-01": health.StatusHealthy,
	}

	perm, _ := ComputeV2RowPermutation(currentRows, allHealthy, nil, baseline)
	// Expected original order: ON PREM (1), Prod-Web-01 (2), Prod-Exam (0).
	want := []int{1, 2, 0}
	for i := range want {
		if perm[i] != want[i] {
			t.Fatalf("perm[%d] = %d, want %d (perm=%v)", i, perm[i], want[i], perm)
		}
	}
}

func TestComputeClassicGridMixedWidthsAndIneligibleFixed(t *testing.T) {
	panels := []dashboard.PanelInfo{
		{ID: 1, Type: "row", GridPos: dashboard.GridPos{X: 0, Y: 0, W: 24, H: 1}, Eligible: false},
		{ID: 2, Title: "Healthy Big", Type: "stat", GridPos: dashboard.GridPos{X: 0, Y: 1, W: 12, H: 4}, Eligible: true},
		{ID: 3, Title: "Warning Small", Type: "stat", GridPos: dashboard.GridPos{X: 12, Y: 1, W: 6, H: 4}, Eligible: true},
		{ID: 4, Title: "Critical Small", Type: "stat", GridPos: dashboard.GridPos{X: 18, Y: 1, W: 6, H: 4}, Eligible: true},
		{ID: 5, Title: "Critical Wide", Type: "stat", GridPos: dashboard.GridPos{X: 0, Y: 5, W: 12, H: 4}, Eligible: true},
	}

	statuses := map[int]health.Status{
		2: health.StatusHealthy,
		3: health.StatusWarning,
		4: health.StatusCritical,
		5: health.StatusCritical,
	}

	out, err := ComputeClassicGridLayout(panels, statuses, nil)
	if err != nil {
		t.Fatalf("ComputeClassicGridLayout: %v", err)
	}

	// Row panel ID 1 must stay fixed at y=0.
	if out[0].GridPos.Y != 0 {
		t.Fatalf("row panel moved: %+v", out[0])
	}
	// Critical panel 4 (6w) and Critical panel 5 (12w) should pack into y=1 (x=0 and x=6).
	if out[3].GridPos.Y != 1 || out[3].GridPos.X != 0 || out[3].GridPos.W != 6 {
		t.Fatalf("expected panel 4 at (0,1,6,4), got %+v", out[3].GridPos)
	}
	if out[4].GridPos.Y != 1 || out[4].GridPos.X != 6 || out[4].GridPos.W != 12 {
		t.Fatalf("expected panel 5 at (6,1,12,4), got %+v", out[4].GridPos)
	}
	// Warning panel 3 (6w) fits cleanly right beside them at (18,1,6,4)!
	if out[2].GridPos.Y != 1 || out[2].GridPos.X != 18 || out[2].GridPos.W != 6 {
		t.Fatalf("expected panel 3 at (18,1,6,4), got %+v", out[2].GridPos)
	}
	// Healthy panel 2 (12w) moves down to y=5.
	if out[1].GridPos.Y != 5 || out[1].GridPos.X != 0 || out[1].GridPos.W != 12 {
		t.Fatalf("expected panel 2 at (0,5,12,4), got %+v", out[1].GridPos)
	}
}
