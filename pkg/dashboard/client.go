package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ClientConfig configures communication with the target Grafana server.
type ClientConfig struct {
	BaseURL   string
	Token     string
	Namespace string
	APIMode   APIMode
	Timeout   time.Duration
}

// Client reads and writes Grafana dashboards while preserving all non-layout fields.
type Client struct {
	baseURL    string
	token      string
	namespace  string
	apiMode    APIMode
	httpClient *http.Client
}

// NewClient constructs a Grafana Dashboard HTTP API client.
func NewClient(cfg ClientConfig) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, errors.New("grafana base URL is required")
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, fmt.Errorf("invalid grafana base URL: %w", err)
	}

	ns := strings.TrimSpace(cfg.Namespace)
	if ns == "" {
		ns = "default"
	}

	mode := cfg.APIMode
	if mode == "" {
		mode = APIModeAuto
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	return &Client{
		baseURL:   base,
		token:     strings.TrimSpace(cfg.Token),
		namespace: ns,
		apiMode:   mode,
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}, nil
}

// GetDashboard fetches the latest dashboard document and parses its classic panel layout.
func (c *Client) GetDashboard(ctx context.Context, uid string) (*DashboardSnapshot, error) {
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return nil, errors.New("dashboard UID is required")
	}

	switch c.apiMode {
	case APIModeResourceV2:
		return c.getResourceDashboard(ctx, uid, "v2", APIModeResourceV2)
	case APIModeResourceV2Beta1:
		return c.getResourceDashboard(ctx, uid, "v2beta1", APIModeResourceV2Beta1)
	case APIModeResourceV1:
		return c.getResourceDashboard(ctx, uid, "v1", APIModeResourceV1)
	case APIModeResourceV1Beta1:
		return c.getResourceDashboard(ctx, uid, "v1beta1", APIModeResourceV1Beta1)
	case APIModeLegacy:
		return c.getLegacyDashboard(ctx, uid)
	case APIModeAuto:
		snap, err := c.getResourceDashboard(ctx, uid, "v1", APIModeResourceV1)
		if err == nil {
			return snap, nil
		}
		if !isFallbackEligible(err) {
			return nil, err
		}

		snap, err = c.getResourceDashboard(ctx, uid, "v1beta1", APIModeResourceV1Beta1)
		if err == nil {
			return snap, nil
		}
		if !isFallbackEligible(err) {
			return nil, err
		}

		return c.getLegacyDashboard(ctx, uid)
	default:
		return nil, fmt.Errorf("unsupported API mode: %s", c.apiMode)
	}
}

// SaveDashboard persists a modified snapshot using optimistic concurrency for its API mode.
func (c *Client) SaveDashboard(ctx context.Context, snap *DashboardSnapshot, message string) (*DashboardSnapshot, error) {
	if snap == nil || snap.RawDocument == nil || snap.RawDashboard == nil {
		return nil, errors.New("valid dashboard snapshot is required")
	}

	switch snap.APIMode {
	case APIModeResourceV2:
		return c.saveResourceDashboard(ctx, snap, "v2")
	case APIModeResourceV2Beta1:
		return c.saveResourceDashboard(ctx, snap, "v2beta1")
	case APIModeResourceV1:
		return c.saveResourceDashboard(ctx, snap, "v1")
	case APIModeResourceV1Beta1:
		return c.saveResourceDashboard(ctx, snap, "v1beta1")
	case APIModeLegacy:
		return c.saveLegacyDashboard(ctx, snap, message)
	default:
		return nil, fmt.Errorf("cannot save snapshot with unknown API mode: %s", snap.APIMode)
	}
}

func (c *Client) getResourceDashboard(ctx context.Context, uid, apiVer string, mode APIMode) (*DashboardSnapshot, error) {
	endpoint := fmt.Sprintf("%s/apis/dashboard.grafana.app/%s/namespaces/%s/dashboards/%s",
		c.baseURL, url.PathEscape(apiVer), url.PathEscape(c.namespace), url.PathEscape(uid))

	status, body, err := c.doJSON(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, &httpStatusError{status: status, body: string(body), base: ErrDashboardNotFound}
	}
	if status < 200 || status >= 300 {
		return nil, &httpStatusError{status: status, body: string(body)}
	}

	rawDoc, err := decodeMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode resource dashboard: %w", err)
	}

	spec, ok := rawDoc["spec"].(map[string]any)
	if !ok {
		return nil, errors.New("resource dashboard missing spec object")
	}
	meta, _ := rawDoc["metadata"].(map[string]any)

	snap := &DashboardSnapshot{
		UID:             uid,
		Title:           stringField(spec, "title"),
		Namespace:       c.namespace,
		APIMode:         mode,
		Version:         intField(spec, "version"),
		ResourceVersion: stringField(meta, "resourceVersion"),
		RawDocument:     rawDoc,
		RawDashboard:    spec,
	}
	if annotations, ok := meta["annotations"].(map[string]any); ok {
		snap.FolderUID = stringField(annotations, "grafana.app/folder")
	}
	if snap.UID == "" {
		snap.UID = stringField(meta, "name")
	}
	if snap.UID == "" {
		snap.UID = stringField(spec, "uid")
	}

	panels, err := extractPanels(spec)
	if err != nil {
		return nil, err
	}
	snap.Panels = panels
	return snap, nil
}

