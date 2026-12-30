package client

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

// The validation rules below are the ones of api/openapi/titanops-v1.yaml. Operations()
// exposes them so the conformance test can compare them with the spec, and the query
// builders apply them, so a value that the spec forbids is never sent.

var (
	// ActionIDRe is the ActionId pattern of the spec.
	ActionIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	// ModuleIDRe is the ModuleId pattern of the spec.
	ModuleIDRe = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

	cursorRe  = regexp.MustCompile(`^[\x21-\x7e]{1,512}$`)
	outcomeRe = regexp.MustCompile(`^[a-z_]{1,32}$`)
)

// Param describes one query parameter.
type Param struct {
	Name     string
	Type     string // "integer", "string" or "array" (of strings)
	Format   string // "date-time" for a time
	Min, Max int    // integer range
	MaxLen   int    // string length in characters
	Enum     []string
	Pattern  *regexp.Regexp // string, or each item of an array
	MaxItems int
}

// PathParam describes one path parameter.
type PathParam struct {
	Name    string
	Pattern *regexp.Regexp
}

// Operation is one operation of the client: a read-only GET of the /v1 API.
type Operation struct {
	ID         string // operationId in the spec
	Path       string // path template in the spec
	GoMethod   string // name of the Client method
	PathParams []PathParam
	Params     []Param
}

// Method is the HTTP method of every operation. The client has no other.
const Method = "GET"

var (
	pPageSize = Param{Name: "page_size", Type: "integer", Min: 1, Max: 200}
	pCursor   = Param{Name: "cursor", Type: "string", MaxLen: 512, Pattern: cursorRe}
	pTimeSort = Param{Name: "sort", Type: "string", Enum: []string{"time", "-time"}}
	pTimeAft  = Param{Name: "time_after", Type: "string", Format: "date-time"}

	pIncSort = Param{Name: "sort", Type: "string", Enum: []string{"detected_at", "-detected_at", "confidence", "-confidence"}}
	pDetAft  = Param{Name: "detected_after", Type: "string", Format: "date-time"}
	pIncMod  = Param{Name: "module", Type: "array", Pattern: ModuleIDRe, MaxItems: 10}
	pMinConf = Param{Name: "min_confidence", Type: "integer", Min: 0, Max: 100}

	pActMod   = Param{Name: "module", Type: "array", Pattern: ModuleIDRe, MaxItems: 10}
	pOutcome  = Param{Name: "outcome", Type: "array", Pattern: outcomeRe, MaxItems: 10}
	pAuditMod = Param{Name: "module", Type: "string", Pattern: ModuleIDRe}
	pActType  = Param{Name: "action_type", Type: "string", MaxLen: 64}
)

// Operations lists every operation the client can call.
func Operations() []Operation {
	return []Operation{
		{ID: "getInfo", Path: "/v1/info", GoMethod: "GetInfo"},
		{ID: "listModuleHealth", Path: "/v1/modules/health", GoMethod: "ListModuleHealth"},
		{ID: "listIncidents", Path: "/v1/incidents", GoMethod: "ListIncidents",
			Params: []Param{pPageSize, pCursor, pIncSort, pDetAft, pIncMod, pMinConf}},
		{ID: "listActions", Path: "/v1/actions", GoMethod: "ListActions",
			Params: []Param{pPageSize, pCursor, pTimeSort, pTimeAft, pActMod, pOutcome}},
		{ID: "getActionExplanation", Path: "/v1/actions/{action_id}/explanation", GoMethod: "GetActionExplanation",
			PathParams: []PathParam{{Name: "action_id", Pattern: ActionIDRe}}},
		{ID: "listAuditEntries", Path: "/v1/audit-entries", GoMethod: "ListAuditEntries",
			Params: []Param{pPageSize, pCursor, pTimeSort, pTimeAft, pAuditMod, pActType}},
		{ID: "getOllinAI", Path: "/v1/integrations/ollinai", GoMethod: "GetOllinAI"},
	}
}

// checkInt validates a single value of the parameter.
func (p Param) checkInt(n int) error {
	if n < p.Min || n > p.Max {
		return invalidArg("%s must be from %d to %d", p.Name, p.Min, p.Max)
	}
	return nil
}

func (p Param) checkString(s string) error {
	if s == "" {
		return invalidArg("%s must not be empty", p.Name)
	}
	if p.MaxLen > 0 && utf8.RuneCountInString(s) > p.MaxLen {
		return invalidArg("%s is longer than %d characters", p.Name, p.MaxLen)
	}
	if !utf8.ValidString(s) {
		return invalidArg("%s is not valid UTF-8", p.Name)
	}
	if len(p.Enum) > 0 {
		for _, e := range p.Enum {
			if s == e {
				return nil
			}
		}
		return invalidArg("%s must be one of %v", p.Name, p.Enum)
	}
	if p.Pattern != nil && !p.Pattern.MatchString(s) {
		return invalidArg("%s has an invalid form", p.Name)
	}
	if p.Format == "date-time" {
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return invalidArg("%s must be an RFC 3339 time", p.Name)
		}
	}
	if p.Name == "action_type" {
		for _, r := range s {
			if r < 0x20 || r == 0x7f {
				return invalidArg("%s has a control character", p.Name)
			}
		}
	}
	return nil
}

