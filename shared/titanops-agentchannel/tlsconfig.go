package agentchannel

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"
)

// TLSFiles are the files of the core's server identity and the CA bundle that client
// certificates must chain to. All three are required. cert-manager writes them into a
// Secret (tls.crt, tls.key, ca.crt), which the kubelet projects into the pod and updates when
// the Secret changes. The server re-reads them (see Config.ReloadInterval).
type TLSFiles struct {
	CertFile     string // PEM, the server certificate chain
	KeyFile      string // PEM, its private key
	ClientCAFile string // PEM, one or more CA certificates that sign agent certificates
}

func (f TLSFiles) validate() error {
	if f.CertFile == "" || f.KeyFile == "" || f.ClientCAFile == "" {
		return errors.New("tls: certificate, key and client CA files are all required (plain gRPC is not allowed)")
	}
	return nil
}

// buildTLSConfig is the one place that sets the TLS policy of the channel: TLS 1.3 or
// later, a client certificate required and verified against the CA bundle, and no session
// tickets. Tickets would let a client resume a session without presenting its certificate
// again after the CA bundle changed.
func buildTLSConfig(cert tls.Certificate, clientCAs *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		Certificates:           []tls.Certificate{cert},
		ClientAuth:             tls.RequireAndVerifyClientCert,
		ClientCAs:              clientCAs,
		NextProtos:             []string{"h2"},
		SessionTicketsDisabled: true,
	}
}

type tlsSnapshot struct {
	cfg      *tls.Config
	digest   [32]byte
	notAfter time.Time // of the server certificate
}

// tlsSource holds the current TLS configuration and swaps it when the files change.
type tlsSource struct {
	files TLSFiles
	cur   atomic.Pointer[tlsSnapshot]
}

func loadTLS(f TLSFiles) (*tlsSnapshot, error) {
	certPEM, err := os.ReadFile(f.CertFile)
	if err != nil {
		return nil, fmt.Errorf("tls: reading server certificate: %w", err)
	}
	keyPEM, err := os.ReadFile(f.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("tls: reading server key: %w", err)
	}
	caPEM, err := os.ReadFile(f.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("tls: reading client CA bundle: %w", err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, errors.New("tls: the server certificate and key are not a valid pair")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, errors.New("tls: the server certificate cannot be parsed")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("tls: the client CA bundle has no certificate")
	}
	h := sha256.New()
	for _, b := range [][]byte{certPEM, keyPEM, caPEM} {
		h.Write([]byte{0})
		h.Write(b)
	}
	var digest [32]byte
	copy(digest[:], h.Sum(nil))
	return &tlsSnapshot{cfg: buildTLSConfig(cert, pool), digest: digest, notAfter: leaf.NotAfter}, nil
}

func newTLSSource(f TLSFiles) (*tlsSource, error) {
	if err := f.validate(); err != nil {
		return nil, err
	}
	snap, err := loadTLS(f)
	if err != nil {
		return nil, err
	}
	s := &tlsSource{files: f}
	s.cur.Store(snap)
	return s, nil
}

// reload re-reads the files. It returns changed=true if a new configuration was installed. On
// an error the previous configuration stays in force.
func (s *tlsSource) reload() (changed bool, err error) {
	snap, err := loadTLS(s.files)
	if err != nil {
		return false, err
	}
	if snap.digest == s.cur.Load().digest {
		return false, nil
	}
	s.cur.Store(snap)
	return true, nil
}

// serverConfig is the config handed to gRPC. It carries the policy of the first snapshot and
// asks for the current one at every handshake.
func (s *tlsSource) serverConfig() *tls.Config {
	cfg := s.cur.Load().cfg.Clone()
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return s.cur.Load().cfg, nil
	}
	return cfg
}
