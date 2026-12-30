// Package config loads and validates the configuration of titanops-mcp. It fails closed:
// a missing or unsafe value is an error, never a default that widens access.
//
// There is no switch that turns TLS verification off. A private CA goes in
// TITANOPS_MCP_CA_FILE. A certificate issued for another name (a kubectl port-forward to
// localhost) is checked against TITANOPS_MCP_TLS_SERVER_NAME.
package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Environment variable names.
const (
	EnvBaseURL          = "TITANOPS_MCP_BASE_URL"
	EnvTokenFile        = "TITANOPS_MCP_TOKEN_FILE"
	EnvToken            = "TITANOPS_MCP_TOKEN"
	EnvCAFile           = "TITANOPS_MCP_CA_FILE"
	EnvTLSServerName    = "TITANOPS_MCP_TLS_SERVER_NAME"
	EnvTimeout          = "TITANOPS_MCP_TIMEOUT"
	EnvMaxResponseBytes = "TITANOPS_MCP_MAX_RESPONSE_BYTES"
	EnvMaxPages         = "TITANOPS_MCP_MAX_PAGES"
	EnvMaxRetries       = "TITANOPS_MCP_MAX_RETRIES"
	EnvCallTimeout      = "TITANOPS_MCP_CALL_TIMEOUT"
)

// Defaults and bounds.
const (
	DefaultTimeout          = 10 * time.Second
	MaxTimeout              = 60 * time.Second
	DefaultMaxResponseBytes = 1 << 20
	MaxMaxResponseBytes     = 8 << 20
	DefaultMaxPages         = 1
	MaxMaxPages             = 5
	DefaultMaxRetries       = 1
	MaxMaxRetries           = 3
	DefaultCallTimeout      = 30 * time.Second
	MaxCallTimeout          = 5 * time.Minute

	MinTokenLen = 16
	MaxTokenLen = 512

	// maxFileBytes bounds the token file and the CA bundle that are read.
	maxFileBytes = 1 << 20
)

// Config is the validated configuration.
type Config struct {
	BaseURL          *url.URL
	Token            Secret
	CAFile           string
	TLSServerName    string
	Timeout          time.Duration
	MaxResponseBytes int64
	MaxPages         int
	MaxRetries       int
	// CallTimeout bounds one whole tool call: all pages, retries and waits together.
	CallTimeout time.Duration
}

// Load reads and validates the configuration. getenv is os.Getenv in production.
// The errors name the variable and the rule. They never contain the token.
func Load(getenv func(string) string) (Config, error) {
	var c Config

	base, err := parseBaseURL(getenv(EnvBaseURL))
	if err != nil {
		return Config{}, err
	}
	c.BaseURL = base

	tok, err := loadToken(getenv(EnvTokenFile), getenv(EnvToken))
	if err != nil {
		return Config{}, err
	}
	c.Token = NewSecret(tok)

	c.CAFile = strings.TrimSpace(getenv(EnvCAFile))
	c.TLSServerName = strings.TrimSpace(getenv(EnvTLSServerName))
	if base.Scheme != "https" && (c.CAFile != "" || c.TLSServerName != "") {
		return Config{}, fmt.Errorf("%s and %s apply only to an https base URL", EnvCAFile, EnvTLSServerName)
	}
	if c.TLSServerName != "" {
		if err := validateServerName(c.TLSServerName); err != nil {
			return Config{}, err
		}
	}

	if c.Timeout, err = parseDuration(EnvTimeout, getenv(EnvTimeout), DefaultTimeout, MaxTimeout); err != nil {
		return Config{}, err
	}
	n, err := parseInt(EnvMaxResponseBytes, getenv(EnvMaxResponseBytes), DefaultMaxResponseBytes, 1024, MaxMaxResponseBytes)
	if err != nil {
		return Config{}, err
	}
	c.MaxResponseBytes = int64(n)
	if c.MaxPages, err = parseInt(EnvMaxPages, getenv(EnvMaxPages), DefaultMaxPages, 1, MaxMaxPages); err != nil {
		return Config{}, err
	}
	if c.MaxRetries, err = parseInt(EnvMaxRetries, getenv(EnvMaxRetries), DefaultMaxRetries, 0, MaxMaxRetries); err != nil {
		return Config{}, err
	}
	if c.CallTimeout, err = parseDuration(EnvCallTimeout, getenv(EnvCallTimeout), DefaultCallTimeout, MaxCallTimeout); err != nil {
		return Config{}, err
	}
	return c, nil
}

// parseBaseURL accepts https, or http only for a loopback host.
func parseBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%s is required", EnvBaseURL)
	}
	if strings.ContainsAny(raw, "?#") {
		return nil, fmt.Errorf("%s must not have a query or a fragment", EnvBaseURL)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid URL", EnvBaseURL)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%s must not contain credentials", EnvBaseURL)
	}
	if u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, fmt.Errorf("%s must be a plain scheme://host[:port] URL", EnvBaseURL)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("%s must not have a path", EnvBaseURL)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%s has no host", EnvBaseURL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(host) {
			return nil, fmt.Errorf("%s uses http for a host that is not a loopback address: use https", EnvBaseURL)
		}
	default:
		return nil, fmt.Errorf("%s must use https (http only for a loopback host)", EnvBaseURL)
	}
	u.Path = ""
	return u, nil
}

