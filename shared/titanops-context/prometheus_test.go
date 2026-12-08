package observe

import (
	stdctx "context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	export "github.com/mercadoalex/titanops/shared/titanops-export"
)

type promServer struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
	code int
	body string
}

func newProm(t *testing.T, code int, body string) *promServer {
	t.Helper()
	ps := &promServer{code: code, body: body}
	ps.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.mu.Lock()
		ps.reqs = append(ps.reqs, r)
		code, body := ps.code, ps.body
		ps.mu.Unlock()
		w.WriteHeader(code)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(ps.Close)
	return ps
}

func (p *promServer) count() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.reqs) }

func (p *promServer) opts() []export.Option {
	return []export.Option{
		export.WithNetworkPolicy(export.NetworkPolicy{AllowPrivateNetworks: true}),
		export.WithTLSConfig(p.Client().Transport.(*http.Transport).TLSClientConfig),
		export.WithRetry(2, time.Millisecond),
	}
}

const vec = `{"status":"success","data":{"resultType":"vector","result":[
 {"metric":{"pod":"a","namespace":"prod"},"value":[1700000000.5,"0.75"]},
 {"metric":{"pod":"b"},"value":[1700000000.5,"NaN"]},
 {"metric":{"pod":"c"},"value":[1700000000.5,"+Inf"]},
 {"metric":{"pod":"d"},"value":["bad","1"]}]}}`

