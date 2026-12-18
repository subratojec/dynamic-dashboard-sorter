package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// BackupStore keeps the original panel layout before the first write for each dashboard UID.
type BackupStore struct {
	mu      sync.RWMutex
	records map[string]BackupRecord
}

// NewBackupStore creates an empty in-memory backup store.
func NewBackupStore() *BackupStore {
	return &BackupStore{
		records: make(map[string]BackupRecord),
	}
}

// CaptureOnce records the initial dashboard positions if no backup exists yet for snap.UID.
func (b *BackupStore) CaptureOnce(snap *DashboardSnapshot) {
	if snap == nil || snap.UID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.records[snap.UID]; exists {
		return
	}
	positions := make(map[int]GridPos, len(snap.Panels))
	for _, p := range snap.Panels {
		if p.ID > 0 {
			positions[p.ID] = p.GridPos
		}
	}

	var v2Rows map[string][]string
	if IsV2Snapshot(snap) {
		if st, err := ExtractV2Structure(snap); err == nil {
			v2Rows = make(map[string][]string, len(st.Tabs))
			for _, tab := range st.Tabs {
				keys := make([]string, 0, len(tab.Rows))
				for _, row := range tab.Rows {
					keys = append(keys, v2RowKey(row))
				}
				v2Rows[tab.Title] = keys
			}
		}
	}

	rawJSON, _ := json.Marshal(snap.RawDashboard)
	b.records[snap.UID] = BackupRecord{
		UID:          snap.UID,
		Title:        snap.Title,
		Version:      snap.Version,
		Positions:    positions,
		V2TabRowKeys: v2Rows,
		RawJSON:      rawJSON,
	}
}

func v2RowKey(r V2RowInfo) string {
	firstElem := ""
	if len(r.ElementNames) > 0 {
		firstElem = r.ElementNames[0]
	}
	return r.Title + "::" + firstElem
}

// Get returns the backup for uid, if one exists.
func (b *BackupStore) Get(uid string) (BackupRecord, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	rec, ok := b.records[uid]
	return rec, ok
}

// LoadBackupJSON parses a saved raw dashboard backup JSON and stores its baseline positions/rows for uid.
func (b *BackupStore) LoadBackupJSON(uid string, rawBackup []byte) error {
	if uid == "" {
		return errors.New("dashboard UID is required")
	}
	rawDoc, err := decodeMap(rawBackup)
	if err != nil {
		return fmt.Errorf("decode backup JSON: %w", err)
	}
	spec, ok := rawDoc["spec"].(map[string]any)
	if !ok {
		if dash, okDash := rawDoc["dashboard"].(map[string]any); okDash {
			spec = dash
		} else {
			return errors.New("backup JSON missing spec/dashboard object")
		}
	}

	snap := &DashboardSnapshot{
		UID:          uid,
		Title:        stringField(spec, "title"),
		Version:      intField(spec, "version"),
		RawDocument:  rawDoc,
		RawDashboard: spec,
	}
	if panels, err := extractPanels(spec); err == nil {
		snap.Panels = panels
	}

	b.mu.Lock()
	delete(b.records, uid)
	b.mu.Unlock()
	b.CaptureOnce(snap)
	return nil
}

// Backups returns the BackupStore used by this SafeUpdater.
func (u *SafeUpdater) Backups() *BackupStore {
	return u.backups
}

