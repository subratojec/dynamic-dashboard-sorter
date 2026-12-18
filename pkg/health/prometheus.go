package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Status represents a normalized health state ordered by priority (Critical -> Warning -> Healthy -> NoData).
type Status string

const (
	StatusCritical Status = "critical"
	StatusWarning  Status = "warning"
	StatusHealthy  Status = "healthy"
	StatusNoData   Status = "no-data"
)

// Priority returns the numeric sorting priority (lower value = higher urgency near top).
func Priority(s Status) int {
	switch s {
	case StatusCritical:
		return 1
	case StatusWarning:
		return 2
	case StatusHealthy:
		return 3
	case StatusNoData:
		return 4
	default:
		return 4
	}
}

// WorstStatus returns whichever of a or b has higher urgency (lower Priority number).
func WorstStatus(a, b Status) Status {
	if Priority(a) <= Priority(b) {
		return a
	}
	return b
}

// RuleKind defines how a PromQL query's numeric value(s) map to health Status.
type RuleKind string

const (
	// RuleUpOne treats value >= 1 as Healthy and < 1 (e.g. 0) as Critical.
	RuleUpOne RuleKind = "up_one"
	// RuleHTTPStatus treats 200..399 as Healthy, 400..499 as Warning, and 0 or >= 500 as Critical.
	RuleHTTPStatus RuleKind = "http_status"
	// RuleThresholdHigh treats >= CriticalThreshold as Critical, >= WarningThreshold as Warning, else Healthy.
	RuleThresholdHigh RuleKind = "threshold_high"
	// RuleThresholdLow treats <= CriticalThreshold as Critical, <= WarningThreshold as Warning, else Healthy.
	RuleThresholdLow RuleKind = "threshold_low"
	// RuleISPLink treats FortiGate fgVWLHealthCheckLinkState (0 or 2 = Healthy/UP, 1 = Critical/DOWN).
	RuleISPLink RuleKind = "isp_link"
)

// CheckRule defines one Prometheus health query associated with a panel or row target.
type CheckRule struct {
	Name              string   `json:"name"`
	PanelID           int      `json:"panelId,omitempty"`
	Expr              string   `json:"expr"`
	Kind              RuleKind `json:"kind"`
	WarningThreshold  float64  `json:"warningThreshold,omitempty"`
	CriticalThreshold float64  `json:"criticalThreshold,omitempty"`
	NoDataAs          Status   `json:"noDataAs,omitempty"`
}

