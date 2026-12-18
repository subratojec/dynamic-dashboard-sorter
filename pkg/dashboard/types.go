package dashboard

import "errors"

// GridColumns is the standard Grafana classic dashboard grid width.
const GridColumns = 24

// APIMode selects which Grafana Dashboard HTTP API to use.
type APIMode string

const (
	// APIModeAuto tries Grafana's resource API (v1, then v1beta1) and falls back to legacy /api/dashboards.
	APIModeAuto APIMode = "auto"
	// APIModeResourceV1 uses /apis/dashboard.grafana.app/v1/namespaces/{ns}/dashboards/{uid}.
	APIModeResourceV1 APIMode = "resource-v1"
	// APIModeResourceV1Beta1 uses /apis/dashboard.grafana.app/v1beta1/namespaces/{ns}/dashboards/{uid}.
	APIModeResourceV1Beta1 APIMode = "resource-v1beta1"
	// APIModeResourceV2 uses /apis/dashboard.grafana.app/v2/namespaces/{ns}/dashboards/{uid}.
	APIModeResourceV2 APIMode = "resource-v2"
	// APIModeResourceV2Beta1 uses /apis/dashboard.grafana.app/v2beta1/namespaces/{ns}/dashboards/{uid}.
	APIModeResourceV2Beta1 APIMode = "resource-v2beta1"
	// APIModeLegacy uses /api/dashboards/uid/{uid} and /api/dashboards/db.
	APIModeLegacy APIMode = "legacy"
)

// ErrVersionConflict indicates Grafana rejected the write because the dashboard changed concurrently.
var ErrVersionConflict = errors.New("dashboard version conflict: stale snapshot discarded")

// ErrDashboardNotFound indicates the requested dashboard UID does not exist.
var ErrDashboardNotFound = errors.New("dashboard not found")

// GridPos represents a classic Grafana panel's grid coordinates and size.
type GridPos struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// PanelInfo summarizes a top-level dashboard panel and whether Phase 1/classic layout supports moving it.
type PanelInfo struct {
	ID               int     `json:"id"`
	Title            string  `json:"title"`
	Type             string  `json:"type"`
	GridPos          GridPos `json:"gridPos"`
	Eligible         bool    `json:"eligible"`
	IneligibleReason string  `json:"ineligibleReason,omitempty"`
}

// DashboardSnapshot holds the parsed metadata/panels alongside the lossless raw JSON document.
type DashboardSnapshot struct {
	UID             string         `json:"uid"`
	Title           string         `json:"title"`
	FolderUID       string         `json:"folderUid,omitempty"`
	Namespace       string         `json:"namespace,omitempty"`
	APIMode         APIMode        `json:"apiMode"`
	Version         int            `json:"version"`
	ResourceVersion string         `json:"resourceVersion,omitempty"`
	Panels          []PanelInfo    `json:"panels"`
	RawDocument     map[string]any `json:"-"`
	RawDashboard    map[string]any `json:"-"`
}

// MoveRequest describes a safe single-panel layout change for Phase 1 verification.
type MoveRequest struct {
	UID             string `json:"uid"`
	PanelID         int    `json:"panelId"`
	TargetX         *int   `json:"x,omitempty"`
	TargetY         *int   `json:"y,omitempty"`
	SwapWithPanelID *int   `json:"swapWithPanelId,omitempty"`
	DryRun          bool   `json:"dryRun"`
	Message         string `json:"message,omitempty"`
}

// MoveResult describes the outcome of a dry-run or live panel move.
type MoveResult struct {
	UID                     string      `json:"uid"`
	Title                   string      `json:"title"`
	APIMode                 APIMode     `json:"apiMode"`
	DryRun                  bool        `json:"dryRun"`
	Changed                 bool        `json:"changed"`
	Skipped                 bool        `json:"skipped"`
	Reason                  string      `json:"reason,omitempty"`
	PreviousVersion         int         `json:"previousVersion"`
	NewVersion              int         `json:"newVersion"`
	PreviousResourceVersion string      `json:"previousResourceVersion,omitempty"`
	NewResourceVersion      string      `json:"newResourceVersion,omitempty"`
	BeforePanels            []PanelInfo `json:"beforePanels"`
	AfterPanels             []PanelInfo `json:"afterPanels"`
}

// BackupRecord stores the original panel positions (classic) or row order (v2) captured before the first layout change.
type BackupRecord struct {
	UID          string              `json:"uid"`
	Title        string              `json:"title"`
	Version      int                 `json:"version"`
	Positions    map[int]GridPos     `json:"positions,omitempty"`
	V2TabRowKeys map[string][]string `json:"v2TabRowKeys,omitempty"`
	RawJSON      []byte              `json:"-"`
}