func (c *Client) saveResourceDashboard(ctx context.Context, snap *DashboardSnapshot, apiVer string) (*DashboardSnapshot, error) {
	endpoint := fmt.Sprintf("%s/apis/dashboard.grafana.app/%s/namespaces/%s/dashboards/%s",
		c.baseURL, url.PathEscape(apiVer), url.PathEscape(c.namespace), url.PathEscape(snap.UID))

	payload, err := json.Marshal(snap.RawDocument)
	if err != nil {
		return nil, fmt.Errorf("marshal resource dashboard: %w", err)
	}

	status, body, err := c.doJSON(ctx, http.MethodPut, endpoint, payload)
	if err != nil {
		return nil, err
	}
	if status == http.StatusConflict || status == http.StatusPreconditionFailed {
		return nil, fmt.Errorf("%w (HTTP %d)", ErrVersionConflict, status)
	}
	if status < 200 || status >= 300 {
		return nil, &httpStatusError{status: status, body: string(body)}
	}

	rawDoc, err := decodeMap(body)
	if err != nil {
		// Some servers may return minimal metadata; re-read to confirm new resourceVersion.
		return c.getResourceDashboard(ctx, snap.UID, apiVer, snap.APIMode)
	}

	spec, ok := rawDoc["spec"].(map[string]any)
	if !ok {
		return c.getResourceDashboard(ctx, snap.UID, apiVer, snap.APIMode)
	}
	meta, _ := rawDoc["metadata"].(map[string]any)
	panels, err := extractPanels(spec)
	if err != nil {
		return nil, err
	}

	return &DashboardSnapshot{
		UID:             snap.UID,
		Title:           stringField(spec, "title"),
		FolderUID:       snap.FolderUID,
		Namespace:       c.namespace,
		APIMode:         snap.APIMode,
		Version:         intField(spec, "version"),
		ResourceVersion: stringField(meta, "resourceVersion"),
		Panels:          panels,
		RawDocument:     rawDoc,
		RawDashboard:    spec,
	}, nil
}

func (c *Client) getLegacyDashboard(ctx context.Context, uid string) (*DashboardSnapshot, error) {
	endpoint := fmt.Sprintf("%s/api/dashboards/uid/%s", c.baseURL, url.PathEscape(uid))

	status, body, err := c.doJSON(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, &httpStatusError{status: status, body: string(body), base: ErrDashboardNotFound}
	}
	if status < 200 || status >= 300 {
		return nil, &httpStatusError{status: status, body: string(body)}
	}

	rawDoc, err := decodeMap(body)
	if err != nil {
		return nil, fmt.Errorf("decode legacy dashboard: %w", err)
	}

	dash, ok := rawDoc["dashboard"].(map[string]any)
	if !ok {
		return nil, errors.New("legacy response missing dashboard object")
	}
	meta, _ := rawDoc["meta"].(map[string]any)

	panels, err := extractPanels(dash)
	if err != nil {
		return nil, err
	}

	return &DashboardSnapshot{
		UID:          uid,
		Title:        stringField(dash, "title"),
		FolderUID:    stringField(meta, "folderUid"),
		APIMode:      APIModeLegacy,
		Version:      intField(dash, "version"),
		Panels:       panels,
		RawDocument:  rawDoc,
		RawDashboard: dash,
	}, nil
}

func (c *Client) saveLegacyDashboard(ctx context.Context, snap *DashboardSnapshot, message string) (*DashboardSnapshot, error) {
	endpoint := fmt.Sprintf("%s/api/dashboards/db", c.baseURL)

	reqBody := map[string]any{
		"dashboard": snap.RawDashboard,
		"overwrite": false, // Enforce Grafana version check so stale writes fail instead of silently overwriting.
	}
	if snap.FolderUID != "" {
		reqBody["folderUid"] = snap.FolderUID
	}
	if strings.TrimSpace(message) != "" {
		reqBody["message"] = strings.TrimSpace(message)
	} else {
		reqBody["message"] = "dynamic-dashboard-sorter Phase 1 layout update"
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal legacy save request: %w", err)
	}

	status, body, err := c.doJSON(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return nil, err
	}
	if status == http.StatusPreconditionFailed || status == http.StatusConflict ||
		(status >= 400 && strings.Contains(string(body), "version-mismatch")) {
		return nil, fmt.Errorf("%w (HTTP %d)", ErrVersionConflict, status)
	}
	if status < 200 || status >= 300 {
		return nil, &httpStatusError{status: status, body: string(body)}
	}

	// Re-read after write so caller receives the authoritative saved version and panels.
	return c.getLegacyDashboard(ctx, snap.UID)
}

