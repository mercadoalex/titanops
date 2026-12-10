package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// pagedGateway returns a seeded gateway with enough rows for several pages, including
// rows that tie on the sort key.
func pagedGateway(t *testing.T) (*Gateway, *http.ServeMux) {
	t.Helper()
	gw, mux := seededGateway(t)
	ctx := context.Background()
	base := time.Date(2030, 1, 2, 5, 0, 0, 0, time.UTC)
	for i := 0; i < 7; i++ {
		gw.actions.Add(ctx, AutonomousAction{
			ID: fmt.Sprintf("tie-%d", i), Module: "tlapix", ActionType: "block_egress", Confidence: 0.5,
			Reasoning: ReasoningChain{Observation: "o", Analysis: "a", Action: "x"},
			Outcome:   "failed", Timestamp: base.Add(time.Duration(i/3) * time.Minute), // groups of three tie
		})
		gw.audit.RecordAction(ctx, AutonomousAction{
			ID: fmt.Sprintf("tie-%d", i), Module: "tlapix", ActionType: "block_egress", Confidence: 0.5,
			Reasoning: ReasoningChain{Observation: "o", Analysis: "a", Action: "x"},
			Outcome:   "failed", Timestamp: base.Add(time.Duration(i/3) * time.Minute),
		})
		in, extra := goldenIncident()
		in.ID = fmt.Sprintf("0190a1b2-c3d4-7e5f-8a6b-7c8d9e0f1a%02x", i)
		in.Time = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC).Add(time.Duration(i/3) * time.Second)
		in.Confidence = 50 + (i/2)*10
		if err := gw.correlations.AddIncident(ctx, in, extra); err != nil {
			t.Fatal(err)
		}
	}
	return gw, mux
}