// CheckResult captures the evaluated health outcome of a single CheckRule.
type CheckResult struct {
	RuleName    string    `json:"ruleName"`
	PanelID     int       `json:"panelId,omitempty"`
	Status      Status    `json:"status"`
	SeriesCount int       `json:"seriesCount"`
	MaxValue    *float64  `json:"maxValue,omitempty"`
	MinValue    *float64  `json:"minValue,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	EvaluatedAt time.Time `json:"evaluatedAt"`
}

// PrometheusClient queries a Prometheus HTTP API (/api/v1/query) and evaluates CheckRules.
type PrometheusClient struct {
	baseURL     string
	bearerToken string
	httpClient  *http.Client
}

// PrometheusConfig configures the Prometheus HTTP evaluator.
type PrometheusConfig struct {
	BaseURL     string
	BearerToken string
	Timeout     time.Duration
}

// NewPrometheusClient constructs a PrometheusClient with safe timeouts.
func NewPrometheusClient(cfg PrometheusConfig) (*PrometheusClient, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, errors.New("prometheus base URL is required")
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, fmt.Errorf("invalid prometheus base URL: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &PrometheusClient{
		baseURL:     base,
		bearerToken: strings.TrimSpace(cfg.BearerToken),
		httpClient:  &http.Client{Timeout: timeout},
	}, nil
}

type promQueryResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType,omitempty"`
	Error     string `json:"error,omitempty"`
	Data      struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// EvaluateRule queries Prometheus for rule.Expr and maps returned series to a single CheckResult.
// Transport or Prometheus query errors return an explicit error so callers skip unsafe layout writes.
func (p *PrometheusClient) EvaluateRule(ctx context.Context, rule CheckRule) (CheckResult, error) {
	expr := strings.TrimSpace(rule.Expr)
	if expr == "" {
		return CheckResult{}, fmt.Errorf("rule %q has empty PromQL expression", rule.Name)
	}

	endpoint := fmt.Sprintf("%s/api/v1/query?query=%s", p.baseURL, url.QueryEscape(expr))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return CheckResult{}, err
	}
	req.Header.Set("Accept", "application/json")
	if p.bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.bearerToken)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return CheckResult{}, fmt.Errorf("prometheus unreachable for %q: %w", rule.Name, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return CheckResult{}, fmt.Errorf("read prometheus response for %q: %w", rule.Name, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CheckResult{}, fmt.Errorf("prometheus HTTP %d for %q: %s", resp.StatusCode, rule.Name, strings.TrimSpace(string(body)))
	}

	var parsed promQueryResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return CheckResult{}, fmt.Errorf("decode prometheus response for %q: %w", rule.Name, err)
	}
	if parsed.Status != "success" {
		return CheckResult{}, fmt.Errorf("prometheus query error (%s) for %q: %s", parsed.ErrorType, rule.Name, parsed.Error)
	}

	now := time.Now().UTC()
	if len(parsed.Data.Result) == 0 {
		st := StatusNoData
		if rule.NoDataAs != "" {
			st = rule.NoDataAs
		}
		return CheckResult{
			RuleName:    rule.Name,
			PanelID:     rule.PanelID,
			Status:      st,
			SeriesCount: 0,
			Detail:      "empty result vector",
			EvaluatedAt: now,
		}, nil
	}

	var (
		worst       Status
		minVal      float64
		maxVal      float64
		validValues int
	)

	for _, sample := range parsed.Data.Result {
		valStr, ok := sample.Value[1].(string)
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(valStr, 64)
		if err != nil {
			continue
		}

		if validValues == 0 {
			minVal = v
			maxVal = v
			worst = ClassifyValue(rule, v)
		} else {
			if v < minVal {
				minVal = v
			}
			if v > maxVal {
				maxVal = v
			}
			worst = WorstStatus(worst, ClassifyValue(rule, v))
		}
		validValues++
	}

	if validValues == 0 {
		st := StatusNoData
		if rule.NoDataAs != "" {
			st = rule.NoDataAs
		}
		return CheckResult{
			RuleName:    rule.Name,
			PanelID:     rule.PanelID,
			Status:      st,
			SeriesCount: len(parsed.Data.Result),
			Detail:      "no parseable numeric samples",
			EvaluatedAt: now,
		}, nil
	}

	return CheckResult{
		RuleName:    rule.Name,
		PanelID:     rule.PanelID,
		Status:      worst,
		SeriesCount: validValues,
		MinValue:    &minVal,
		MaxValue:    &maxVal,
		EvaluatedAt: now,
	}, nil
}

// AggregateChecks reduces a slice of CheckResults into a single overall status.
// Any Critical beats Warning, Warning beats Healthy, and NoData is returned if all checks are NoData
// (or if any check is NoData while none are Critical/Warning? By default, Healthy beats NoData when at least one check is Healthy unless treatPartialNoDataAsNoData=true).
func AggregateChecks(results []CheckResult) Status {
	if len(results) == 0 {
		return StatusNoData
	}
	overall := StatusNoData
	hasHealthy := false
	for _, r := range results {
		switch r.Status {
		case StatusCritical:
			return StatusCritical
		case StatusWarning:
			overall = StatusWarning
		case StatusHealthy:
			hasHealthy = true
		}
	}
	if overall == StatusWarning {
		return StatusWarning
	}
	if hasHealthy {
		return StatusHealthy
	}
	return StatusNoData
}

// ClassifyValue maps a single numeric PromQL sample value according to rule.Kind.
func ClassifyValue(rule CheckRule, val float64) Status {
	kind := rule.Kind
	if kind == "" {
		kind = RuleUpOne
	}

	switch kind {
	case RuleUpOne:
		if val >= 1 {
			return StatusHealthy
		}
		return StatusCritical

	case RuleHTTPStatus:
		switch {
		case val >= 200 && val < 400:
			return StatusHealthy
		case val >= 400 && val < 500:
			return StatusWarning
		default:
			return StatusCritical
		}

	case RuleThresholdHigh:
		crit := rule.CriticalThreshold
		if crit <= 0 {
			crit = 80
		}
		warn := rule.WarningThreshold
		if warn <= 0 {
			warn = 70
		}
		if val >= crit {
			return StatusCritical
		}
		if val >= warn {
			return StatusWarning
		}
		return StatusHealthy

	case RuleThresholdLow:
		if val <= rule.CriticalThreshold {
			return StatusCritical
		}
		if val <= rule.WarningThreshold {
			return StatusWarning
		}
		return StatusHealthy

	case RuleISPLink:
		switch int(val) {
		case 0, 2:
			return StatusHealthy
		case 1:
			return StatusCritical
		default:
			return StatusWarning
		}

	default:
		return StatusNoData
	}
}
