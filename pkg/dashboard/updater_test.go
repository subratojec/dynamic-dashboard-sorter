package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func intPtr(v int) *int { return &v }

func TestAutoModeResourceV1PreserveFieldsAndNoOpSkip(t *testing.T) {
	var putCount atomic.Int32
	currentRV := "rv-10"
	currentVersion := 3

	doc := map[string]any{
		"apiVersion": "dashboard.grafana.app/v1",
		"kind":       "Dashboard",
		"metadata": map[string]any{
			"name":            "test-dash",
			"namespace":       "default",
			"resourceVersion": currentRV,
			"annotations": map[string]any{
				"grafana.app/folder": "ops-folder",
			},
		},
		"spec": map[string]any{
			"title":   "Phase 1 Test",
			"version": currentVersion,
			"templating": map[string]any{
				"list": []any{map[string]any{"name": "env", "type": "query"}},
			},
			"panels": []any{
				map[string]any{
					"id":         1,
					"title":      "Server Health",
					"type":       "stat",
					"gridPos":    map[string]any{"x": 0, "y": 0, "w": 12, "h": 8},
					"datasource": map[string]any{"type": "prometheus", "uid": "prom-main"},
					"targets":    []any{map[string]any{"expr": `up{server_name="dev-2-replica"}`, "refId": "A"}},
					"options":    map[string]any{"colorMode": "background"},
					"fieldConfig": map[string]any{
						"defaults": map[string]any{"unit": "none"},
					},
				},
				map[string]any{
					"id":      2,
					"title":   "Website Availability",
					"type":    "stat",
					"gridPos": map[string]any{"x": 12, "y": 0, "w": 12, "h": 8},
					"targets": []any{map[string]any{"expr": `probe_success{website_name="ExampleSite"}`, "refId": "A"}},
				},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/test-dash" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
		case http.MethodPut:
			putCount.Add(1)
			var incoming map[string]any
			if err := json.NewDecoder(r.Body).Decode(&incoming); err != nil {
				t.Fatalf("decode PUT body: %v", err)
			}
			meta := incoming["metadata"].(map[string]any)
			if meta["resourceVersion"] != currentRV {
				w.WriteHeader(http.StatusConflict)
				return
			}
			// Verify non-layout fields remained intact.
			spec := incoming["spec"].(map[string]any)
			panels := spec["panels"].([]any)
			p1 := panels[0].(map[string]any)
			targets := p1["targets"].([]any)
			expr := targets[0].(map[string]any)["expr"]
			if expr != `up{server_name="dev-2-replica"}` {
				t.Fatalf("panel 1 query mutated: %v", expr)
			}
			if spec["templating"] == nil {
				t.Fatal("templating lost on PUT")
			}

			currentVersion++
			currentRV = "rv-11"
			meta["resourceVersion"] = currentRV
			spec["version"] = currentVersion
			doc = incoming
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(doc)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL: srv.URL,
		Token:   "secret-token",
		APIMode: APIModeAuto,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	updater := NewSafeUpdater(client, nil)
	ctx := context.Background()

	// 1. Swap panel 1 and panel 2.
	res, err := updater.MovePanel(ctx, MoveRequest{
		UID:             "test-dash",
		PanelID:         1,
		SwapWithPanelID: intPtr(2),
	})
	if err != nil {
		t.Fatalf("MovePanel swap: %v", err)
	}
	if res.APIMode != APIModeResourceV1 {
		t.Fatalf("expected resource-v1, got %s", res.APIMode)
	}
	if !res.Changed || res.Skipped {
		t.Fatalf("expected changed=true skipped=false, got %+v", res)
	}
	if res.PreviousResourceVersion != "rv-10" || res.NewResourceVersion != "rv-11" {
		t.Fatalf("unexpected resourceVersions: %s -> %s", res.PreviousResourceVersion, res.NewResourceVersion)
	}
	if res.AfterPanels[0].GridPos.X != 12 || res.AfterPanels[1].GridPos.X != 0 {
		t.Fatalf("unexpected swapped gridPos: %+v", res.AfterPanels)
	}

	// 2. Move panel 1 to its current X=12, Y=0 -> must skip write.
	beforePuts := putCount.Load()
	noOp, err := updater.MovePanel(ctx, MoveRequest{
		UID:     "test-dash",
		PanelID: 1,
		TargetX: intPtr(12),
		TargetY: intPtr(0),
	})
	if err != nil {
		t.Fatalf("MovePanel no-op: %v", err)
	}
	if !noOp.Skipped || noOp.Changed {
		t.Fatalf("expected no-op skip, got %+v", noOp)
	}
	if putCount.Load() != beforePuts {
		t.Fatalf("expected no PUT on no-op, got %d -> %d", beforePuts, putCount.Load())
	}

	// 3. Restore backup -> returns panel 1 to X=0 and panel 2 to X=12.
	restored, err := updater.RestoreBackup(ctx, "test-dash")
	if err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if !restored.Changed || restored.AfterPanels[0].GridPos.X != 0 || restored.AfterPanels[1].GridPos.X != 12 {
		t.Fatalf("unexpected restore result: %+v", restored)
	}
}

func TestLegacyFallbackAndConflictRetry(t *testing.T) {
	var attempts atomic.Int32
	version := 5
	panel1Y := 0
	panel2Y := 8

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/apis/") {
			http.NotFound(w, r)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/dashboards/uid/legacy-1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"meta": map[string]any{"folderUid": "fld-1"},
				"dashboard": map[string]any{
					"uid":     "legacy-1",
					"title":   "Legacy Dash",
					"version": version,
					"panels": []any{
						map[string]any{"id": 10, "title": "CPU", "type": "timeseries", "gridPos": map[string]any{"x": 0, "y": panel1Y, "w": 24, "h": 8}},
						map[string]any{"id": 20, "title": "RAM", "type": "timeseries", "gridPos": map[string]any{"x": 0, "y": panel2Y, "w": 24, "h": 8}},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/dashboards/db":
			n := attempts.Add(1)
			var payload map[string]any
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload["overwrite"] != false {
				t.Fatalf("expected overwrite=false for optimistic locking, got %v", payload["overwrite"])
			}
			// Simulate concurrent edit on first save attempt.
			if n == 1 {
				version = 6
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"status":"version-mismatch","message":"someone updated the dashboard"}`))
				return
			}
			dash := payload["dashboard"].(map[string]any)
			if intField(dash, "version") != 6 {
				t.Fatalf("expected retry to use refreshed version 6, got %v", dash["version"])
			}
			panels := dash["panels"].([]any)
			panel1Y = intField(panels[0].(map[string]any)["gridPos"].(map[string]any), "y")
			panel2Y = intField(panels[1].(map[string]any)["gridPos"].(map[string]any), "y")
			version = 7
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "version": version})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewClient(ClientConfig{
		BaseURL: srv.URL,
		APIMode: APIModeAuto,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	updater := NewSafeUpdater(client, nil)

	res, err := updater.MovePanel(context.Background(), MoveRequest{
		UID:             "legacy-1",
		PanelID:         10,
		SwapWithPanelID: intPtr(20),
	})
	if err != nil {
		t.Fatalf("MovePanel conflict retry failed: %v", err)
	}
	if res.APIMode != APIModeLegacy {
		t.Fatalf("expected legacy API mode, got %s", res.APIMode)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 save attempts (1 conflict + 1 retry), got %d", attempts.Load())
	}
	if res.NewVersion != 7 {
		t.Fatalf("expected new version 7, got %d", res.NewVersion)
	}
}

func TestOverlapAndIneligiblePanelsRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/dashboards/uid/guard-1" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"meta": map[string]any{},
			"dashboard": map[string]any{
				"uid":     "guard-1",
				"title":   "Guard Test",
				"version": 1,
				"panels": []any{
					map[string]any{"id": 1, "title": "Row", "type": "row", "gridPos": map[string]any{"x": 0, "y": 0, "w": 24, "h": 1}},
					map[string]any{"id": 2, "title": "P1", "type": "stat", "gridPos": map[string]any{"x": 0, "y": 1, "w": 12, "h": 8}},
					map[string]any{"id": 3, "title": "P2", "type": "stat", "gridPos": map[string]any{"x": 12, "y": 1, "w": 12, "h": 8}},
					map[string]any{"id": 4, "title": "Repeated", "type": "stat", "repeat": "host", "gridPos": map[string]any{"x": 0, "y": 9, "w": 12, "h": 8}},
				},
			},
		})
	}))
	defer srv.Close()

	client, _ := NewClient(ClientConfig{BaseURL: srv.URL, APIMode: APIModeLegacy})
	updater := NewSafeUpdater(client, nil)
	ctx := context.Background()

	// Moving onto P2's coordinates must fail overlap validation.
	_, err := updater.MovePanel(ctx, MoveRequest{
		UID:     "guard-1",
		PanelID: 2,
		TargetX: intPtr(12),
		TargetY: intPtr(1),
	})
	if err == nil || !strings.Contains(err.Error(), "overlap") {
		t.Fatalf("expected overlap error, got %v", err)
	}

	// Moving a row panel must fail eligibility check.
	_, err = updater.MovePanel(ctx, MoveRequest{
		UID:     "guard-1",
		PanelID: 1,
		TargetY: intPtr(20),
	})
	if err == nil || !strings.Contains(err.Error(), "ineligible") {
		t.Fatalf("expected ineligible error for row panel, got %v", err)
	}

	// Moving a repeated panel must fail eligibility check.
	_, err = updater.MovePanel(ctx, MoveRequest{
		UID:     "guard-1",
		PanelID: 4,
		TargetY: intPtr(20),
	})
	if err == nil || !strings.Contains(err.Error(), "ineligible") {
		t.Fatalf("expected ineligible error for repeated panel, got %v", err)
	}

	// Missing dashboard returns ErrDashboardNotFound.
	_, err = updater.Inspect(ctx, "does-not-exist")
	if !errors.Is(err, ErrDashboardNotFound) {
		t.Fatalf("expected ErrDashboardNotFound, got %v", err)
	}
}