// isLoopbackHost reports whether host is localhost or a loopback IP (127.0.0.0/8, ::1).
func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateServerName(n string) error {
	if len(n) > 253 || strings.ContainsAny(n, " /:@?#\\") {
		return fmt.Errorf("%s is not a host name", EnvTLSServerName)
	}
	return nil
}

// loadToken reads the token from the file (preferred) or from the environment.
func loadToken(file, env string) (string, error) {
	file = strings.TrimSpace(file)
	switch {
	case file != "" && env != "":
		return "", fmt.Errorf("set only one of %s and %s", EnvTokenFile, EnvToken)
	case file != "":
		b, err := readSecretFile(file)
		if err != nil {
			return "", err
		}
		return validateToken(string(b), EnvTokenFile)
	case env != "":
		return validateToken(env, EnvToken)
	}
	return "", fmt.Errorf("a token is required: set %s (preferred) or %s", EnvTokenFile, EnvToken)
}

// readSecretFile reads a token file. On unix a regular file must not be readable by group
// or others, so a shared token file is refused instead of used.
func readSecretFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot open the file", EnvTokenFile)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: cannot stat the file", EnvTokenFile)
	}
	if st.Mode().IsRegular() && runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s: the file is readable by group or others (mode %04o): chmod 0600 or 0400", EnvTokenFile, st.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxTokenLen+1024))
	if err != nil {
		return nil, fmt.Errorf("%s: cannot read the file", EnvTokenFile)
	}
	return b, nil
}

// validateToken trims surrounding whitespace and checks the rest: 16 to 512 characters of
// visible ASCII, which is what a bearer token (RFC 6750 token68) is.
func validateToken(raw, source string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", fmt.Errorf("%s: the token is empty", source)
	}
	if len(t) < MinTokenLen || len(t) > MaxTokenLen {
		return "", fmt.Errorf("%s: the token must be %d to %d characters", source, MinTokenLen, MaxTokenLen)
	}
	for i := 0; i < len(t); i++ {
		if t[i] < 0x21 || t[i] > 0x7e {
			return "", fmt.Errorf("%s: the token has a whitespace, control or non-ASCII character", source)
		}
	}
	return t, nil
}

func parseDuration(name, raw string, def, max time.Duration) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 || d > max {
		return 0, fmt.Errorf("%s must be a duration above 0 and at most %s", name, max)
	}
	return d, nil
}

func parseInt(name, raw string, def, min, max int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	return n, nil
}

// TLSConfig returns the client TLS settings: TLS 1.2 or later (1.3 is negotiated when the
// server offers it), system roots plus the optional CA file, and the optional name to
// verify the certificate against. Verification is always on.
func (c Config) TLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.TLSServerName}
	if c.CAFile == "" {
		return cfg, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	f, err := os.Open(c.CAFile)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot open the file", EnvCAFile)
	}
	defer func() { _ = f.Close() }()
	pem, err := io.ReadAll(io.LimitReader(f, maxFileBytes))
	if err != nil {
		return nil, fmt.Errorf("%s: cannot read the file", EnvCAFile)
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New(EnvCAFile + ": the file has no PEM certificate")
	}
	cfg.RootCAs = pool
	return cfg, nil
}

// summary is the printable form of a Config. It never includes the token.
func (c Config) summary() string {
	base := ""
	if c.BaseURL != nil {
		base = c.BaseURL.String()
	}
	return fmt.Sprintf("Config{BaseURL:%s Token:%s CAFile:%q TLSServerName:%q Timeout:%s MaxResponseBytes:%d MaxPages:%d MaxRetries:%d CallTimeout:%s}",
		base, redacted, c.CAFile, c.TLSServerName, c.Timeout, c.MaxResponseBytes, c.MaxPages, c.MaxRetries, c.CallTimeout)
}

// String implements fmt.Stringer.
func (c Config) String() string { return c.summary() }

// GoString implements fmt.GoStringer.
func (c Config) GoString() string { return c.summary() }

// Format implements fmt.Formatter for every verb.
func (c Config) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(c.summary())) }

// LogValue implements slog.LogValuer.
func (c Config) LogValue() slog.Value {
	base := ""
	if c.BaseURL != nil {
		base = c.BaseURL.String()
	}
	return slog.GroupValue(
		slog.String("base_url", base),
		slog.String("token", redacted),
		slog.Duration("timeout", c.Timeout),
		slog.Int64("max_response_bytes", c.MaxResponseBytes),
		slog.Int("max_pages", c.MaxPages),
		slog.Int("max_retries", c.MaxRetries),
		slog.Duration("call_timeout", c.CallTimeout),
	)
}
