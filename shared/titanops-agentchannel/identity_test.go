package agentchannel

import (
	"crypto/x509"
	"net"
	"net/url"
	"strings"
	"testing"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

func TestParseSPIFFEString(t *testing.T) {
	td := "cluster-a.titanops.local"
	ok := map[string]ServiceAccount{
		"spiffe://" + td + "/ns/titanops/sa/earthworm-agent": {Namespace: "titanops", Name: "earthworm-agent"},
		"spiffe://" + td + "/ns/a/sa/b":                      {Namespace: "a", Name: "b"},
		"spiffe://" + td + "/ns/a-b/sa/x.y-z":                {Namespace: "a-b", Name: "x.y-z"},
	}
	for in, want := range ok {
		gotTD, got, err := ParseSPIFFEString(in)
		if err != nil || gotTD != td || got != want {
			t.Errorf("%q: %q %v %v", in, gotTD, got, err)
		}
	}
	bad := []string{
		"", "spiffe://", "spiffe://" + td, "spiffe://" + td + "/", "spiffe://" + td + "/ns/a/sa/",
		"spiffe://" + td + "/ns//sa/b", "spiffe://" + td + "/ns/a/sa/b/", "spiffe://" + td + "/ns/a/sa/b/c",
		"spiffe://" + td + "/sa/b/ns/a", "spiffe://" + td + "/module/earthworm",
		"spiffe://" + td + "/ns/a/sa/b?x=1", "spiffe://" + td + "/ns/a/sa/b#f", "spiffe://" + td + "/ns/a/sa/b?",
		"spiffe://u@" + td + "/ns/a/sa/b", "spiffe://" + td + ":443/ns/a/sa/b",
		"spiffe://" + td + "/ns/A/sa/b", "spiffe://" + td + "/ns/a/sa/B", "spiffe://CLUSTER.local/ns/a/sa/b",
		"spiffe://" + td + "/ns/a/sa/%62", "spiffe://" + td + "/ns/%61/sa/b",
		"spiffe://" + td + "/ns/../sa/b", "spiffe://" + td + "/ns/a/sa/..", "spiffe://" + td + "/ns/a/sa/a..b",
		"spiffe://" + td + "/ns/a/sa/-b", "spiffe://" + td + "/ns/a_b/sa/c", "spiffe://" + td + "/ns/a/sa/b\x00",
		"spiffe:/" + td + "/ns/a/sa/b", "spiffe:" + td + "/ns/a/sa/b", "spiffe:///ns/a/sa/b",
		"https://" + td + "/ns/a/sa/b", "spiffe-x://" + td + "/ns/a/sa/b",
		"spiffe://" + td + "/ns/" + strings.Repeat("a", 64) + "/sa/b",
		"spiffe://" + td + "/ns/a/sa/" + strings.Repeat("a", 254),
		"spiffe://" + td + "/ns/a/sa/b c", "spiffe://" + td + "/ns/a/sa/é",
	}
	for _, in := range bad {
		if _, _, err := ParseSPIFFEString(in); err == nil {
			t.Errorf("%q was accepted", in)
		} else if strings.Contains(err.Error(), "ns/a") {
			t.Errorf("error echoes the input: %v", err)
		}
	}
}

// FuzzParseSPIFFEString: whatever the input, an accepted identity is canonical and made only
// of the allowed characters, so two different strings never name one ServiceAccount except
// for the case of the scheme, which URL parsing folds.
func FuzzParseSPIFFEString(f *testing.F) {
	for _, s := range []string{
		"spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent", "spiffe://x/ns/a/sa/b", "", "spiffe://",
		"spiffe://x/ns/a/sa/b?", "spiffe://x/ns/a/sa/%2e%2e", "SPIFFE://x/ns/a/sa/b", "spiffe://x/ns/a/sa/b/../c",
		"spiffe://u:p@x/ns/a/sa/b", "spiffe://x:1/ns/a/sa/b", "spiffe://x//ns/a/sa/b",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		td, sa, err := ParseSPIFFEString(in)
		if err != nil {
			if _, ok := err.(*IdentityError); !ok {
				t.Fatalf("error of type %T", err)
			}
			return
		}
		canon := "spiffe://" + td + "/ns/" + sa.Namespace + "/sa/" + sa.Name
		// URL parsing folds the case of the scheme and drops an empty fragment ("#" at the end),
		// so the certificate string and the canonical one name the same identity.
		rest := strings.TrimSuffix(in, "#")
		if len(rest) < 9 || !strings.EqualFold(rest[:9], "spiffe://") || rest[9:] != canon[9:] {
			t.Fatalf("accepted a non-canonical string %q for %q", in, canon)
		}
		for _, r := range canon {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-./:", r)) {
				t.Fatalf("accepted %q with the character %q", canon, r)
			}
		}
		td2, sa2, err2 := ParseSPIFFEString(canon)
		if err2 != nil || td2 != td || sa2 != sa {
			t.Fatalf("not idempotent for %q", canon)
		}
	})
}

func certWith(uris []string, mut func(*x509.Certificate)) *x509.Certificate {
	c := &x509.Certificate{}
	for _, u := range uris {
		pu, _ := url.Parse(u)
		c.URIs = append(c.URIs, pu)
	}
	if mut != nil {
		mut(c)
	}
	return c
}

