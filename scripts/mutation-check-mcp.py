#!/usr/bin/env python3
"""Mutation checks for the guards of titanops-mcp (cmd/titanops-mcp). Not run in CI (it takes minutes).

For each mutant it changes one guard in the source (some guards need several edits, because
a second layer backs them up), runs all tests of the module, and expects them to FAIL.
A mutant whose tests still pass SURVIVED: the guard has no test that needs it, or the mutant
is equivalent (the line is defense in depth behind another layer, and says so below).
The source files are restored after every mutant, also on Ctrl-C.

    GOTOOLCHAIN=go1.26.12 scripts/mutation-check-mcp.py            # all mutants
    scripts/mutation-check-mcp.py redirect-followed write-method   # by name

Style follows scripts/mutation-check-agentchannel.py.
"""
import subprocess, sys, os

root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
MOD = "cmd/titanops-mcp"
CL = f"{MOD}/internal/client"
CF = f"{MOD}/internal/config"
SZ = f"{MOD}/internal/sanitize"
SV = f"{MOD}/internal/server"

# name, [(file, old text, new text), ...], note
M = [
 ("redirect-followed", [(f"{CL}/client.go",
   "CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },",
   "CheckRedirect: nil,")], ""),
 ("loopback-only-http-config", [(f"{CF}/config.go", "if !isLoopbackHost(host) {", "if false {")], ""),
 ("loopback-only-http-client", [(f"{CL}/client.go", "if !loopback(o.BaseURL.Hostname()) {", "if false {")], ""),
 ("sanitizer-bidi-table-only", [(f"{SZ}/sanitize.go", "if unicode.Is(forbiddenTable, r) {", "if false {")],
  "equivalent by design: the Cf category and the IsGraphic check refuse the same runes (defense in depth)"),
 ("sanitizer-bidi-removed", [
   (f"{SZ}/sanitize.go", "if unicode.Is(forbiddenTable, r) {", "if false {"),
   (f"{SZ}/sanitize.go", "unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||", "unicode.IsControl(r) ||"),
   (f"{SZ}/sanitize.go", "return !unicode.IsGraphic(r)", "return false")], "all three layers off"),
 ("sanitizer-control-chars", [(f"{SZ}/sanitize.go", "unicode.IsControl(r) ||", "false ||")],
  "equivalent by design: IsGraphic refuses controls too"),
 ("sanitizer-truncation", [(f"{SZ}/sanitize.go", "if n+add > maxRunes {", "if false {")], ""),
 ("response-size-cap", [(f"{CL}/client.go", "if int64(len(body)) > c.maxBytes {", "if false {")], ""),
 ("retry-cap-raised", [(f"{CL}/client.go", "attempt >= c.maxRetries ||", "attempt >= c.maxRetries+5 ||")], ""),
 ("retry-without-retry-after", [(f"{CL}/client.go", "e.RetryAfter > 0 && e.RetryAfter <= MaxRetryAfter", "e.RetryAfter <= MaxRetryAfter")], ""),
 ("retry-after-bound", [(f"{CL}/client.go", "e.RetryAfter > 0 && e.RetryAfter <= MaxRetryAfter", "e.RetryAfter > 0")], ""),
 ("write-method-allowed", [(f"{CL}/params.go", 'const Method = "GET"', 'const Method = "POST"')], ""),
 ("config-token-redaction", [(f"{CF}/secret.go",
   "func (Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }",
   "func (s Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(s.v)) }")], ""),
 ("config-log-token", [(f"{CF}/config.go", 'slog.String("token", redacted),', 'slog.String("token", c.Token.Reveal()),')], ""),
 ("secret-log-value", [(f"{CF}/secret.go", "func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }",
   "func (s Secret) LogValue() slog.Value { return slog.StringValue(s.v) }")], ""),
 ("output-token-redaction", [(f"{SZ}/sanitize.go", "if strings.Contains(s, sec) {", "if false {")], "every redaction layer uses Redactor.Apply"),
 ("output-cap", [(f"{SV}/envelope.go", "if len(out) <= MaxOutputBytes {", "if true {")], ""),
 ("unknown-arguments-accepted", [(f"{SV}/server.go", "dec.DisallowUnknownFields()", "")], ""),
 ("gateway-text-in-errors", [(f"{SV}/envelope.go", "msg, ok := messages[kind]", "msg, ok := messages[kind]\n\tmsg += ae.Title")], ""),
 ("read-only-annotation", [(f"{SV}/server.go", "ReadOnlyHint:    true,", "ReadOnlyHint:    false,")], ""),
 ("page-size-bound", [(f"{CL}/params.go", 'Name: "page_size", Type: "integer", Min: 1, Max: 200}', 'Name: "page_size", Type: "integer", Min: 1, Max: 2000}')], ""),
 ("action-id-pattern", [(f"{CL}/params.go", "if id == \".\" || id == \"..\" {", "if false {")], ""),
 ("token-in-url", [(f"{CL}/client.go", 'req.Header.Set("Authorization", "Bearer "+c.token)',
   'req.Header.Set("Authorization", "Bearer "+c.token)\n\treq.URL.RawQuery += "&access_token=" + c.token')], ""),
 ("tls-min-version", [(f"{CF}/config.go", "MinVersion: tls.VersionTLS12", "MinVersion: tls.VersionTLS10")], ""),
 ("token-file-mode", [(f"{CF}/config.go", "st.Mode().Perm()&0o077 != 0", "false")], ""),
 ("sanitizer-variation-selectors", [(f"{SZ}/sanitize.go", "Lo: 0xFE00, Hi: 0xFE0F", "Lo: 0xFE00, Hi: 0xFE00")], "review v1 issue 1"),
 ("sanitizer-grapheme-joiner", [(f"{SZ}/sanitize.go", "Lo: 0x034F, Hi: 0x034F", "Lo: 0x0350, Hi: 0x0350")], "review v1 issue 1"),
 ("sanitizer-hangul-fillers", [(f"{SZ}/sanitize.go", "Lo: 0x115F, Hi: 0x1160", "Lo: 0x115F, Hi: 0x115F")], "review v1 issue 1"),
 ("untrusted-path-removed", [(f"{SV}/tools.go", '"data.items[].hash", metaCursorPath,', 'metaCursorPath,')], "review v1 issue 2 and 7"),
 ("untrusted-map-keys-unmarked", [(f"{SV}/tools.go", '"data.cluster", "data.components.~keys"}', '"data.cluster"}')], "review v1 issue 3"),
 ("cursor-shape-unchecked", [(f"{SV}/tools.go", "if !cursorRe.MatchString(c) {", "if false {")], "review v1 issue 4"),
 ("cursor-not-marked-untrusted", [(f"{SV}/tools.go", '"data.items[].detected_at", "data.items[].action_outcome", "data.items[].event_ids[]", metaCursorPath,',
   '"data.items[].detected_at", "data.items[].action_outcome", "data.items[].event_ids[]",')], "review v1 issue 4"),
 ("call-deadline-removed", [(f"{SV}/server.go", "ctx, cancel := context.WithTimeout(ctx, t.timeout)", "ctx, cancel := context.WithCancel(ctx)")], "review v1 issue 5"),
 ("alternatives-uncapped", [(f"{SV}/scrub.go", "n := min(len(in), MaxAlternatives)", "n := len(in)")], "review v1 issue 6"),
 ("alternatives-length-uncapped", [(f"{SV}/scrub.go", "s.r.Field(in[i], MaxAlternativeRunes)", "s.r.Field(in[i], sanitize.MaxNarrative)")], "review v1 issue 6"),
 ("proxy-from-environment", [(f"{MOD}/main.go", "tr.Proxy = nil", "_ = tr")], "review v1 issue 8"),
 ("loopback-table-config", [(f"{CF}/config.go", 'if host == "localhost" {', 'if host == "localhost" || host == "LOCALHOST" {')], "review v1 issue 9"),
 ("loopback-table-client", [(f"{CL}/client.go", 'if host == "localhost" {', 'if host == "localhost" || host == "LOCALHOST" {')], "review v1 issue 9"),
]

