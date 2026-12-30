package config

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// canary returns a random token for one test. Nothing in the repository holds a token.
func canary(t *testing.T) string {
	t.Helper()
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "canary-" + hex.EncodeToString(b)
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func writeFile(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFailClosed(t *testing.T) {
	tok := canary(t)
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"missing base url", map[string]string{EnvToken: tok}, EnvBaseURL},
		{"http remote host", map[string]string{EnvBaseURL: "http://gateway.example.com", EnvToken: tok}, "not a loopback"},
		{"http remote ip", map[string]string{EnvBaseURL: "http://10.0.0.5:8080", EnvToken: tok}, "not a loopback"},
		{"http lookalike localhost", map[string]string{EnvBaseURL: "http://localhost.evil.example", EnvToken: tok}, "not a loopback"},
		{"scheme missing", map[string]string{EnvBaseURL: "gateway.example.com:8443", EnvToken: tok}, EnvBaseURL},
		{"scheme ftp", map[string]string{EnvBaseURL: "ftp://127.0.0.1", EnvToken: tok}, "https"},
		{"userinfo", map[string]string{EnvBaseURL: "https://user:pw@gateway.example.com", EnvToken: tok}, "credentials"},
		{"userinfo user only", map[string]string{EnvBaseURL: "https://user@gateway.example.com", EnvToken: tok}, "credentials"},
		{"query", map[string]string{EnvBaseURL: "https://gateway.example.com?a=b", EnvToken: tok}, "query"},
		{"empty query marker", map[string]string{EnvBaseURL: "https://gateway.example.com?", EnvToken: tok}, "query"},
		{"fragment", map[string]string{EnvBaseURL: "https://gateway.example.com#x", EnvToken: tok}, "fragment"},
		{"path", map[string]string{EnvBaseURL: "https://gateway.example.com/prefix", EnvToken: tok}, "path"},
		{"no host", map[string]string{EnvBaseURL: "https://", EnvToken: tok}, "no host"},
		{"no token", map[string]string{EnvBaseURL: "https://gw.example.com"}, "token is required"},
		{"empty token", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: "   "}, "empty"},
		{"short token", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: "abc"}, "16 to 512"},
		{"long token", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: strings.Repeat("a", 513)}, "16 to 512"},
		{"token with newline inside", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok + "\n" + tok}, "whitespace"},
		{"token with space inside", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok + " x" + tok}, "whitespace"},
		{"token with control char", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok + "\x00" + tok}, "control"},
		{"token non ascii", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok + "é" + tok}, "non-ASCII"},
		{"both token sources", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTokenFile: "/x"}, "only one"},
		{"token file missing", map[string]string{EnvBaseURL: "https://gw.example.com", EnvTokenFile: "/nonexistent/tok"}, "cannot open"},
		{"timeout zero", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTimeout: "0s"}, EnvTimeout},
		{"timeout negative", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTimeout: "-1s"}, EnvTimeout},
		{"timeout too long", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTimeout: "61s"}, EnvTimeout},
		{"timeout garbage", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTimeout: "soon"}, EnvTimeout},
		{"max bytes too big", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxResponseBytes: "8388609"}, EnvMaxResponseBytes},
		{"max bytes too small", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxResponseBytes: "10"}, EnvMaxResponseBytes},
		{"max pages zero", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxPages: "0"}, EnvMaxPages},
		{"max pages six", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxPages: "6"}, EnvMaxPages},
		{"call timeout zero", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvCallTimeout: "0s"}, EnvCallTimeout},
		{"call timeout too long", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvCallTimeout: "301s"}, EnvCallTimeout},
		{"max retries four", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxRetries: "4"}, EnvMaxRetries},
		{"max retries negative", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvMaxRetries: "-1"}, EnvMaxRetries},
		{"ca file on http", map[string]string{EnvBaseURL: "http://127.0.0.1:1", EnvToken: tok, EnvCAFile: "/x"}, "https"},
		{"server name on http", map[string]string{EnvBaseURL: "http://127.0.0.1:1", EnvToken: tok, EnvTLSServerName: "x"}, "https"},
		{"bad server name", map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTLSServerName: "a/b"}, EnvTLSServerName},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(envOf(c.env))
			if err == nil {
				t.Fatalf("Load succeeded, want an error containing %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %q does not contain %q", err, c.want)
			}
			if strings.Contains(err.Error(), tok) {
				t.Fatalf("error contains the token: %q", err)
			}
		})
	}
}

func TestLoadAccepts(t *testing.T) {
	tok := canary(t)
	for _, base := range []string{
		"https://gateway.example.com",
		"https://gateway.example.com:8443/",
		"http://127.0.0.1:8080",
		"http://127.1.2.3:8080",
		"http://localhost:8080",
		"http://[::1]:8080",
	} {
		t.Run(base, func(t *testing.T) {
			c, err := Load(envOf(map[string]string{EnvBaseURL: base, EnvToken: " " + tok + "\n"}))
			if err != nil {
				t.Fatal(err)
			}
			if c.Token.Reveal() != tok {
				t.Fatal("token was not trimmed")
			}
			if c.Timeout != DefaultTimeout || c.MaxResponseBytes != DefaultMaxResponseBytes ||
				c.MaxPages != DefaultMaxPages || c.MaxRetries != DefaultMaxRetries || c.CallTimeout != DefaultCallTimeout {
				t.Fatalf("defaults wrong: %v", c)
			}
			if c.BaseURL.Path != "" {
				t.Fatalf("path %q", c.BaseURL.Path)
			}
		})
	}
}

