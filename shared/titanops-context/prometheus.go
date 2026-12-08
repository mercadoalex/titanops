package observe

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

const (
	prometheusMaxBody    = 4 << 20
	prometheusMaxSamples = 10000
	prometheusMaxExpr    = 8 << 10
)

// PrometheusConfig configures a Prometheus (or compatible, such as Mimir or VictoriaMetrics) Source.
type PrometheusConfig struct {
	// URL is the base URL, for example https://prometheus.monitoring.svc:9090. A path prefix is kept.
	URL string
	// BearerToken is optional. It is sent as an Authorization header and never appears in errors.
	BearerToken string
}

// PrometheusSource answers instant queries through the HTTP API (/api/v1/query).
type PrometheusSource struct {
	cfg PrometheusConfig
	f   *export.Fetcher
	now func() time.Time
}

// NewPrometheusSource builds a Source. opts are the same options the sinks take (network policy, TLS,
// timeout, retries), so the same rules apply: https only by default, no private or metadata
// addresses unless allowed, no redirects, no proxy.
func NewPrometheusSource(cfg PrometheusConfig, opts ...export.Option) *PrometheusSource {
	return &PrometheusSource{cfg: cfg, f: export.NewFetcher(opts...), now: time.Now}
}

func (p *PrometheusSource) Name() string { return "prometheus" }

func (p *PrometheusSource) Capabilities() Capabilities { return Capabilities{MetricsQuery: true} }

// ErrBadResponse is returned when the server's answer is not a usable Prometheus vector or scalar.
var ErrBadResponse = errors.New("unexpected response from prometheus")

type promResponse struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

type promVectorItem struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

// Query runs an instant query. Vector and scalar results are supported. NaN samples and samples
// beyond the limit are counted in Dropped. Error text from the server is not returned, only the HTTP
// status or the Prometheus error type, so a query or internal detail is never echoed.
func (p *PrometheusSource) Query(ctx stdctx.Context, q SignalQuery) (SignalResult, error) {
	if strings.TrimSpace(q.Expr) == "" {
		return SignalResult{}, errors.New("empty query")
	}
	if len(q.Expr) > prometheusMaxExpr {
		return SignalResult{}, fmt.Errorf("query longer than %d bytes", prometheusMaxExpr)
	}
	base, err := url.Parse(strings.TrimSpace(p.cfg.URL))
	if err != nil || base.Host == "" {
		return SignalResult{}, errors.New("prometheus URL is not valid")
	}
	base.Path = strings.TrimSuffix(base.Path, "/") + "/api/v1/query"
	vals := url.Values{"query": {q.Expr}}
	if !q.At.IsZero() {
		vals.Set("time", strconv.FormatFloat(float64(q.At.UnixMilli())/1000, 'f', 3, 64))
	}
	base.RawQuery = vals.Encode()

	var headers map[string]string
	if p.cfg.BearerToken != "" {
		headers = map[string]string{"Authorization": "Bearer " + p.cfg.BearerToken}
	}
	res, err := p.f.Get(ctx, base.String(), headers, prometheusMaxBody)
	if err != nil {
		return SignalResult{}, err
	}

	var pr promResponse
	if err := json.Unmarshal(res.Body, &pr); err != nil {
		return SignalResult{}, fmt.Errorf("%w: not JSON", ErrBadResponse)
	}
	if pr.Status != "success" {
		return SignalResult{}, fmt.Errorf("%w: status %q type %q", ErrBadResponse, truncate(pr.Status, 20), truncate(pr.ErrorType, 40))
	}

	out := SignalResult{ObservedAt: p.now()}
	switch pr.Data.ResultType {
	case "vector":
		var items []promVectorItem
		if err := json.Unmarshal(pr.Data.Result, &items); err != nil {
			return SignalResult{}, fmt.Errorf("%w: bad vector", ErrBadResponse)
		}
		for _, it := range items {
			s, ok := parseSample(it.Metric, it.Value)
			if !ok || len(out.Samples) >= prometheusMaxSamples {
				out.Dropped++
				continue
			}
			out.Samples = append(out.Samples, s)
		}
	case "scalar":
		var v [2]any
		if err := json.Unmarshal(pr.Data.Result, &v); err != nil {
			return SignalResult{}, fmt.Errorf("%w: bad scalar", ErrBadResponse)
		}
		if s, ok := parseSample(nil, v); ok {
			out.Samples = append(out.Samples, s)
		} else {
			out.Dropped++
		}
	default:
		return SignalResult{}, fmt.Errorf("%w: result type %q is not supported", ErrBadResponse, truncate(pr.Data.ResultType, 20))
	}
	return out, nil
}

// parseSample reads [unixSeconds(float), "value"]. NaN and unparsable values are rejected.
func parseSample(labels map[string]string, v [2]any) (Sample, bool) {
	ts, ok := v[0].(float64)
	str, ok2 := v[1].(string)
	if !ok || !ok2 {
		return Sample{}, false
	}
	val, err := strconv.ParseFloat(str, 64)
	if err != nil || math.IsNaN(val) {
		return Sample{}, false
	}
	sec, frac := math.Modf(ts)
	return Sample{Labels: labels, Value: val, Time: time.Unix(int64(sec), int64(frac*1e9)).UTC()}, true
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