def run_tests():
    env = dict(os.environ)
    env.setdefault("GOTOOLCHAIN", "go1.26.12")
    p = subprocess.run(["go", "test", "-count=1", "-timeout", "120s", "./..."], cwd=os.path.join(root, MOD),
                       env=env, capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr

def main():
    only = set(sys.argv[1:])
    survived, killed, skipped = [], [], []
    for name, edits, note in M:
        if only and name not in only:
            continue
        originals = {}
        ok = True
        for f, old, _ in edits:
            src = originals.setdefault(f, open(os.path.join(root, f)).read())
            if src.count(old) != 1:
                print(f"SKIP     {name}: pattern found {src.count(old)} times in {f}")
                ok = False
        if not ok:
            skipped.append(name)
            continue
        try:
            texts = dict(originals)
            for f, old, new in edits:
                texts[f] = texts[f].replace(old, new)
            for f, t in texts.items():
                open(os.path.join(root, f), "w").write(t)
            rc, out = run_tests()
        finally:
            for f, t in originals.items():
                open(os.path.join(root, f), "w").write(t)
        if rc != 0:
            how = "build error" if "[build failed]" in out else "tests failed"
            print(f"KILLED   {name} ({how})")
            killed.append(name)
        else:
            print(f"SURVIVED {name}" + (f"  note: {note}" if note else ""))
            survived.append(name)
    print(f"\n{len(killed)} killed, {len(survived)} survived, {len(skipped)} skipped")
    sys.exit(1 if skipped else 0)

if __name__ == "__main__":
    main()
