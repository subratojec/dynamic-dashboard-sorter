package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClassifyValuesAndMultiSeriesWorstWins(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		switch q {
		case "cpu_util":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result": []any{
						map[string]any{"metric": map[string]string{"core": "0"}, "value": []any{1700000000, "25.4"}},
						map[string]any{"metric": map[string]string{"core": "1"}, "value": []any{1700000000, "84.2"}},
					},
				},
			})
		case "http_probe":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result": []any{
						map[string]any{"metric": map[string]string{"site": "A"}, "value": []any{1700000000, "200"}},
						map[string]any{"metric": map[string]string{"site": "B"}, "value": []any{1700000000, "404"}},
					},
				},
			})
		case "isp_links":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result": []any{
						map[string]any{"metric": map[string]string{"id": "5"}, "value": []any{1700000000, "2"}},
						map[string]any{"metric": map[string]string{"id": "6"}, "value": []any{1700000000, "0"}},
						map[string]any{"metric": map[string]string{"id": "7"}, "value": []any{1700000000, "1"}},
					},
				},
			})
		case "empty_metric":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "success",
				"data": map[string]any{
					"resultType": "vector",
					"result":     []any{},
				},
			})
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("prom down"))
		}
	}))
	defer srv.Close()

	client, err := NewPrometheusClient(PrometheusConfig{BaseURL: srv.URL})
	if err != nil {
		t.Fatalf("NewPrometheusClient: %v", err)
	}
	ctx := context.Background()

	cpuRes, err := client.EvaluateRule(ctx, CheckRule{
		Name:              "CPU",
		Expr:              "cpu_util",
		Kind:              RuleThresholdHigh,
		WarningThreshold:  70,
		CriticalThreshold: 80,
	})
	if err != nil || cpuRes.Status != StatusCritical {
		t.Fatalf("expected critical for CPU=84.2, got %+v err=%v", cpuRes, err)
	}

	httpRes, err := client.EvaluateRule(ctx, CheckRule{
		Name: "HTTP",
		Expr: "http_probe",
		Kind: RuleHTTPStatus,
	})
	if err != nil || httpRes.Status != StatusWarning {
		t.Fatalf("expected warning for HTTP 404, got %+v err=%v", httpRes, err)
	}

	ispRes, err := client.EvaluateRule(ctx, CheckRule{
		Name: "ISP",
		Expr: "isp_links",
		Kind: RuleISPLink,
	})
	if err != nil || ispRes.Status != StatusCritical {
		t.Fatalf("expected critical for ISP link=1, got %+v err=%v", ispRes, err)
	}

	emptyRes, err := client.EvaluateRule(ctx, CheckRule{
		Name: "Empty",
		Expr: "empty_metric",
		Kind: RuleUpOne,
	})
	if err != nil || emptyRes.Status != StatusNoData {
		t.Fatalf("expected no-data for empty vector, got %+v err=%v", emptyRes, err)
	}

	// Prometheus unavailability must return an error so caller aborts unsafe dashboard writes.
	if _, err := client.EvaluateRule(ctx, CheckRule{Name: "Broken", Expr: "fail"}); err == nil {
		t.Fatal("expected error when Prometheus returns HTTP 500")
	}
}
