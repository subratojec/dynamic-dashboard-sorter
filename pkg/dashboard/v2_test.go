package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExtractAndReorderV2TabsRows(t *testing.T) {
	snap := &DashboardSnapshot{
		UID:     "grafana-testing-sorter",
		APIMode: APIModeResourceV2,
		RawDashboard: map[string]any{
			"title": "Infrastructure",
			"elements": map[string]any{
				"panel-88": map[string]any{
					"kind": "Panel",
					"spec": map[string]any{
						"id":    88,
						"title": "Prod-Web-01 Server",
						"vizConfig": map[string]any{
							"group": "stat",
						},
						"data": map[string]any{
							"spec": map[string]any{
								"queries": []any{
									map[string]any{
										"spec": map[string]any{
											"refId": "A",
											"query": map[string]any{
												"group":      "prometheus",
												"datasource": map[string]any{"name": "prom-main"},
												"spec": map[string]any{
													"expr":         `up{job="prod-cadvisor",server_name="prod-web-01"}`,
													"legendFormat": "Server Status",
												},
											},
										},
									},
								},
							},
						},
					},
				},
				"panel-78": map[string]any{
					"kind": "Panel",
					"spec": map[string]any{
						"id":    78,
						"title": "Prod-Exam Server",
						"vizConfig": map[string]any{
							"group": "stat",
						},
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
											map[string]any{
												"kind": "RowsLayoutRow",
												"spec": map[string]any{
													"title": "Prod-Web-01",
													"layout": map[string]any{
														"kind": "GridLayout",
														"spec": map[string]any{
															"items": []any{
																map[string]any{
																	"kind": "GridLayoutItem",
																	"spec": map[string]any{
																		"x": 0, "y": 0, "width": 9, "height": 4,
																		"element": map[string]any{"kind": "ElementReference", "name": "panel-88"},
																	},
																},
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
																map[string]any{
																	"kind": "GridLayoutItem",
																	"spec": map[string]any{
																		"x": 0, "y": 0, "width": 9, "height": 4,
																		"element": map[string]any{"kind": "ElementReference", "name": "panel-78"},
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
			},
		},
	}

	st, err := ExtractV2Structure(snap)
	if err != nil {
		t.Fatalf("ExtractV2Structure: %v", err)
	}
	if len(st.Tabs) != 1 || st.Tabs[0].Title != "Production" || len(st.Tabs[0].Rows) != 2 {
		t.Fatalf("unexpected v2 tabs structure: %+v", st)
	}
	if st.Elements["panel-88"].Queries[0].Expr == "" {
		t.Fatal("expected PromQL query extracted for panel-88")
	}

	// Identity order must be no-op.
	changed, err := ReorderV2Rows(snap, "Production", []int{0, 1})
	if err != nil || changed {
		t.Fatalf("expected changed=false err=nil for identity order, got changed=%v err=%v", changed, err)
	}

	// Swap row 1 ("Prod-Exam") above row 0 ("Prod-Web-01").
	changed, err = ReorderV2Rows(snap, "Production", []int{1, 0})
	if err != nil || !changed {
		t.Fatalf("expected changed=true err=nil, got changed=%v err=%v", changed, err)
	}

	stAfter, err := ExtractV2Structure(snap)
	if err != nil {
		t.Fatalf("ExtractV2Structure after reorder: %v", err)
	}
	if stAfter.Tabs[0].Rows[0].Title != "Prod-Exam" || stAfter.Tabs[0].Rows[1].Title != "Prod-Web-01" {
		t.Fatalf("unexpected row order after swap: %+v", stAfter.Tabs[0].Rows)
	}

	// Reject duplicate or out-of-range permutations.
	if _, err := ReorderV2Rows(snap, "Production", []int{0, 0}); err == nil {
		t.Fatal("expected error on duplicate row index")
	}
}

func TestRestoreV2FromBackupJSON(t *testing.T) {
	origDoc := map[string]any{
		"apiVersion": "dashboard.grafana.app/v2",
		"kind":       "Dashboard",
		"metadata":   map[string]any{"name": "d1", "namespace": "default", "resourceVersion": "rv-1"},
		"spec": map[string]any{
			"title": "D1",
			"elements": map[string]any{
				"panel-1": map[string]any{"kind": "Panel", "spec": map[string]any{"id": 1}},
				"panel-2": map[string]any{"kind": "Panel", "spec": map[string]any{"id": 2}},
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
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "RowA", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-1"}}}}}}}},
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "RowB", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-2"}}}}}}}},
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
	backupBytes, _ := json.Marshal(origDoc)

	// Live Grafana currently has RowB before RowA at rv-5.
	liveDoc := map[string]any{
		"apiVersion": "dashboard.grafana.app/v2",
		"kind":       "Dashboard",
		"metadata":   map[string]any{"name": "d1", "namespace": "default", "resourceVersion": "rv-5"},
		"spec": map[string]any{
			"title":    "D1",
			"elements": origDoc["spec"].(map[string]any)["elements"],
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
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "RowB", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-2"}}}}}}}},
											map[string]any{"kind": "RowsLayoutRow", "spec": map[string]any{"title": "RowA", "layout": map[string]any{"kind": "GridLayout", "spec": map[string]any{"items": []any{map[string]any{"spec": map[string]any{"element": map[string]any{"name": "panel-1"}}}}}}}},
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

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(liveDoc)
		case http.MethodPut:
			var incoming map[string]any
			_ = json.NewDecoder(r.Body).Decode(&incoming)
			if incoming["metadata"].(map[string]any)["resourceVersion"] != "rv-5" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			incoming["metadata"].(map[string]any)["resourceVersion"] = "rv-6"
			liveDoc = incoming
			_ = json.NewEncoder(w).Encode(liveDoc)
		}
	}))
	defer srv.Close()

	client, _ := NewClient(ClientConfig{BaseURL: srv.URL, APIMode: APIModeResourceV2})
	updater := NewSafeUpdater(client, nil)

	res, err := updater.RestoreV2FromBackupJSON(context.Background(), "d1", backupBytes)
	if err != nil {
		t.Fatalf("RestoreV2FromBackupJSON: %v", err)
	}
	if !res.Changed || res.NewResourceVersion != "rv-6" {
		t.Fatalf("expected changed=true rv-6, got %+v", res)
	}
	st, _ := ExtractV2Structure(&DashboardSnapshot{RawDashboard: liveDoc["spec"].(map[string]any)})
	if st.Tabs[0].Rows[0].Title != "RowA" {
		t.Fatalf("expected RowA restored first, got %+v", st.Tabs[0].Rows)
	}
}