func TestLoadLimits(t *testing.T) {
	tok := canary(t)
	c, err := Load(envOf(map[string]string{
		EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTimeout: "60s",
		EnvMaxResponseBytes: "8388608", EnvMaxPages: "5", EnvMaxRetries: "0", EnvCallTimeout: "5m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Timeout != 60*time.Second || c.MaxResponseBytes != 8<<20 || c.MaxPages != 5 || c.MaxRetries != 0 || c.CallTimeout != 5*time.Minute {
		t.Fatalf("limits: %v", c)
	}
}

func TestTokenFile(t *testing.T) {
	tok := canary(t)
	base := map[string]string{EnvBaseURL: "https://gw.example.com"}
	with := func(path string) map[string]string {
		m := map[string]string{EnvTokenFile: path}
		for k, v := range base {
			m[k] = v
		}
		return m
	}
	t.Run("private file with trailing newline", func(t *testing.T) {
		p := writeFile(t, "tok", tok+"\n", 0o600)
		c, err := Load(envOf(with(p)))
		if err != nil {
			t.Fatal(err)
		}
		if c.Token.Reveal() != tok {
			t.Fatal("token mismatch")
		}
	})
	t.Run("read only file", func(t *testing.T) {
		p := writeFile(t, "tok", tok, 0o400)
		if _, err := Load(envOf(with(p))); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("world readable is refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix permissions")
		}
		p := writeFile(t, "tok", tok, 0o644)
		_, err := Load(envOf(with(p)))
		if err == nil || !strings.Contains(err.Error(), "readable by group or others") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), tok) {
			t.Fatal("error has the token")
		}
	})
	t.Run("group readable is refused", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("unix permissions")
		}
		p := writeFile(t, "tok", tok, 0o640)
		if _, err := Load(envOf(with(p))); err == nil {
			t.Fatal("group readable token file accepted")
		}
	})
	t.Run("empty file", func(t *testing.T) {
		p := writeFile(t, "tok", "\n", 0o600)
		if _, err := Load(envOf(with(p))); err == nil {
			t.Fatal("empty token file accepted")
		}
	})
	t.Run("huge file", func(t *testing.T) {
		p := writeFile(t, "tok", strings.Repeat("a", 1<<16), 0o600)
		if _, err := Load(envOf(with(p))); err == nil {
			t.Fatal("huge token file accepted")
		}
	})
}

func TestRedaction(t *testing.T) {
	tok := canary(t)
	c, err := Load(envOf(map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok}))
	if err != nil {
		t.Fatal(err)
	}
	outs := map[string]string{}
	for _, v := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
		outs["Config "+v] = fmt.Sprintf(v, c)
		outs["*Config "+v] = fmt.Sprintf(v, &c)
		outs["Secret "+v] = fmt.Sprintf(v, c.Token)
		outs["Token field "+v] = fmt.Sprintf(v, struct{ T Secret }{c.Token})
		outs["slice "+v] = fmt.Sprintf(v, []Secret{c.Token})
		outs["map "+v] = fmt.Sprintf(v, map[string]Secret{"k": c.Token})
	}
	outs["Println"] = fmt.Sprintln(c, c.Token)

	var buf bytes.Buffer
	for _, h := range []slog.Handler{slog.NewTextHandler(&buf, nil), slog.NewJSONHandler(&buf, nil)} {
		l := slog.New(h)
		l.Info("cfg", "config", c)
		l.Info("tok", "token", c.Token)
		l.Info("cfgptr", slog.Any("config", &c))
		l.Info("group", slog.Group("g", slog.Any("c", c)))
	}
	outs["slog"] = buf.String()

	j, err := json.Marshal(map[string]any{"c": c, "t": c.Token})
	if err != nil {
		t.Fatal(err)
	}
	outs["json"] = string(j)

	for name, s := range outs {
		if strings.Contains(s, tok) {
			t.Errorf("%s contains the token: %q", name, s)
		}
	}
	if !strings.Contains(fmt.Sprint(c), "[redacted]") {
		t.Error("Config does not show the redaction marker")
	}
	if !c.Token.IsSet() || c.Token.Reveal() != tok {
		t.Error("Reveal must return the token")
	}
}

func TestTLSConfig(t *testing.T) {
	tok := canary(t)
	c, err := Load(envOf(map[string]string{EnvBaseURL: "https://gw.example.com", EnvToken: tok, EnvTLSServerName: "gateway.internal"}))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := c.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InsecureSkipVerify {
		t.Fatal("verification is off")
	}
	if cfg.MinVersion < 0x0303 {
		t.Fatalf("MinVersion %x", cfg.MinVersion)
	}
	if cfg.ServerName != "gateway.internal" {
		t.Fatalf("ServerName %q", cfg.ServerName)
	}

	bad := writeFile(t, "ca.pem", "not a pem", 0o600)
	c.CAFile = bad
	if _, err := c.TLSConfig(); err == nil {
		t.Fatal("garbage CA file accepted")
	}
	c.CAFile = "/nonexistent/ca.pem"
	if _, err := c.TLSConfig(); err == nil {
		t.Fatal("missing CA file accepted")
	}
}

// client.loopback has the same table (internal/client TestLoopbackTable). The two checks
// are separate on purpose, two layers, and the tables keep them from drifting.
func TestLoopbackTable(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true,
		"localhost.evil.example": false, "127.0.0.1.evil.example": false, "LOCALHOST": false, "localhost.": false,
		"10.0.0.5": false, "0.0.0.0": false, "::": false, "::ffff:10.0.0.1": false, "": false, "example.com": false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}
