package sorter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/dashboard"
	"github.com/dynamic-dashboard-sorter/dynamic-dashboard-sorter/pkg/health"
)

func TestRunOnceV2RowSortingAndPrometheusOutageGuard(t *testing.T) {
	var mu sync.Mutex
	var putCount atomic.Int32
	currentRV := "rv-1"
	promDown := atomic.Bool{}
	prodExamUp := atomic.Int32{}
	prodExamUp.Store(1) // Healthy initially

	doc := map[string]any{
		"apiVersion": "dashboard.grafana.app/v2",
		"kind":       "Dashboard",
		"metadata": map[string]any{
			"name":            "grafana-testing-sorter",
			"namespace":       "default",
			"resourceVersion": currentRV,
		},
		"spec": map[string]any{
			"title": "Infrastructure",
			"elements": map[string]any{
				"panel-88": map[string]any{"kind": "Panel", "spec": map[string]any{"id": 88, "title": "ServiceA"}},
				"panel-78": map[string]any{"kind": "Panel", "spec": map[string]any{"id": 78, "title": "Exam"}},
			},
			"layout": map[string]any{
				"kind": "TabsLayout",
				"spec": map[string]any{
					"tabs": []any{
						map[string]any{
							"kind": "TabsLayoutTab",
							"spec": map[string]any{
								"title": "Production",
								"layout": map[string]any{
									"kind": "RowsLayout",
									"spec": map[string]any{
										"rows": []any{
											map[string]any{
												"kind": "RowsLayoutRow",
												"spec": map[string]any{
													"title": "Prod-Web-01",
													"layout": map[string]any{
														"kind": "GridLayout",
														"spec": map[string]any{
															"items": []any{
																map[string]any{"kind": "GridLayoutItem", "spec": map[string]any{"x": 0, "y": 0, "width": 9, "height": 4, "element": map[string]any{"kind": "ElementReference", "name": "panel-88"}}},
															},
														},
													},
												},
											},
											map[string]any{
												"kind": "RowsLayoutRow",
												"spec": map[string]any{
													"title": "Prod-Exam",
													"layout": map[string]any{
														"kind": "GridLayout",
														"spec": map[string]any{
															"items": []any{
																map[string]any{"kind": "GridLayoutItem", "spec": map[string]any{"x": 0, "y": 0, "width": 9, "height": 4, "element": map[string]any{"kind": "ElementReference", "name": "panel-78"}}},
															},
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	grafSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/dashboard.grafana.app/v2/namespaces/default/dashboards/grafana-testing-sorter" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(doc)
		case http.MethodPut:
			putCount.Add(1)
			var incoming map[string]any
			_ = json.NewDecoder(r.Body).Decode(&incoming)
			meta := incoming["metadata"].(map[string]any)
			if meta["resourceVersion"] != currentRV {
				w.WriteHeader(http.StatusConflict)
				return
			}
			currentRV = "rv-2"
			meta["resourceVersion"] = currentRV
			doc = incoming
			_ = json.NewEncoder(w).Encode(doc)
		}
	}))
	defer grafSrv.Close()

	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if promDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		q := r.URL.Query().Get("query")
		val := "1"
		if q == "exam_up" && prodExamUp.Load() == 0 {
			val = "0"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "vector",
				"result": []any{
					map[string]any{"metric": map[string]string{}, "value": []any{1700000000, val}},
				},
			},
		})
	}))
	defer promSrv.Close()

	gClient, _ := dashboard.NewClient(dashboard.ClientConfig{BaseURL: grafSrv.URL, APIMode: dashboard.APIModeResourceV2})
	updater := dashboard.NewSafeUpdater(gClient, nil)
	pClient, _ := health.NewPrometheusClient(health.PrometheusConfig{BaseURL: promSrv.URL})

	cfg := health.DashboardSortConfig{
		UID:     "grafana-testing-sorter",
		Enabled: true,
		APIMode: dashboard.APIModeResourceV2,
		Tabs: []health.TabRuleConfig{
			{
				TabTitle: "Production",
				Enabled:  true,
				Rows: []health.RowRuleConfig{
					{RowTitle: "Prod-Web-01", Checks: []health.CheckRule{{Name: "Web01", Expr: "web01_up", Kind: health.RuleUpOne}}},
					{RowTitle: "Prod-Exam", Checks: []health.CheckRule{{Name: "Exam", Expr: "exam_up", Kind: health.RuleUpOne}}},
				},
			},
		},
	}

	ctx := context.Background()

	// 1. Both healthy -> order unchanged -> no write!
	rep, err := RunOnce(ctx, updater, pClient, cfg)
	if err != nil {
		t.Fatalf("RunOnce healthy: %v", err)
	}
	if rep.Changed || !rep.Skipped || putCount.Load() != 0 {
		t.Fatalf("expected no-op skip on healthy tie, got %+v puts=%d", rep, putCount.Load())
	}

	// 2. Prometheus outage -> error returned, zero writes!
	promDown.Store(true)
	if _, err := RunOnce(ctx, updater, pClient, cfg); err == nil {
		t.Fatal("expected error when Prometheus is unavailable")
	}
	if putCount.Load() != 0 {
		t.Fatalf("expected zero writes during Prometheus outage, got %d", putCount.Load())
	}
	promDown.Store(false)

	// 3. Prod-Exam goes critical -> moves above Prod-Web-01!
	prodExamUp.Store(0)
	rep, err = RunOnce(ctx, updater, pClient, cfg)
	if err != nil {
		t.Fatalf("RunOnce critical: %v", err)
	}
	if !rep.Changed || rep.Skipped || putCount.Load() != 1 {
		t.Fatalf("expected 1 write on critical move, got %+v puts=%d", rep, putCount.Load())
	}
	if rep.V2TabResults[0].AfterRows[0] != "Prod-Exam" {
		t.Fatalf("expected Prod-Exam moved to top, got %v", rep.V2TabResults[0].AfterRows)
	}

	// 4. Prod-Exam recovers -> automatically moves back to its original position below Prod-Web-01!
	prodExamUp.Store(1)
	rep, err = RunOnce(ctx, updater, pClient, cfg)
	if err != nil {
		t.Fatalf("RunOnce recovery: %v", err)
	}
	if !rep.Changed || rep.Skipped {
		t.Fatalf("expected changed=true skipped=false on recovery, got %+v", rep)
	}
	if rep.V2TabResults[0].AfterRows[0] != "Prod-Web-01" || rep.V2TabResults[0].AfterRows[1] != "Prod-Exam" {
		t.Fatalf("expected original row order restored on recovery, got %v", rep.V2TabResults[0].AfterRows)
	}

	// 5. RestoreBackup should now report unchanged since automatic recovery already restored original order.
	restored, err := updater.RestoreBackup(ctx, "grafana-testing-sorter")
	if err != nil || !restored.Skipped {
		t.Fatalf("expected RestoreBackup skipped after auto-recovery, got %+v err=%v", restored, err)
	}
}

func TestSchedulerStartStopAndOverlapProtection(t *testing.T) {
	grafSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "dashboard.grafana.app/v2",
			"metadata":   map[string]any{"name": "d1", "resourceVersion": "rv-1"},
			"spec": map[string]any{
				"title":    "D1",
				"elements": map[string]any{},
				"layout": map[string]any{
					"kind": "RowsLayout",
					"spec": map[string]any{"rows": []any{}},
				},
			},
		})
	}))
	defer grafSrv.Close()

	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"result": []any{}}})
	}))
	defer promSrv.Close()

	gClient, _ := dashboard.NewClient(dashboard.ClientConfig{BaseURL: grafSrv.URL, APIMode: dashboard.APIModeResourceV2})
	pClient, _ := health.NewPrometheusClient(health.PrometheusConfig{BaseURL: promSrv.URL})
	mgr := NewSchedulerManager(dashboard.NewSafeUpdater(gClient, nil), pClient, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if err := mgr.Start(ctx, health.DashboardSortConfig{
		UID:             "d1",
		Enabled:         true,
		IntervalSeconds: 1,
		DryRun:          true,
		Tabs:            []health.TabRuleConfig{{TabTitle: "", Enabled: true}},
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	time.Sleep(150 * time.Millisecond)
	st, ok := mgr.Status("d1")
	if !ok || !st.Running || st.LastRunAt == nil {
		t.Fatalf("expected active scheduler state with initial run, got %+v ok=%v", st, ok)
	}

	mgr.Stop("d1")
	st, _ = mgr.Status("d1")
	if st.Running {
		t.Fatal("expected Running=false after Stop")
	}
}

func TestRunOnceAutoDiscoversNewRowAndSortsIt(t *testing.T) {
	currentRV := "rv-1"
	doc := map[string]any{
		"apiVersion": "dashboard.grafana.app/v2",
		"kind":       "Dashboard",
		"metadata":   map[string]any{"name": "d-auto", "namespace": "default", "resourceVersion": currentRV},
		"spec": map[string]any{
			"title": "Auto",
			"elements": map[string]any{
				"panel-1": map[string]any{
					"kind": "Panel",
					"spec": map[string]any{
						"id":    1,
						"title": "Existing",
						"data":  map[string]any{"spec": map[string]any{"queries": []any{map[string]any{"spec": map[string]any{"refId": "A", "query": map[string]any{"group": "prometheus", "spec": map[string]any{"expr": "ok_metric"}}}}}}},
					},
				},
				"panel-99": map[string]any{
					"kind": "Panel",
					"spec": map[string]any{
						"id":    99,
						"title": "New Critical Server",
						"data":  map[string]any{"spec": map[string]any{"queries": []any{map[string]any{"spec": map[string]any{"refId": "A", "query": map[string]any{"group": "prometheus", "spec": map[string]any{"expr": "down_metric"}}}}}}},
					},
				},
			},
			"layout": map[string]any{
				"kind": "TabsLayout",
				"spec": map[string]any{
					"tabs": []any{
						map[string]any{
							"kind": "TabsLayoutTab",
							"spec": map[string]any{
								"title": "Production",
								"layout": map[string]any{
									"kind": "RowsLayout",
									"spec": map[string]any{
										"rows": []any{
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "Row-Healthy", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-1"}}}}}}}},
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "Row-BrandNew", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-99"}}}}}}}},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	grafSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(doc)
		case http.MethodPut:
			var incoming map[string]any
			_ = json.NewDecoder(r.Body).Decode(&incoming)
			currentRV = "rv-2"
			incoming["metadata"].(map[string]any)["resourceVersion"] = currentRV
			doc = incoming
			_ = json.NewEncoder(w).Encode(doc)
		}
	}))
	defer grafSrv.Close()

	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		val := "1"
		if r.URL.Query().Get("query") == "down_metric" {
			val = "0"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "vector",
				"result":     []any{map[string]any{"metric": map[string]string{}, "value": []any{1700000000, val}}},
			},
		})
	}))
	defer promSrv.Close()

	gClient, _ := dashboard.NewClient(dashboard.ClientConfig{BaseURL: grafSrv.URL, APIMode: dashboard.APIModeResourceV2})
	pClient, _ := health.NewPrometheusClient(health.PrometheusConfig{BaseURL: promSrv.URL})
	updater := dashboard.NewSafeUpdater(gClient, nil)

	auto := true
	cfg := health.DashboardSortConfig{
		UID:              "d-auto",
		Enabled:          true,
		APIMode:          dashboard.APIModeResourceV2,
		AutoDiscoverRows: &auto,
		Tabs: []health.TabRuleConfig{
			{
				TabTitle: "Production",
				Enabled:  true,
				Rows: []health.RowRuleConfig{
					{RowTitle: "Row-Healthy", Checks: []health.CheckRule{{Name: "ok", Expr: "ok_metric", Kind: health.RuleUpOne}}},
				},
			},
		},
	}

	var syncedCfg *health.DashboardSortConfig
	rep, err := RunOnceWithSync(context.Background(), updater, pClient, cfg, func(updated health.DashboardSortConfig) error {
		syncedCfg = &updated
		return nil
	})
	if err != nil {
		t.Fatalf("RunOnceWithSync: %v", err)
	}
	if len(rep.DiscoveredRows) != 1 || rep.DiscoveredRows[0] != "Production/Row-BrandNew" {
		t.Fatalf("expected Production/Row-BrandNew discovered, got %v", rep.DiscoveredRows)
	}
	if syncedCfg == nil || len(syncedCfg.Tabs[0].Rows) != 2 {
		t.Fatalf("expected persisted config callback with 2 rows, got %+v", syncedCfg)
	}
	if !rep.Changed || rep.V2TabResults[0].AfterRows[0] != "Row-BrandNew" {
		t.Fatalf("expected newly discovered critical row sorted to top, got %+v", rep.V2TabResults)
	}
}