func TestPrometheusVector(t *testing.T) {
	srv := newProm(t, 200, vec)
	p := NewPrometheusSource(PrometheusConfig{URL: srv.URL, BearerToken: "tok"}, srv.opts()...)
	res, err := p.Query(stdctx.Background(), SignalQuery{Expr: `up{job="x"}`, At: time.Unix(1700000000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Samples) != 2 || res.Dropped != 2 {
		t.Fatalf("want 2 samples and 2 dropped (NaN and malformed), got %d and %d", len(res.Samples), res.Dropped)
	}
	if s := res.Samples[0]; s.Labels["pod"] != "a" || s.Value != 0.75 || s.Time.UnixMilli() != 1700000000500 {
		t.Errorf("unexpected sample %+v", s)
	}
	r := srv.reqs[0]
	if r.URL.Path != "/api/v1/query" || r.URL.Query().Get("query") != `up{job="x"}` || r.URL.Query().Get("time") != "1700000000.000" {
		t.Errorf("unexpected request %s", r.URL.String())
	}
	if r.Header.Get("Authorization") != "Bearer tok" {
		t.Error("bearer token not sent")
	}
	if !p.Capabilities().MetricsQuery || p.Name() != "prometheus" {
		t.Error("identity")
	}
}

func TestPrometheusKeepsPathPrefix(t *testing.T) {
	srv := newProm(t, 200, `{"status":"success","data":{"resultType":"scalar","result":[1700000000,"3"]}}`)
	p := NewPrometheusSource(PrometheusConfig{URL: srv.URL + "/prom/"}, srv.opts()...)
	res, err := p.Query(stdctx.Background(), SignalQuery{Expr: "scalar(vector(3))"})
	if err != nil || len(res.Samples) != 1 || res.Samples[0].Value != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	if srv.reqs[0].URL.Path != "/prom/api/v1/query" {
		t.Errorf("path = %s", srv.reqs[0].URL.Path)
	}
	if srv.reqs[0].URL.Query().Has("time") {
		t.Error("no time parameter when At is zero")
	}
}

func TestPrometheusBadResponses(t *testing.T) {
	cases := map[string]string{
		"not json":               `<html>`,
		"error status":           `{"status":"error","errorType":"bad_data","error":"parse error: SECRET-EXPR"}`,
		"error status with data": `{"status":"error","errorType":"timeout","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"1"]}]}}`,
		"matrix":                 `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
		"string":                 `{"status":"success","data":{"resultType":"string","result":[1,"x"]}}`,
		"bad vector body":        `{"status":"success","data":{"resultType":"vector","result":{"x":1}}}`,
	}
	for name, body := range cases {
		srv := newProm(t, 200, body)
		_, err := NewPrometheusSource(PrometheusConfig{URL: srv.URL}, srv.opts()...).Query(stdctx.Background(), SignalQuery{Expr: "up"})
		if !errors.Is(err, ErrBadResponse) {
			t.Errorf("%s: want ErrBadResponse, got %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), "SECRET-EXPR") {
			t.Errorf("%s: server error text leaked: %v", name, err)
		}
	}
}

func TestPrometheusHTTPErrorsDoNotLeakQueryOrToken(t *testing.T) {
	srv := newProm(t, 400, `{"status":"error","error":"bad query SECRET-EXPR"}`)
	p := NewPrometheusSource(PrometheusConfig{URL: srv.URL, BearerToken: "SECRET-TOKEN"}, srv.opts()...)
	_, err := p.Query(stdctx.Background(), SignalQuery{Expr: `up{secret="SECRET-LABEL"}`})
	if err == nil {
		t.Fatal("want an error")
	}
	for _, bad := range []string{"SECRET-EXPR", "SECRET-TOKEN", "SECRET-LABEL"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error leaks %q: %v", bad, err)
		}
	}
	if srv.count() != 1 {
		t.Errorf("a 400 must not be retried, got %d requests", srv.count())
	}
}

func TestPrometheusRetriesServerErrors(t *testing.T) {
	srv := newProm(t, 503, "")
	_, err := NewPrometheusSource(PrometheusConfig{URL: srv.URL}, srv.opts()...).Query(stdctx.Background(), SignalQuery{Expr: "up"})
	if err == nil || srv.count() != 3 {
		t.Errorf("want an error after 3 attempts, got err=%v attempts=%d", err, srv.count())
	}
}

func TestPrometheusInputLimits(t *testing.T) {
	srv := newProm(t, 200, vec)
	p := NewPrometheusSource(PrometheusConfig{URL: srv.URL}, srv.opts()...)
	for name, q := range map[string]string{"empty": "  ", "too long": strings.Repeat("a", prometheusMaxExpr+1)} {
		if _, err := p.Query(stdctx.Background(), SignalQuery{Expr: q}); err == nil {
			t.Errorf("%s query must be refused", name)
		}
	}
	if srv.count() != 0 {
		t.Error("refused queries must not reach the server")
	}
	if _, err := NewPrometheusSource(PrometheusConfig{URL: "::bad"}).Query(stdctx.Background(), SignalQuery{Expr: "up"}); err == nil {
		t.Error("a bad URL must be refused")
	}
}

func TestPrometheusSampleCapAndBodyCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"status":"success","data":{"resultType":"vector","result":[`)
	n := prometheusMaxSamples + 5
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"metric":{},"value":[1,"1"]}`)
	}
	b.WriteString(`]}}`)
	srv := newProm(t, 200, b.String())
	res, err := NewPrometheusSource(PrometheusConfig{URL: srv.URL}, srv.opts()...).Query(stdctx.Background(), SignalQuery{Expr: "up"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Samples) != prometheusMaxSamples || res.Dropped != 5 {
		t.Errorf("samples=%d dropped=%d", len(res.Samples), res.Dropped)
	}

	huge := newProm(t, 200, strings.Repeat("x", prometheusMaxBody+10))
	_, err = NewPrometheusSource(PrometheusConfig{URL: huge.URL}, huge.opts()...).Query(stdctx.Background(), SignalQuery{Expr: "up"})
	if !errors.Is(err, export.ErrResponseTooLarge) {
		t.Errorf("want ErrResponseTooLarge, got %v", err)
	}
}

func TestPrometheusAppliesTheNetworkPolicy(t *testing.T) {
	srv := newProm(t, 200, vec)
	strict := NewPrometheusSource(PrometheusConfig{URL: srv.URL}) // default policy: loopback refused
	if _, err := strict.Query(stdctx.Background(), SignalQuery{Expr: "up"}); !errors.Is(err, export.ErrDestinationRejected) {
		t.Errorf("want ErrDestinationRejected, got %v", err)
	}
	meta := NewPrometheusSource(PrometheusConfig{URL: "http://169.254.169.254"},
		export.WithNetworkPolicy(export.NetworkPolicy{AllowPrivateNetworks: true, AllowInsecureHTTP: true}))
	if _, err := meta.Query(stdctx.Background(), SignalQuery{Expr: "up"}); !errors.Is(err, export.ErrDestinationRejected) {
		t.Errorf("metadata address must be refused: %v", err)
	}
	if srv.count() != 0 {
		t.Error("server must not be contacted")
	}
}
