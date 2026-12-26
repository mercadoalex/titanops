package agentchannel

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Identity errors. They carry a stable code and never the rejected value, because the value
// comes from a certificate the sender chose.
const (
	CodeNoCertificate = "no_certificate"
	CodeBadSAN        = "bad_san"        // not exactly one URI SAN, or other SAN types present
	CodeBadURI        = "bad_uri"        // not the strict spiffe form
	CodeTrustDomain   = "trust_domain"   // trust domain differs from the configured one
	CodeUnmapped      = "unmapped"       // namespace and service account are not in the mapping
	CodeCACertificate = "ca_certificate" // the leaf says it is a CA
)

// IdentityError is returned when a certificate does not give an acceptable identity.
type IdentityError struct{ Code string }

func (e *IdentityError) Error() string { return "agent identity rejected: " + e.Code }

func reject(code string) error { return &IdentityError{Code: code} }

// ServiceAccount names a Kubernetes ServiceAccount.
type ServiceAccount struct{ Namespace, Name string }

func (s ServiceAccount) String() string { return s.Namespace + "/" + s.Name }

// Principal is a parsed agent identity: the ServiceAccount the certificate names and the
// module the core maps it to.
type Principal struct {
	ServiceAccount ServiceAccount
	Module         string
}

// EventsIdentity is what ApplyIdentity needs. The instance stays empty: with one identity
// per module (ADR 0004) the channel cannot say which pod sent an event, so source.instance
// is cleared and a sender can never name another pod.
func (p Principal) EventsIdentity() events.Identity {
	return events.Identity{Authenticated: true, Module: p.Module}
}

// IdentityPolicy maps certificate identities to modules. The zero value rejects everything
// (fail closed): there is no default module and no wildcard.
type IdentityPolicy struct {
	// TrustDomain is the only trust domain accepted in the SPIFFE URI, for example
	// "cluster-a.titanops.local".
	TrustDomain string
	// Modules maps ServiceAccount to the module name that its events get.
	Modules map[ServiceAccount]string
}

// ReservedModules are never mapped to an agent. "correlation" and "titanops" are the names
// the core gives its own events, and a module name that counts as a separate trusted module
// in the engine's spoofing guard must not be claimable by a sender.
var ReservedModules = map[string]bool{"correlation": true, "titanops": true}

var (
	reTrustDomain = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	reNamespace   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	reSAName      = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
)

func validDomainText(s string, re *regexp.Regexp, max int) bool {
	return len(s) > 0 && len(s) <= max && re.MatchString(s) && !strings.Contains(s, "..")
}

// Validate checks the policy at startup. registry is the module registry (nil means
// events.DefaultModules). An empty or invalid policy is an error: the channel never starts
// with a policy that could accept an unintended identity.
func (p IdentityPolicy) Validate(registry map[string]struct{}) error {
	if registry == nil {
		registry = events.DefaultModules
	}
	if !validDomainText(p.TrustDomain, reTrustDomain, 253) {
		return errors.New("identity policy: trust domain is empty or not a lower-case DNS name")
	}
	if len(p.Modules) == 0 {
		return errors.New("identity policy: no ServiceAccount is mapped to a module")
	}
	seen := map[string]ServiceAccount{}
	for sa, mod := range p.Modules {
		if !validDomainText(sa.Namespace, reNamespace, 63) || !validDomainText(sa.Name, reSAName, 253) {
			return fmt.Errorf("identity policy: %q is not a valid namespace/serviceaccount", sa.String())
		}
		if ReservedModules[mod] {
			return fmt.Errorf("identity policy: module %q is reserved for the core and cannot be mapped to an agent", mod)
		}
		if _, ok := registry[mod]; !ok {
			return fmt.Errorf("identity policy: module %q (for %s) is not in the module registry", mod, sa)
		}
		if other, dup := seen[mod]; dup {
			return fmt.Errorf("identity policy: module %q is mapped from both %s and %s; one identity per module", mod, other, sa)
		}
		seen[mod] = sa
	}
	return nil
}