func TestFromCertificateTable(t *testing.T) {
	p := IdentityPolicy{TrustDomain: "td.local", Modules: map[ServiceAccount]string{
		{Namespace: "ns", Name: "a"}: "earthworm", {Namespace: "ns", Name: "b"}: "tlapix",
	}}
	good := "spiffe://td.local/ns/ns/sa/a"
	tests := []struct {
		name string
		cert *x509.Certificate
		want string // error code, or "" for success
	}{
		{"valid", certWith([]string{good}, nil), ""},
		{"nil certificate", nil, CodeNoCertificate},
		{"no SAN", certWith(nil, nil), CodeBadSAN},
		{"two URIs", certWith([]string{good, "spiffe://td.local/ns/ns/sa/b"}, nil), CodeBadSAN},
		{"same URI twice", certWith([]string{good, good}, nil), CodeBadSAN},
		{"DNS SAN added", certWith([]string{good}, func(c *x509.Certificate) { c.DNSNames = []string{"x"} }), CodeBadSAN},
		{"email SAN added", certWith([]string{good}, func(c *x509.Certificate) { c.EmailAddresses = []string{"a@b"} }), CodeBadSAN},
		{"IP SAN added", certWith([]string{good}, func(c *x509.Certificate) { c.IPAddresses = []net.IP{net.IPv4(1, 2, 3, 4)} }), CodeBadSAN},
		{"CA leaf", certWith([]string{good}, func(c *x509.Certificate) { c.IsCA = true }), CodeCACertificate},
		{"bad URI", certWith([]string{"spiffe://td.local/ns/ns/sa/a/x"}, nil), CodeBadURI},
		{"other trust domain", certWith([]string{"spiffe://td.example/ns/ns/sa/a"}, nil), CodeTrustDomain},
		{"unmapped SA", certWith([]string{"spiffe://td.local/ns/ns/sa/zzz"}, nil), CodeUnmapped},
		{"mapped name in another namespace", certWith([]string{"spiffe://td.local/ns/other/sa/a"}, nil), CodeUnmapped},
		{"zero policy rejects everything", certWith([]string{good}, nil), CodeTrustDomain},
	}
	for _, tc := range tests {
		pol := p
		if tc.name == "zero policy rejects everything" {
			pol = IdentityPolicy{}
		}
		got, err := pol.FromCertificate(tc.cert)
		if tc.want == "" {
			if err != nil || got.Module != "earthworm" || got.ServiceAccount != (ServiceAccount{"ns", "a"}) {
				t.Errorf("%s: %+v %v", tc.name, got, err)
			}
			continue
		}
		ie, ok := err.(*IdentityError)
		if !ok || ie.Code != tc.want {
			t.Errorf("%s: want %s, got %v", tc.name, tc.want, err)
		}
	}
}

func TestPrincipalEventsIdentityNeverCarriesAnInstance(t *testing.T) {
	id := Principal{Module: "tlapix"}.EventsIdentity()
	if !id.Authenticated || id.Module != "tlapix" || id.Instance != "" {
		t.Fatalf("%+v", id)
	}
}

func TestPolicyValidateFailsClosed(t *testing.T) {
	ok := map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "earthworm"}
	cases := map[string]IdentityPolicy{
		"zero":                 {},
		"no trust domain":      {Modules: ok},
		"upper-case domain":    {TrustDomain: "TD.local", Modules: ok},
		"trust domain scheme":  {TrustDomain: "spiffe://td", Modules: ok},
		"empty mapping":        {TrustDomain: "td.local"},
		"unknown module":       {TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "not-a-module"}},
		"reserved correlation": {TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "correlation"}},
		"reserved titanops":    {TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "titanops"}},
		"bad namespace":        {TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "N/S", Name: "a"}: "earthworm"}},
		"bad service account":  {TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a b"}: "earthworm"}},
		"two accounts one module": {TrustDomain: "td.local", Modules: map[ServiceAccount]string{
			{Namespace: "ns", Name: "a"}: "earthworm", {Namespace: "ns", Name: "b"}: "earthworm"}},
	}
	for name, p := range cases {
		if err := p.Validate(nil); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := (IdentityPolicy{TrustDomain: "td.local", Modules: ok}).Validate(nil); err != nil {
		t.Fatal(err)
	}
	// A custom registry decides which module names exist.
	reg := map[string]struct{}{"mymodule": {}}
	custom := IdentityPolicy{TrustDomain: "td.local", Modules: map[ServiceAccount]string{{Namespace: "ns", Name: "a"}: "mymodule"}}
	if err := custom.Validate(reg); err != nil {
		t.Fatal(err)
	}
	if err := custom.Validate(events.DefaultModules); err == nil {
		t.Fatal("a module outside the registry was accepted")
	}
}

func TestParseIdentityMap(t *testing.T) {
	m, err := ParseIdentityMap("titanops/earthworm-agent=earthworm, titanops/tlapix-agent=tlapix")
	if err != nil || len(m) != 2 || m[ServiceAccount{"titanops", "tlapix-agent"}] != "tlapix" {
		t.Fatalf("%v %v", m, err)
	}
	if m, err := ParseIdentityMap(""); err != nil || len(m) != 0 {
		t.Fatalf("empty: %v %v", m, err)
	}
	for _, bad := range []string{
		"x", "a/b", "a=b", "/b=m", "a/=m", "a/b=", "a/b=m,", ",a/b=m", "a/b=m,a/b=n", "a/b/c=m", "a/b=m=n", "a/b=m,,c/d=n",
	} {
		if _, err := ParseIdentityMap(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