func page(t *testing.T, mux http.Handler, target string) (ids []string, next string, rec *httptest.ResponseRecorder) {
	t.Helper()
	rec = send(mux, "GET", target, "viewer-vic", "", nil)
	if rec.Code != 200 {
		t.Fatalf("%s: %d %s", target, rec.Code, rec.Body.String())
	}
	var body struct {
		Items []struct {
			ID         string    `json:"id"`
			Time       time.Time `json:"time"`
			Module     string    `json:"module"`
			ActionType string    `json:"action_type"`
		} `json:"items"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, it := range body.Items {
		id := it.ID
		if id == "" { // audit entries have no id: time and position stand in
			id = it.Time.Format(time.RFC3339Nano) + "/" + it.Module + "/" + it.ActionType
		}
		ids = append(ids, id)
	}
	return ids, body.NextCursor, rec
}

// walk follows next_cursor until the last page and returns every item in order.
func walk(t *testing.T, mux http.Handler, route, query string, size int) []string {
	t.Helper()
	var all []string
	cursor := ""
	for n := 0; n < 100; n++ {
		target := fmt.Sprintf("%s?page_size=%d", route, size)
		if query != "" {
			target += "&" + query
		}
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		ids, next, _ := page(t, mux, target)
		if len(ids) > size {
			t.Fatalf("%s: page of %d items, page_size %d", target, len(ids), size)
		}
		all = append(all, ids...)
		if next == "" {
			return all
		}
		cursor = next
	}
	t.Fatal("pagination does not end")
	return nil
}

func TestPaginationWalkEqualsTheUnpagedListForEverySort(t *testing.T) {
	_, mux := pagedGateway(t)
	cases := []struct{ route, query string }{
		{"/v1/actions", ""}, {"/v1/actions", "sort=time"}, {"/v1/actions", "sort=-time&module=tlapix"},
		{"/v1/incidents", ""}, {"/v1/incidents", "sort=detected_at"},
		{"/v1/incidents", "sort=confidence"}, {"/v1/incidents", "sort=-confidence&min_confidence=60"},
		{"/v1/audit-entries", ""}, {"/v1/audit-entries", "sort=time"}, {"/v1/audit-entries", "module=tlapix&sort=time"},
	}
	for _, c := range cases {
		t.Run(c.route+"?"+c.query, func(t *testing.T) {
			target := c.route + "?page_size=200"
			if c.query != "" {
				target += "&" + c.query
			}
			want, next, _ := page(t, mux, target)
			if next != "" || len(want) < 2 {
				t.Fatalf("want a single page of at least 2 items, got %d next=%q", len(want), next)
			}
			for _, size := range []int{1, 2, 3, len(want) - 1, len(want)} {
				got := walk(t, mux, c.route, c.query, size)
				if strings.Join(got, "|") != strings.Join(want, "|") {
					t.Errorf("page_size %d:\n got %v\nwant %v", size, got, want)
				}
			}
		})
	}
}

func TestPaginationDefaultsAndLimits(t *testing.T) {
	_, mux := pagedGateway(t)
	ids, next, _ := page(t, mux, "/v1/actions")
	if len(ids) != 9 || next != "" {
		t.Errorf("default page: %d items next=%q", len(ids), next)
	}
	_, next, rec := page(t, mux, "/v1/actions?page_size=1")
	if next == "" || len(next) > maxCursorLen {
		t.Errorf("next_cursor %q", next)
	}
	if !strings.Contains(rec.Body.String(), `"next_cursor"`) {
		t.Error("no next_cursor on a first page")
	}
	for _, bad := range []string{"0", "-1", "201", "abc", "1.5", "", "99999999999999999999"} {
		rec := send(mux, "GET", "/v1/actions?page_size="+bad, "viewer-vic", "", nil)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), CodeValidationFailed) {
			t.Errorf("page_size=%q: %d %s", bad, rec.Code, rec.Body.String())
		}
	}
	for _, ok := range []string{"1", "50", "200"} {
		if rec := send(mux, "GET", "/v1/actions?page_size="+ok, "viewer-vic", "", nil); rec.Code != 200 {
			t.Errorf("page_size=%s: %d", ok, rec.Code)
		}
	}
	long := send(mux, "GET", "/v1/actions?cursor="+strings.Repeat("a", maxCursorLen+1), "viewer-vic", "", nil)
	if long.Code != 400 {
		t.Errorf("long cursor: %d", long.Code)
	}
}

func TestPaginationFailsClosedWithoutAKey(t *testing.T) {
	gw, _ := seededGateway(t)
	gw.cursors = nil
	mux := http.NewServeMux()
	gw.patterns = nil
	gw.RegisterRoutes(mux)
	for _, route := range []string{"/v1/actions", "/v1/incidents", "/v1/audit-entries"} {
		rec := send(mux, "GET", route, "viewer-vic", "", nil)
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), CodePaginationUnavailable) || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", route, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "items") {
			t.Errorf("%s served data without a key", route)
		}
	}
	// Routes that are not paginated keep serving.
	if rec := send(mux, "GET", "/v1/modules/health", "viewer-vic", "", nil); rec.Code != 200 {
		t.Errorf("health: %d", rec.Code)
	}
}

func TestCursorKeyFromEnv(t *testing.T) {
	get := func(v string) func(string) string {
		return func(k string) string {
			if k == EnvCursorKey {
				return v
			}
			return ""
		}
	}
	if cursorCodecFromEnv(get("")) != nil {
		t.Error("an unset key must give no codec")
	}
	if cursorCodecFromEnv(get(strings.Repeat("k", MinCursorKeyBytes-1))) != nil {
		t.Error("a short key must give no codec")
	}
	if cursorCodecFromEnv(get(strings.Repeat("k", MinCursorKeyBytes))) == nil {
		t.Error("a key of the minimum length must work")
	}
	gw := NewGateway()
	if gw.SetCursorKey([]byte("short")) || gw.CursorKeyConfigured() {
		t.Error("SetCursorKey accepted a short key")
	}
	t.Setenv(EnvCursorKey, strings.Repeat("z", 40))
	if !NewGateway().CursorKeyConfigured() {
		t.Error("NewGateway ignored the environment key")
	}
}

// firstCursor returns a valid cursor from page 1 of target.
func firstCursor(t *testing.T, mux http.Handler, target string) string {
	t.Helper()
	_, next, _ := page(t, mux, target)
	if next == "" {
		t.Fatalf("%s has no second page", target)
	}
	return next
}

func cursorStatus(mux http.Handler, target string) (int, string) {
	rec := send(mux, "GET", target, "viewer-vic", "", nil)
	return rec.Code, rec.Body.String()
}

// checkCursorGuards exercises every reason to refuse a cursor and the one reason to
// accept it. mk builds the cursor codec that the gateway under test uses, and other is a
// codec with a different key. It reports to r, so a test can run it against a gateway
// with a guard removed and expect errors.
func checkCursorGuards(r reporter, mux http.Handler, issue, issueOtherKey, issueExpired func(filter string, key int64, id string) string) {
	route := "/v1/actions"
	base := route + "?page_size=2&module=tlapix"
	fh := filterHash("listActions", mustQuery(base))
	good := issue(fh, time.Date(2030, 1, 2, 5, 0, 0, 0, time.UTC).UnixNano(), "tie-0")
	if code, body := cursorStatus(mux, base+"&cursor="+url.QueryEscape(good)); code != 200 {
		r.Errorf("a valid cursor was refused: %d %s", code, body)
	}
	want := func(name, target string) {
		if code, body := cursorStatus(mux, target); code != 400 || !strings.Contains(body, CodeInvalidCursor) {
			r.Errorf("%s: %d %s, want 400 invalid_cursor", name, code, body)
		}
	}
	// 1. Tampered payload with the original signature.
	body, sig, _ := strings.Cut(good, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(body)
	var p cursorPayload
	_ = json.Unmarshal(raw, &p)
	p.ID = "tie-6"
	forged, _ := json.Marshal(p)
	want("tampered payload", base+"&cursor="+url.QueryEscape(base64.RawURLEncoding.EncodeToString(forged)+"."+sig))
	// 2. Signature removed or garbage.
	want("no signature", base+"&cursor="+url.QueryEscape(body))
	want("garbage signature", base+"&cursor="+url.QueryEscape(body+".AAAA"))
	// 3. Signed with another key.
	want("wrong key", base+"&cursor="+url.QueryEscape(issueOtherKey(fh, p.Key, "tie-0")))
	// 4. Valid for other filters, another sort or another route.
	want("other filter", route+"?page_size=2&module=earthworm&cursor="+url.QueryEscape(good))
	want("extra filter", base+"&outcome=failed&cursor="+url.QueryEscape(good))
	want("other sort", base+"&sort=time&cursor="+url.QueryEscape(good))
	want("other route", "/v1/audit-entries?page_size=2&module=tlapix&cursor="+url.QueryEscape(good))
	// 5. Expired.
	want("expired", base+"&cursor="+url.QueryEscape(issueExpired(fh, p.Key, "tie-0")))
}

func mustQuery(target string) url.Values {
	u, _ := url.Parse(target)
	return u.Query()
}

func codecIssuer(c *cursorCodec) func(string, int64, string) string { return c.encode }

func guardCodecs() (good, otherKey, expired *cursorCodec) {
	good = newCursorCodec(testCursorKey)
	otherKey = newCursorCodec([]byte("ffffffffffffffffffffffffffffffff"))
	expired = newCursorCodec(testCursorKey)
	expired.now = func() time.Time { return time.Now().Add(-cursorLifetime - time.Hour) }
	return
}

func TestCursorGuards(t *testing.T) {
	gw, mux := pagedGateway(t)
	good, otherKey, expired := guardCodecs()
	_ = gw
	checkCursorGuards(t, mux, codecIssuer(good), codecIssuer(otherKey), codecIssuer(expired))
}

// A cursor at the edge of its lifetime works, and one second later it does not.
func TestCursorLifetimeIs24Hours(t *testing.T) {
	c := newCursorCodec(testCursorKey)
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	c.now = func() time.Time { return now }
	s := c.encode("f", 7, "id")
	now = now.Add(cursorLifetime)
	if _, _, err := c.decode(s, "f"); err != nil {
		t.Errorf("a cursor at 24h: %v", err)
	}
	now = now.Add(time.Second)
	if _, _, err := c.decode(s, "f"); err == nil {
		t.Error("a cursor past 24h was accepted")
	}
}

// The mutation checks remove one guard at a time and require the checks above to notice.
func TestMutation_SkippingTheCursorSignatureIsDetected(t *testing.T) {
	gw, mux := pagedGateway(t)
	gw.cursors.skipMAC = true
	good, otherKey, expired := guardCodecs()
	var c collector
	checkCursorGuards(&c, mux, codecIssuer(good), codecIssuer(otherKey), codecIssuer(expired))
	if len(c.msgs) == 0 {
		t.Fatal("skipping HMAC verification went unnoticed")
	}
	joined := strings.Join(c.msgs, "\n")
	for _, name := range []string{"tampered payload", "wrong key"} {
		if !strings.Contains(joined, name) {
			t.Errorf("mutation not reported for %q:\n%s", name, joined)
		}
	}
}

func TestMutation_SkippingTheFilterHashCheckIsDetected(t *testing.T) {
	gw, mux := pagedGateway(t)
	gw.cursors.skipFilter = true
	good, otherKey, expired := guardCodecs()
	var c collector
	checkCursorGuards(&c, mux, codecIssuer(good), codecIssuer(otherKey), codecIssuer(expired))
	joined := strings.Join(c.msgs, "\n")
	for _, name := range []string{"other filter", "extra filter", "other sort", "other route"} {
		if !strings.Contains(joined, name) {
			t.Errorf("mutation not reported for %q:\n%s", name, joined)
		}
	}
}

func TestMutation_SkippingTheExpiryCheckIsDetected(t *testing.T) {
	gw, mux := pagedGateway(t)
	gw.cursors.now = func() time.Time { return time.Unix(0, 0) } // the gateway believes it is 1970
	good, otherKey, expired := guardCodecs()
	var c collector
	checkCursorGuards(&c, mux, codecIssuer(good), codecIssuer(otherKey), codecIssuer(expired))
	// With the clock far back every cursor is "not yet expired": the expired case must fail.
	if !strings.Contains(strings.Join(c.msgs, "\n"), "expired") {
		t.Fatalf("a clock that never expires cursors went unnoticed: %v", c.msgs)
	}
}

func TestFilterHashIgnoresPagingAndRepeatOrder(t *testing.T) {
	a := filterHash("r", mustQuery("/x?module=a&module=b&sort=time&page_size=5&cursor=zz"))
	b := filterHash("r", mustQuery("/x?sort=time&module=b&module=a"))
	if a != b {
		t.Error("page_size, cursor and the order of repeated values must not change the hash")
	}
	for _, other := range []string{"/x?module=a&sort=time", "/x?module=a&module=b&sort=-time", "/x?module=a&module=b&sort=time&outcome=x"} {
		if filterHash("r", mustQuery(other)) == a {
			t.Errorf("%s collides", other)
		}
	}
	if filterHash("r2", mustQuery("/x?sort=time&module=a&module=b")) == a {
		t.Error("the route must change the hash")
	}
}

func TestCursorIsOpaqueAndDoesNotCarryFilterText(t *testing.T) {
	_, mux := pagedGateway(t)
	c := firstCursor(t, mux, "/v1/actions?page_size=1&module=tlapix")
	body, _, _ := strings.Cut(c, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(body)
	if strings.Contains(string(raw), "tlapix") {
		t.Errorf("the cursor payload holds the filter text: %s", raw)
	}
}

func TestV1GoldenPagination(t *testing.T) {
	gw, mux := seededGateway(t)
	gw.cursors.now = func() time.Time { return time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC) }
	p1 := send(mux, "GET", "/v1/actions?page_size=1", "viewer-vic", "", nil)
	golden(t, "actions-page1", normalizeProblem(p1))
	var body struct {
		NextCursor string `json:"next_cursor"`
	}
	_ = json.Unmarshal(p1.Body.Bytes(), &body)
	golden(t, "actions-page2", normalizeProblem(send(mux, "GET", "/v1/actions?page_size=1&cursor="+url.QueryEscape(body.NextCursor), "viewer-vic", "", nil)))
	golden(t, "problem-400-invalid-cursor", normalizeProblem(send(mux, "GET", "/v1/actions?cursor=abc", "viewer-vic", "", nil)))
	golden(t, "problem-400-page-size", normalizeProblem(send(mux, "GET", "/v1/actions?page_size=201", "viewer-vic", "", nil)))

	gw.cursors = nil
	mux2 := http.NewServeMux()
	gw.RegisterRoutes(mux2)
	golden(t, "problem-503-pagination", normalizeProblem(send(mux2, "GET", "/v1/actions", "viewer-vic", "", nil)))
}

var _ = events.NewUUIDv7
