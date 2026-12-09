package gateway

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Environment variables read by TLSConfigFromEnv.
const (
	EnvTLSCertFile = "TITANOPS_GATEWAY_TLS_CERT_FILE"
	EnvTLSKeyFile  = "TITANOPS_GATEWAY_TLS_KEY_FILE"
	// EnvTLSMinVersion is "1.2" (default) or "1.3".
	EnvTLSMinVersion = "TITANOPS_GATEWAY_TLS_MIN_VERSION"
	// EnvTLSClientCAFile enables mTLS: clients must present a certificate signed by this CA bundle.
	EnvTLSClientCAFile = "TITANOPS_GATEWAY_TLS_CLIENT_CA_FILE"
	// EnvBehindTLSProxy set to "true" states that TLS ends at a proxy in front of the
	// gateway, which silences the plain HTTP warning.
	EnvBehindTLSProxy = "TITANOPS_GATEWAY_BEHIND_TLS_PROXY"
)

// TLSConfigFromEnv returns a TLS config when a certificate and key are configured, or
// nil (serve plain HTTP) when neither is. Setting only one of them is an error.
// The certificate is read once at start; restart the gateway to rotate it.
func TLSConfigFromEnv(getenv func(string) string, readFile func(string) ([]byte, error)) (*tls.Config, error) {
	certFile, keyFile := getenv(EnvTLSCertFile), getenv(EnvTLSKeyFile)
	if certFile == "" && keyFile == "" {
		if getenv(EnvTLSClientCAFile) != "" {
			return nil, fmt.Errorf("%s requires %s and %s", EnvTLSClientCAFile, EnvTLSCertFile, EnvTLSKeyFile)
		}
		return nil, nil
	}
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("set both %s and %s, or neither", EnvTLSCertFile, EnvTLSKeyFile)
	}
	certPEM, err := readFile(certFile)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", EnvTLSCertFile, err)
	}
	keyPEM, err := readFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", EnvTLSKeyFile, err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("loading TLS key pair: %w", err)
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	switch v := strings.TrimSpace(getenv(EnvTLSMinVersion)); v {
	case "", "1.2":
	case "1.3":
		cfg.MinVersion = tls.VersionTLS13
	default:
		return nil, fmt.Errorf("%s must be 1.2 or 1.3, got %q", EnvTLSMinVersion, v)
	}
	if caFile := getenv(EnvTLSClientCAFile); caFile != "" {
		caPEM, err := readFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", EnvTLSClientCAFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, errors.New(EnvTLSClientCAFile + " contains no valid PEM certificate")
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return cfg, nil
}

// OSTLSConfigFromEnv is TLSConfigFromEnv using the real environment and file system.
func OSTLSConfigFromEnv() (*tls.Config, error) { return TLSConfigFromEnv(os.Getenv, os.ReadFile) }

// PlainHTTPWarning returns a warning to log when the gateway serves plain HTTP on an
// address that is not loopback, or "" when no warning applies.
func PlainHTTPWarning(addr string, tlsEnabled bool, getenv func(string) string) string {
	if tlsEnabled || strings.EqualFold(strings.TrimSpace(getenv(EnvBehindTLSProxy)), "true") {
		return ""
	}
	if AllowDisabledFor(addr) == nil {
		return ""
	}
	return fmt.Sprintf("gateway serves plain HTTP on %q: bearer tokens travel unencrypted. Terminate TLS in front of it (ingress or service mesh) and set %s=true, or set %s and %s",
		addr, EnvBehindTLSProxy, EnvTLSCertFile, EnvTLSKeyFile)
}