// SavePluginJSONData merges patch into the plugin's Grafana jsonData via /api/plugins/{id}/settings.
func (c *Client) SavePluginJSONData(ctx context.Context, pluginID string, patch map[string]any) error {
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return errors.New("plugin ID is required")
	}

	endpoint := fmt.Sprintf("%s/api/plugins/%s/settings", c.baseURL, url.PathEscape(pluginID))
	status, body, err := c.doJSON(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &httpStatusError{status: status, body: string(body)}
	}

	var current struct {
		Enabled  bool           `json:"enabled"`
		Pinned   bool           `json:"pinned"`
		JSONData map[string]any `json:"jsonData"`
	}
	if err := json.Unmarshal(body, &current); err != nil {
		return fmt.Errorf("decode plugin settings response: %w", err)
	}
	if current.JSONData == nil {
		current.JSONData = make(map[string]any)
	}
	for k, v := range patch {
		current.JSONData[k] = v
	}

	payload, err := json.Marshal(map[string]any{
		"enabled":  current.Enabled,
		"pinned":   current.Pinned,
		"jsonData": current.JSONData,
	})
	if err != nil {
		return err
	}

	postStatus, postBody, err := c.doJSON(ctx, http.MethodPost, endpoint, payload)
	if err != nil {
		return err
	}
	if postStatus < 200 || postStatus >= 300 {
		return &httpStatusError{status: postStatus, body: string(postBody)}
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body []byte) (int, []byte, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, respBytes, nil
}

type httpStatusError struct {
	status int
	body   string
	base   error
}

func (e *httpStatusError) Error() string {
	msg := strings.TrimSpace(e.body)
	if len(msg) > 256 {
		msg = msg[:256] + "..."
	}
	if e.base != nil {
		return fmt.Sprintf("%v (HTTP %d: %s)", e.base, e.status, msg)
	}
	return fmt.Sprintf("grafana API error HTTP %d: %s", e.status, msg)
}

func (e *httpStatusError) Unwrap() error {
	return e.base
}

func isFallbackEligible(err error) bool {
	var httpErr *httpStatusError
	if !errors.As(err, &httpErr) {
		return false
	}
	return httpErr.status == http.StatusNotFound || httpErr.status == http.StatusMethodNotAllowed
}

func decodeMap(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func extractPanels(dash map[string]any) ([]PanelInfo, error) {
	rawPanels, ok := dash["panels"]
	if !ok || rawPanels == nil {
		return nil, nil
	}
	slice, ok := rawPanels.([]any)
	if !ok {
		return nil, errors.New("dashboard panels field is not an array")
	}

	panels := make([]PanelInfo, 0, len(slice))
	for _, item := range slice {
		pMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		info := PanelInfo{
			ID:    intField(pMap, "id"),
			Title: stringField(pMap, "title"),
			Type:  stringField(pMap, "type"),
		}

		if gpMap, ok := pMap["gridPos"].(map[string]any); ok {
			info.GridPos = GridPos{
				X: intField(gpMap, "x"),
				Y: intField(gpMap, "y"),
				W: intField(gpMap, "w"),
				H: intField(gpMap, "h"),
			}
		}

		info.Eligible, info.IneligibleReason = classifyPanelEligibility(pMap, info)
		panels = append(panels, info)
	}
	return panels, nil
}

func classifyPanelEligibility(pMap map[string]any, info PanelInfo) (bool, string) {
	if info.ID <= 0 {
		return false, "missing positive panel ID"
	}
	if info.Type == "row" {
		return false, "row panel (unsupported in classic-only Phase 1)"
	}
	if stringField(pMap, "repeat") != "" {
		return false, "repeated panel (unsupported)"
	}
	if pMap["libraryPanel"] != nil {
		return false, "library panel (unsupported)"
	}
	if nested, ok := pMap["panels"].([]any); ok && len(nested) > 0 {
		return false, "nested panel container (unsupported)"
	}
	if info.GridPos.W <= 0 || info.GridPos.H <= 0 {
		return false, "missing valid gridPos dimensions"
	}
	return true, ""
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key].(string)
	if !ok {
		return ""
	}
	return v
}

func intField(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case json.Number:
		i, err := v.Int64()
		if err == nil {
			return int(i)
		}
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}