func (p Param) checkList(vs []string) error {
	if len(vs) > p.MaxItems {
		return invalidArg("%s has more than %d values", p.Name, p.MaxItems)
	}
	for _, v := range vs {
		if v == "" || (p.Pattern != nil && !p.Pattern.MatchString(v)) {
			return invalidArg("%s has an invalid value", p.Name)
		}
	}
	return nil
}

// query accumulates validated query parameters.
type query struct {
	v   url.Values
	err error
}

func newQuery() *query { return &query{v: url.Values{}} }

func (q *query) int(p Param, n *int) {
	if n == nil || q.err != nil {
		return
	}
	if err := p.checkInt(*n); err != nil {
		q.err = err
		return
	}
	q.v.Set(p.Name, strconv.Itoa(*n))
}

func (q *query) str(p Param, s string) {
	if s == "" || q.err != nil {
		return
	}
	if err := p.checkString(s); err != nil {
		q.err = err
		return
	}
	q.v.Set(p.Name, s)
}

func (q *query) list(p Param, vs []string) {
	if len(vs) == 0 || q.err != nil {
		return
	}
	if err := p.checkList(vs); err != nil {
		q.err = err
		return
	}
	for _, v := range vs {
		q.v.Add(p.Name, v)
	}
}

// ValidateActionID checks an action id against the spec pattern. It also refuses "." and
// "..", which the pattern allows but which are path segments.
func ValidateActionID(id string) error {
	if !ActionIDRe.MatchString(id) {
		return invalidArg("action_id must match %s", ActionIDRe)
	}
	if id == "." || id == ".." {
		return invalidArg("action_id must not be a path segment")
	}
	return nil
}

// ValidateModuleID checks a module id against the spec pattern.
func ValidateModuleID(id string) error {
	if !ModuleIDRe.MatchString(id) {
		return invalidArg("module must match %s", ModuleIDRe)
	}
	return nil
}

// IncidentQuery holds the filters of ListIncidents. Zero values are not sent.
type IncidentQuery struct {
	PageSize      *int
	Cursor        string
	Sort          string
	DetectedAfter string
	Modules       []string
	MinConfidence *int
}

// values validates the query and builds the URL parameters. The client calls it before it sends anything.
// Validate reports why the query would be refused, before anything is sent.
func (q IncidentQuery) Validate() error { _, err := q.values(); return err }

func (q IncidentQuery) values() (url.Values, error) {
	b := newQuery()
	b.int(pPageSize, q.PageSize)
	b.str(pCursor, q.Cursor)
	b.str(pIncSort, q.Sort)
	b.str(pDetAft, q.DetectedAfter)
	b.list(pIncMod, q.Modules)
	b.int(pMinConf, q.MinConfidence)
	return b.v, b.err
}

// ActionQuery holds the filters of ListActions.
type ActionQuery struct {
	PageSize  *int
	Cursor    string
	Sort      string
	TimeAfter string
	Modules   []string
	Outcomes  []string
}

// Validate reports why the query would be refused, before anything is sent.
func (q ActionQuery) Validate() error { _, err := q.values(); return err }

func (q ActionQuery) values() (url.Values, error) {
	b := newQuery()
	b.int(pPageSize, q.PageSize)
	b.str(pCursor, q.Cursor)
	b.str(pTimeSort, q.Sort)
	b.str(pTimeAft, q.TimeAfter)
	b.list(pActMod, q.Modules)
	b.list(pOutcome, q.Outcomes)
	return b.v, b.err
}

// AuditQuery holds the filters of ListAuditEntries.
type AuditQuery struct {
	PageSize   *int
	Cursor     string
	Sort       string
	TimeAfter  string
	Module     string
	ActionType string
}

// Validate reports why the query would be refused, before anything is sent.
func (q AuditQuery) Validate() error { _, err := q.values(); return err }

func (q AuditQuery) values() (url.Values, error) {
	b := newQuery()
	b.int(pPageSize, q.PageSize)
	b.str(pCursor, q.Cursor)
	b.str(pTimeSort, q.Sort)
	b.str(pTimeAft, q.TimeAfter)
	b.str(pAuditMod, q.Module)
	b.str(pActType, q.ActionType)
	return b.v, b.err
}

// String is for diagnostics in tests.
func (p Param) String() string { return fmt.Sprintf("%s(%s)", p.Name, p.Type) }