// ParseIdentityMap parses "namespace/serviceaccount=module,namespace/serviceaccount=module".
// A repeated ServiceAccount, an empty entry or a malformed entry is an error.
func ParseIdentityMap(s string) (map[ServiceAccount]string, error) {
	out := map[ServiceAccount]string{}
	if strings.TrimSpace(s) == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		left, mod, ok := strings.Cut(part, "=")
		ns, name, ok2 := strings.Cut(left, "/")
		if !ok || !ok2 || ns == "" || name == "" || mod == "" || strings.ContainsAny(name, "/=") || strings.Contains(mod, "=") {
			return nil, errors.New("identity map: each entry must be namespace/serviceaccount=module")
		}
		sa := ServiceAccount{Namespace: ns, Name: name}
		if _, dup := out[sa]; dup {
			return nil, fmt.Errorf("identity map: %s appears twice", sa)
		}
		out[sa] = mod
	}
	return out, nil
}

// ParseSPIFFEURI parses spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount> strictly.
// The only accepted form is the canonical one: lower-case scheme, trust domain, namespace
// and service account made of DNS characters, no user info, port, query, fragment, escape,
// dot segment, extra or empty segment, or trailing slash.
func ParseSPIFFEURI(u *url.URL) (trustDomain string, sa ServiceAccount, err error) {
	if u == nil || u.Scheme != "spiffe" {
		return "", ServiceAccount{}, reject(CodeBadURI)
	}
	parts := strings.Split(u.Path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "ns" || parts[3] != "sa" {
		return "", ServiceAccount{}, reject(CodeBadURI)
	}
	td, ns, name := u.Host, parts[2], parts[4]
	if !validDomainText(td, reTrustDomain, 253) || !validDomainText(ns, reNamespace, 63) || !validDomainText(name, reSAName, 253) {
		return "", ServiceAccount{}, reject(CodeBadURI)
	}
	// Whatever else the URL carried (user info, port, query, fragment, opaque form, escapes,
	// a forced "?") makes it differ from the canonical string.
	if u.String() != "spiffe://"+td+"/ns/"+ns+"/sa/"+name {
		return "", ServiceAccount{}, reject(CodeBadURI)
	}
	return td, ServiceAccount{Namespace: ns, Name: name}, nil
}

// ParseSPIFFEString is ParseSPIFFEURI for a string.
func ParseSPIFFEString(s string) (string, ServiceAccount, error) {
	u, err := url.Parse(s)
	if err != nil {
		return "", ServiceAccount{}, reject(CodeBadURI)
	}
	return ParseSPIFFEURI(u)
}

// FromCertificate derives the principal from a leaf certificate that the TLS layer already
// verified against the configured CA bundle. It requires exactly one SAN, a spiffe URI, in
// the configured trust domain, whose namespace and service account are in the mapping.
// Nothing else in the certificate (subject, DNS names, e-mail, IP) is read, and a certificate
// that carries those other SAN types is rejected.
func (p IdentityPolicy) FromCertificate(cert *x509.Certificate) (Principal, error) {
	if cert == nil {
		return Principal{}, reject(CodeNoCertificate)
	}
	if len(cert.URIs) != 1 || len(cert.DNSNames) != 0 || len(cert.EmailAddresses) != 0 || len(cert.IPAddresses) != 0 {
		return Principal{}, reject(CodeBadSAN)
	}
	if cert.IsCA {
		return Principal{}, reject(CodeCACertificate)
	}
	td, sa, err := ParseSPIFFEURI(cert.URIs[0])
	if err != nil {
		return Principal{}, err
	}
	if td != p.TrustDomain {
		return Principal{}, reject(CodeTrustDomain)
	}
	mod, ok := p.Modules[sa]
	if !ok {
		return Principal{}, reject(CodeUnmapped)
	}
	return Principal{ServiceAccount: sa, Module: mod}, nil
}

// claimedIdentity returns a printable, bounded description of what a certificate claims, for
// audit logs of rejected identities. It is untrusted text: callers log it with %q.
func claimedIdentity(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	var parts []string
	for _, u := range cert.URIs {
		parts = append(parts, u.String())
	}
	sort.Strings(parts)
	s := strings.Join(parts, " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
