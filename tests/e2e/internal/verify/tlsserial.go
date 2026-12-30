package verify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// serverCert makes a TLS handshake and returns the leaf certificate that the core presented.
// It sends no client certificate. A TLS 1.3 client finishes its side of the handshake before
// the server judges the client certificate, so the certificate is captured in
// VerifyConnection, after the server certificate was verified against the CA.
func serverCert(ctx context.Context, cf *connFlags) (*x509.Certificate, error) {
	cfg, err := cf.serverTLS()
	if err != nil {
		return nil, err
	}
	var leaf *x509.Certificate
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) > 0 {
			leaf = cs.PeerCertificates[0]
		}
		return nil
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: cfg}
	conn, err := d.DialContext(ctx, "tcp", cf.addr)
	if conn != nil {
		conn.Close()
	}
	if leaf == nil {
		if err == nil {
			err = errors.New("the core presented no certificate")
		}
		return nil, err
	}
	return leaf, nil
}

// normalizeSerial makes serials from different tools comparable: lower case hex without
// colons or leading zeros.
func normalizeSerial(s string) string {
	s = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if t := strings.TrimLeft(s, "0"); t != "" {
		return t
	}
	return s
}

// tlsSerialCmd prints the serial of the core's server certificate. With --wait-change-from
// it waits until a different serial is presented (certificate rotation).
func tlsSerialCmd(ctx context.Context, fs *flag.FlagSet, args []string, _ io.Writer) (string, string, error) {
	scenario := scenarioFlag(fs)
	var cf connFlags
	cf.register(fs)
	from := fs.String("wait-change-from", "", "serial to move away from, as printed by an earlier run")
	timeout := fs.Duration("timeout", 120*time.Second, "total time to wait")
	interval := fs.Duration("interval", 2*time.Second, "time between handshakes")
	if err := parse(fs, args); err != nil {
		return "", "", err
	}
	name := *scenario
	if cf.addr == "" || cf.serverName == "" || cf.ca == "" {
		return name, "", usagef("--addr, --server-name and --ca are required")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	prev := normalizeSerial(*from)
	last := "no handshake yet"
	for {
		leaf, err := serverCert(ctx, &cf)
		if err != nil {
			last = "handshake failed: " + err.Error()
		} else {
			serial := fmt.Sprintf("%x", leaf.SerialNumber)
			detail := fmt.Sprintf("serial=%s not_after=%s", serial, leaf.NotAfter.UTC().Format(time.RFC3339))
			switch {
			case prev == "":
				return name, detail, nil
			case normalizeSerial(serial) != prev:
				return name, detail + " previous=" + prev, nil
			}
			last = "the serial is still " + prev
		}
		if prev == "" {
			return name, "", failf("%s", last)
		}
		if !sleep(ctx, *interval) {
			return name, "", failf("the serial did not change within %s (%s)", *timeout, last)
		}
	}
}