// AppendMissingV2BaselineRows appends any newly added Grafana v2 rows to an existing baseline backup
// so original rows keep their baseline positions while new rows sit at the end when healthy.
func (b *BackupStore) AppendMissingV2BaselineRows(uid string, st *V2Structure) {
	if uid == "" || st == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	rec, ok := b.records[uid]
	if !ok {
		return
	}
	if rec.V2TabRowKeys == nil {
		rec.V2TabRowKeys = make(map[string][]string, len(st.Tabs))
	}
	for _, tab := range st.Tabs {
		existing := rec.V2TabRowKeys[tab.Title]
		seenTitles := make(map[string]bool, len(existing))
		for _, k := range existing {
			title := k
			if sep := len(k); sep >= 0 {
				for i := 0; i < len(k)-1; i++ {
					if k[i] == ':' && k[i+1] == ':' {
						title = k[:i]
						break
					}
				}
			}
			seenTitles[title] = true
		}
		for _, r := range tab.Rows {
			if !seenTitles[r.Title] {
				existing = append(existing, v2RowKey(r))
				seenTitles[r.Title] = true
			}
		}
		rec.V2TabRowKeys[tab.Title] = existing
	}
	b.records[uid] = rec
}

// SafeUpdater coordinates per-dashboard locking, validation, conflict retries, and backups.
type SafeUpdater struct {
	client     *Client
	backups    *BackupStore
	maxRetries int

	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewSafeUpdater creates a SafeUpdater backed by client and backups.
func NewSafeUpdater(client *Client, backups *BackupStore) *SafeUpdater {
	if backups == nil {
		backups = NewBackupStore()
	}
	return &SafeUpdater{
		client:     client,
		backups:    backups,
		maxRetries: 2,
		locks:      make(map[string]*sync.Mutex),
	}
}

func (u *SafeUpdater) lockFor(uid string) *sync.Mutex {
	u.locksMu.Lock()
	defer u.locksMu.Unlock()
	m, ok := u.locks[uid]
	if !ok {
		m = &sync.Mutex{}
		u.locks[uid] = m
	}
	return m
}

// Inspect reads the latest dashboard snapshot without modifying it.
func (u *SafeUpdater) Inspect(ctx context.Context, uid string) (*DashboardSnapshot, error) {
	return u.client.GetDashboard(ctx, uid)
}

// MovePanel safely repositions or swaps one panel on a classic dashboard with optimistic concurrency.
func (u *SafeUpdater) MovePanel(ctx context.Context, req MoveRequest) (*MoveResult, error) {
	if req.UID == "" {
		return nil, errors.New("dashboard UID is required")
	}
	if req.PanelID <= 0 {
		return nil, errors.New("panelId must be positive")
	}

	mu := u.lockFor(req.UID)
	mu.Lock()
	defer mu.Unlock()

	attempts := u.maxRetries + 1
	if req.DryRun {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		snap, err := u.client.GetDashboard(ctx, req.UID)
		if err != nil {
			return nil, err
		}

		beforePanels := clonePanels(snap.Panels)
		afterPanels, changed, err := computeMove(beforePanels, req)
		if err != nil {
			return nil, err
		}

		result := &MoveResult{
			UID:                     snap.UID,
			Title:                   snap.Title,
			APIMode:                 snap.APIMode,
			DryRun:                  req.DryRun,
			Changed:                 changed,
			PreviousVersion:         snap.Version,
			NewVersion:              snap.Version,
			PreviousResourceVersion: snap.ResourceVersion,
			NewResourceVersion:      snap.ResourceVersion,
			BeforePanels:            beforePanels,
			AfterPanels:             afterPanels,
		}

		if !changed {
			result.Skipped = true
			result.Reason = "panel positions unchanged; write skipped"
			return result, nil
		}

		if req.DryRun {
			result.Skipped = true
			result.Reason = "dry-run enabled; write skipped"
			return result, nil
		}

		u.backups.CaptureOnce(snap)
		if err := applyGridPositions(snap, afterPanels); err != nil {
			return nil, err
		}

		saved, err := u.client.SaveDashboard(ctx, snap, req.Message)
		if err != nil {
			if errors.Is(err, ErrVersionConflict) && attempt+1 < attempts {
				lastErr = err
				continue
			}
			return nil, err
		}

		result.NewVersion = saved.Version
		result.NewResourceVersion = saved.ResourceVersion
		result.AfterPanels = saved.Panels
		return result, nil
	}

	return nil, lastErr
}

// V2TabSortResult describes the outcome of reordering Dashboard v2 rows in a tab.
type V2TabSortResult struct {
	UID                     string   `json:"uid"`
	Title                   string   `json:"title"`
	TabTitle                string   `json:"tabTitle"`
	APIMode                 APIMode  `json:"apiMode"`
	DryRun                  bool     `json:"dryRun"`
	Changed                 bool     `json:"changed"`
	Skipped                 bool     `json:"skipped"`
	Reason                  string   `json:"reason,omitempty"`
	PreviousResourceVersion string   `json:"previousResourceVersion,omitempty"`
	NewResourceVersion      string   `json:"newResourceVersion,omitempty"`
	BeforeRows              []string `json:"beforeRows"`
	AfterRows               []string `json:"afterRows"`
}

// ApplyV2TabReorders reorders rows across one or more tabs in a Dashboard v2 snapshot safely.
// computeFn receives the latest parsed V2Structure and returns a map of tabTitle -> row index permutation.
func (u *SafeUpdater) ApplyV2TabReorders(
	ctx context.Context,
	uid string,
	dryRun bool,
	message string,
	computeFn func(*V2Structure) (map[string][]int, error),
) ([]V2TabSortResult, error) {
	if uid == "" {
		return nil, errors.New("dashboard UID is required")
	}

	mu := u.lockFor(uid)
	mu.Lock()
	defer mu.Unlock()

	attempts := u.maxRetries + 1
	if dryRun {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		snap, err := u.client.GetDashboard(ctx, uid)
		if err != nil {
			return nil, err
		}
		st, err := ExtractV2Structure(snap)
		if err != nil {
			return nil, err
		}

		perms, err := computeFn(st)
		if err != nil {
			return nil, err
		}

		tabByTitle := make(map[string]V2TabInfo, len(st.Tabs))
		for _, t := range st.Tabs {
			tabByTitle[t.Title] = t
		}

		results := make([]V2TabSortResult, 0, len(perms))
		anyChanged := false
		for tabTitle, perm := range perms {
			tab, ok := tabByTitle[tabTitle]
			if !ok {
				return nil, fmt.Errorf("tab %q not found in dashboard %q", tabTitle, uid)
			}
			beforeNames := make([]string, len(tab.Rows))
			for i, r := range tab.Rows {
				beforeNames[i] = r.Title
			}

			if !dryRun && !isIdentityPerm(perm) {
				// Capture original row ordering before ReorderV2Rows mutates snap.RawDashboard.
				u.backups.CaptureOnce(snap)
			}

			changed, err := ReorderV2Rows(snap, tabTitle, perm)
			if err != nil {
				return nil, err
			}
			afterNames := make([]string, len(perm))
			for i, idx := range perm {
				afterNames[i] = tab.Rows[idx].Title
			}
			if changed {
				anyChanged = true
			}
			res := V2TabSortResult{
				UID:                     snap.UID,
				Title:                   snap.Title,
				TabTitle:                tabTitle,
				APIMode:                 snap.APIMode,
				DryRun:                  dryRun,
				Changed:                 changed,
				PreviousResourceVersion: snap.ResourceVersion,
				NewResourceVersion:      snap.ResourceVersion,
				BeforeRows:              beforeNames,
				AfterRows:               afterNames,
			}
			if !changed {
				res.Skipped = true
				res.Reason = "row order unchanged; write skipped"
			} else if dryRun {
				res.Skipped = true
				res.Reason = "dry-run enabled; write skipped"
			}
			results = append(results, res)
		}

		if !anyChanged || dryRun {
			return results, nil
		}

		saved, err := u.client.SaveDashboard(ctx, snap, message)
		if err != nil {
			if errors.Is(err, ErrVersionConflict) && attempt+1 < attempts {
				lastErr = err
				continue
			}
			return nil, err
		}

		for i := range results {
			results[i].NewResourceVersion = saved.ResourceVersion
		}
		return results, nil
	}

	return nil, lastErr
}

// ApplyClassicLayout computes and safely saves a multi-panel classic grid layout update.
func (u *SafeUpdater) ApplyClassicLayout(
	ctx context.Context,
	uid string,
	dryRun bool,
	message string,
	computeFn func([]PanelInfo) ([]PanelInfo, error),
) (*MoveResult, error) {
	if uid == "" {
		return nil, errors.New("dashboard UID is required")
	}

	mu := u.lockFor(uid)
	mu.Lock()
	defer mu.Unlock()

	attempts := u.maxRetries + 1
	if dryRun {
		attempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		snap, err := u.client.GetDashboard(ctx, uid)
		if err != nil {
			return nil, err
		}

		beforePanels := clonePanels(snap.Panels)
		afterPanels, err := computeFn(beforePanels)
		if err != nil {
			return nil, err
		}
		if err := ValidateClassicGridLayout(afterPanels); err != nil {
			return nil, err
		}

		changed := false
		for i := range beforePanels {
			if beforePanels[i].GridPos != afterPanels[i].GridPos {
				changed = true
				break
			}
		}

		result := &MoveResult{
			UID:                     snap.UID,
			Title:                   snap.Title,
			APIMode:                 snap.APIMode,
			DryRun:                  dryRun,
			Changed:                 changed,
			PreviousVersion:         snap.Version,
			NewVersion:              snap.Version,
			PreviousResourceVersion: snap.ResourceVersion,
			NewResourceVersion:      snap.ResourceVersion,
			BeforePanels:            beforePanels,
			AfterPanels:             afterPanels,
		}

		if !changed {
			result.Skipped = true
			result.Reason = "panel positions unchanged; write skipped"
			return result, nil
		}
		if dryRun {
			result.Skipped = true
			result.Reason = "dry-run enabled; write skipped"
			return result, nil
		}

		u.backups.CaptureOnce(snap)
		if err := applyGridPositions(snap, afterPanels); err != nil {
			return nil, err
		}

		saved, err := u.client.SaveDashboard(ctx, snap, message)
		if err != nil {
			if errors.Is(err, ErrVersionConflict) && attempt+1 < attempts {
				lastErr = err
				continue
			}
			return nil, err
		}

		result.NewVersion = saved.Version
		result.NewResourceVersion = saved.ResourceVersion
		result.AfterPanels = saved.Panels
		return result, nil
	}

	return nil, lastErr
}

// RestoreV2FromBackupJSON restores original v2 tab row ordering from a previously saved raw dashboard JSON file
// onto the latest live version of the dashboard using optimistic concurrency.
func (u *SafeUpdater) RestoreV2FromBackupJSON(ctx context.Context, uid string, rawBackup []byte) (*MoveResult, error) {
	if err := u.backups.LoadBackupJSON(uid, rawBackup); err != nil {
		return nil, err
	}
	return u.RestoreBackup(ctx, uid)
}

// RestoreBackup restores the backed-up panel gridPos coordinates (classic) or row order (v2).
func (u *SafeUpdater) RestoreBackup(ctx context.Context, uid string) (*MoveResult, error) {
	if uid == "" {
		return nil, errors.New("dashboard UID is required")
	}
	rec, ok := u.backups.Get(uid)
	if !ok {
		return nil, fmt.Errorf("no backup recorded for dashboard %q", uid)
	}

	mu := u.lockFor(uid)
	mu.Lock()
	defer mu.Unlock()

	snap, err := u.client.GetDashboard(ctx, uid)
	if err != nil {
		return nil, err
	}

	if IsV2Snapshot(snap) && len(rec.V2TabRowKeys) > 0 {
		st, err := ExtractV2Structure(snap)
		if err != nil {
			return nil, err
		}
		anyChanged := false
		for _, tab := range st.Tabs {
			origKeys, ok := rec.V2TabRowKeys[tab.Title]
			if !ok || len(origKeys) != len(tab.Rows) {
				continue
			}
			idxByKey := make(map[string]int, len(tab.Rows))
			for i, r := range tab.Rows {
				idxByKey[v2RowKey(r)] = i
			}
			perm := make([]int, 0, len(origKeys))
			valid := true
			for _, k := range origKeys {
				idx, found := idxByKey[k]
				if !found {
					valid = false
					break
				}
				perm = append(perm, idx)
			}
			if !valid {
				continue
			}
			changed, err := ReorderV2Rows(snap, tab.Title, perm)
			if err != nil {
				return nil, err
			}
			if changed {
				anyChanged = true
			}
		}

		res := &MoveResult{
			UID:                     snap.UID,
			Title:                   snap.Title,
			APIMode:                 snap.APIMode,
			Changed:                 anyChanged,
			PreviousVersion:         snap.Version,
			NewVersion:              snap.Version,
			PreviousResourceVersion: snap.ResourceVersion,
			NewResourceVersion:      snap.ResourceVersion,
		}
		if !anyChanged {
			res.Skipped = true
			res.Reason = "v2 row order already matches backup"
			return res, nil
		}
		saved, err := u.client.SaveDashboard(ctx, snap, "dynamic-dashboard-sorter restore v2 backup")
		if err != nil {
			return nil, err
		}
		res.NewResourceVersion = saved.ResourceVersion
		return res, nil
	}

	beforePanels := clonePanels(snap.Panels)
	afterPanels := clonePanels(snap.Panels)
	changed := false
	for i := range afterPanels {
		if orig, found := rec.Positions[afterPanels[i].ID]; found && afterPanels[i].Eligible {
			if afterPanels[i].GridPos != orig {
				afterPanels[i].GridPos = orig
				changed = true
			}
		}
	}

	result := &MoveResult{
		UID:                     snap.UID,
		Title:                   snap.Title,
		APIMode:                 snap.APIMode,
		Changed:                 changed,
		PreviousVersion:         snap.Version,
		NewVersion:              snap.Version,
		PreviousResourceVersion: snap.ResourceVersion,
		NewResourceVersion:      snap.ResourceVersion,
		BeforePanels:            beforePanels,
		AfterPanels:             afterPanels,
	}

	if !changed {
		result.Skipped = true
		result.Reason = "dashboard already matches backup positions"
		return result, nil
	}

	if err := ValidateClassicGridLayout(afterPanels); err != nil {
		return nil, fmt.Errorf("cannot restore backup cleanly: %w", err)
	}
	if err := applyGridPositions(snap, afterPanels); err != nil {
		return nil, err
	}

	saved, err := u.client.SaveDashboard(ctx, snap, "dynamic-dashboard-sorter restore backup")
	if err != nil {
		return nil, err
	}
	result.NewVersion = saved.Version
	result.NewResourceVersion = saved.ResourceVersion
	result.AfterPanels = saved.Panels
	return result, nil
}

func computeMove(panels []PanelInfo, req MoveRequest) ([]PanelInfo, bool, error) {
	after := clonePanels(panels)

	targetIdx := -1
	for i := range after {
		if after[i].ID == req.PanelID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, false, fmt.Errorf("panel ID %d not found in dashboard", req.PanelID)
	}
	if !after[targetIdx].Eligible {
		return nil, false, fmt.Errorf("panel ID %d is ineligible: %s", req.PanelID, after[targetIdx].IneligibleReason)
	}

	if req.SwapWithPanelID != nil {
		swapIdx := -1
		for i := range after {
			if after[i].ID == *req.SwapWithPanelID {
				swapIdx = i
				break
			}
		}
		if swapIdx < 0 {
			return nil, false, fmt.Errorf("swap target panel ID %d not found in dashboard", *req.SwapWithPanelID)
		}
		if !after[swapIdx].Eligible {
			return nil, false, fmt.Errorf("swap target panel ID %d is ineligible: %s", *req.SwapWithPanelID, after[swapIdx].IneligibleReason)
		}
		if swapIdx == targetIdx {
			return after, false, nil
		}

		origA := after[targetIdx].GridPos
		origB := after[swapIdx].GridPos
		after[targetIdx].GridPos.X, after[targetIdx].GridPos.Y = origB.X, origB.Y
		after[swapIdx].GridPos.X, after[swapIdx].GridPos.Y = origA.X, origA.Y
	} else {
		if req.TargetX == nil && req.TargetY == nil {
			return nil, false, errors.New("specify either x/y coordinates or swapWithPanelId")
		}
		if req.TargetX != nil {
			after[targetIdx].GridPos.X = *req.TargetX
		}
		if req.TargetY != nil {
			after[targetIdx].GridPos.Y = *req.TargetY
		}
	}

	if err := ValidateClassicGridLayout(after); err != nil {
		return nil, false, err
	}

	changed := false
	for i := range panels {
		if panels[i].GridPos != after[i].GridPos {
			changed = true
			break
		}
	}
	return after, changed, nil
}

// ValidateClassicGridLayout ensures all top-level panels fit inside the 24-column grid without overlaps.
func ValidateClassicGridLayout(panels []PanelInfo) error {
	for _, p := range panels {
		if p.GridPos.W <= 0 || p.GridPos.H <= 0 {
			continue
		}
		if p.GridPos.X < 0 || p.GridPos.Y < 0 {
			return fmt.Errorf("panel %d has negative coordinate (%d,%d)", p.ID, p.GridPos.X, p.GridPos.Y)
		}
		if p.GridPos.X+p.GridPos.W > GridColumns {
			return fmt.Errorf("panel %d exceeds %d-column grid (x=%d, w=%d)", p.ID, GridColumns, p.GridPos.X, p.GridPos.W)
		}
	}

	for i := 0; i < len(panels); i++ {
		a := panels[i]
		if a.GridPos.W <= 0 || a.GridPos.H <= 0 {
			continue
		}
		for j := i + 1; j < len(panels); j++ {
			b := panels[j]
			if b.GridPos.W <= 0 || b.GridPos.H <= 0 {
				continue
			}
			if rectsOverlap(a.GridPos, b.GridPos) {
				return fmt.Errorf("layout overlap between panel %d and panel %d", a.ID, b.ID)
			}
		}
	}
	return nil
}

func rectsOverlap(a, b GridPos) bool {
	return a.X < b.X+b.W &&
		a.X+a.W > b.X &&
		a.Y < b.Y+b.H &&
		a.Y+a.H > b.Y
}

// applyGridPositions mutates ONLY gridPos.{x,y,w,h} on matching panels in RawDashboard.
func applyGridPositions(snap *DashboardSnapshot, updated []PanelInfo) error {
	rawPanels, ok := snap.RawDashboard["panels"].([]any)
	if !ok {
		return errors.New("dashboard panels missing or invalid")
	}

	posByID := make(map[int]GridPos, len(updated))
	for _, p := range updated {
		if p.Eligible {
			posByID[p.ID] = p.GridPos
		}
	}

	for _, item := range rawPanels {
		pMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := intField(pMap, "id")
		newPos, shouldUpdate := posByID[id]
		if !shouldUpdate {
			continue
		}

		gpMap, ok := pMap["gridPos"].(map[string]any)
		if !ok {
			gpMap = make(map[string]any)
			pMap["gridPos"] = gpMap
		}
		gpMap["x"] = newPos.X
		gpMap["y"] = newPos.Y
		gpMap["w"] = newPos.W
		gpMap["h"] = newPos.H
	}
	return nil
}

func clonePanels(in []PanelInfo) []PanelInfo {
	out := make([]PanelInfo, len(in))
	copy(out, in)
	return out
}

func isIdentityPerm(perm []int) bool {
	for i, v := range perm {
		if i != v {
			return false
		}
	}
	return true
}
