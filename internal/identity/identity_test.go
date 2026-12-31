package identity

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"fmt"
	"maps"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

var testTime = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// run is the result of Generate in parsed form.
type run struct {
	*Identity
	ca, server *x509.Certificate
	crl        *x509.RevocationList
}

func generate(t *testing.T, now time.Time) run {
	t.Helper()
	made, err := Generate(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(made.Server.Certificate) != 1 {
		t.Fatalf("the server sends %d certificates, want only its own", len(made.Server.Certificate))
	}
	crl, err := x509.ParseRevocationList(made.RevocationList)
	if err != nil {
		t.Fatal(err)
	}
	return run{made, parse(t, made.CA), parse(t, made.Server.Certificate[0]), crl}
}

func parse(t *testing.T, der []byte) *x509.Certificate {
	t.Helper()
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

func verify(ca, server *x509.Certificate, host string, at time.Time) error {
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	_, err := server.Verify(x509.VerifyOptions{DNSName: host, Roots: roots, CurrentTime: at})
	return err
}

// critical returns the critical flag of the extension 2.5.29.last.
func critical(t *testing.T, certificate *x509.Certificate, last int) bool {
	t.Helper()
	for _, extension := range certificate.Extensions {
		if extension.Id.Equal([]int{2, 5, 29, last}) {
			return extension.Critical
		}
	}
	t.Fatalf("no extension 2.5.29.%d", last)
	return false
}

func checkKey(t *testing.T, certificate *x509.Certificate) {
	t.Helper()
	key, ok := certificate.PublicKey.(*rsa.PublicKey)
	if !ok || key.N.BitLen() != 2048 {
		t.Errorf("%s: key = %T, want RSA with 2048 bits", certificate.Subject, certificate.PublicKey)
	}
	if certificate.SignatureAlgorithm != x509.SHA256WithRSA {
		t.Errorf("%s: signature = %v", certificate.Subject, certificate.SignatureAlgorithm)
	}
}

func checkPeriod(t *testing.T, name string, from, until time.Time) {
	t.Helper()
	if !from.Equal(testTime.Add(-time.Hour)) || !until.Equal(testTime.Add(48*time.Hour)) {
		t.Errorf("%s is valid from %v until %v", name, from, until)
	}
}

func TestCA(t *testing.T) {
	made := generate(t, testTime)
	ca := made.ca
	if ca.Subject.String() != "CN="+core.CACommonName || !bytes.Equal(ca.RawSubject, ca.RawIssuer) {
		t.Errorf("subject %q, issuer %q", ca.Subject, ca.Issuer)
	}
	if err := ca.CheckSignatureFrom(ca); err != nil {
		t.Errorf("the CA did not sign itself: %v", err)
	}
	if !ca.IsCA || !ca.MaxPathLenZero || !critical(t, ca, 19) {
		t.Errorf("CA %v, path length zero %v; want a critical path length of 0", ca.IsCA, ca.MaxPathLenZero)
	}
	if ca.KeyUsage != x509.KeyUsageCertSign|x509.KeyUsageCRLSign || !critical(t, ca, 15) {
		t.Errorf("key usage = %b", ca.KeyUsage)
	}
	if len(ca.SubjectKeyId) == 0 {
		t.Error("no subject key identifier")
	}
	if made.Thumbprint != sha1.Sum(made.CA) {
		t.Errorf("thumbprint = %X", made.Thumbprint)
	}
	checkKey(t, ca)
	checkPeriod(t, "the CA", ca.NotBefore, ca.NotAfter)
}

func TestCANameConstraints(t *testing.T) {
	ca := generate(t, testTime).ca
	if !critical(t, ca, 30) {
		t.Error("the name constraints are not critical")
	}
	if !slices.Equal(ca.PermittedDNSDomains, core.GameHosts()) {
		t.Errorf("permitted names = %q", ca.PermittedDNSDomains)
	}
	excluded := make([]string, 0, 2)
	for _, network := range ca.ExcludedIPRanges {
		excluded = append(excluded, network.String())
	}
	if !slices.Equal(excluded, []string{"0.0.0.0/0", "::/0"}) {
		t.Errorf("excluded addresses = %q", excluded)
	}
}

func TestServerCertificate(t *testing.T) {
	made := generate(t, testTime)
	server := made.server
	if !slices.Equal(server.DNSNames, core.GameHosts()) || len(server.IPAddresses) != 0 {
		t.Errorf("names = %q, addresses = %v", server.DNSNames, server.IPAddresses)
	}
	if server.IsCA || server.KeyUsage != x509.KeyUsageDigitalSignature {
		t.Errorf("CA = %v, key usage = %b", server.IsCA, server.KeyUsage)
	}
	if !slices.Equal(server.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}) {
		t.Errorf("extended key usage = %v", server.ExtKeyUsage)
	}
	if len(server.AuthorityKeyId) == 0 || !bytes.Equal(server.AuthorityKeyId, made.ca.SubjectKeyId) {
		t.Errorf("authority key = %X, want %X", server.AuthorityKeyId, made.ca.SubjectKeyId)
	}
	if made.RevocationPath != fmt.Sprintf("/crl/%x", made.ca.SerialNumber) {
		t.Errorf("path of the revocation list = %q, serial number of the CA = %x", made.RevocationPath, made.ca.SerialNumber)
	}
	if !slices.Equal(server.CRLDistributionPoints, []string{"http://127.0.0.1:18625" + made.RevocationPath}) {
		t.Errorf("revocation list at %q", server.CRLDistributionPoints)
	}
	checkKey(t, server)
	checkPeriod(t, "the server certificate", server.NotBefore, server.NotAfter)
}

func TestServerKey(t *testing.T) {
	made := generate(t, testTime)
	key, ok := made.Server.PrivateKey.(*rsa.PrivateKey)
	if !ok || !key.PublicKey.Equal(made.server.PublicKey) {
		t.Error("the private key does not belong to the server certificate")
	}
	if ok && key.PublicKey.Equal(made.ca.PublicKey) {
		t.Error("the result contains the key of the CA")
	}
	if made.Server.Leaf == nil || !made.Server.Leaf.Equal(made.server) {
		t.Error("Leaf is not the server certificate")
	}
}

func TestRevocationList(t *testing.T) {
	made := generate(t, testTime)
	if err := made.crl.CheckSignatureFrom(made.ca); err != nil {
		t.Errorf("signature: %v", err)
	}
	if len(made.crl.RevokedCertificateEntries) != 0 {
		t.Errorf("%d revoked certificates", len(made.crl.RevokedCertificateEntries))
	}
	checkPeriod(t, "the revocation list", made.crl.ThisUpdate, made.crl.NextUpdate)
}

// A key or a certificate from one run must have no value in the next run.
func TestEachRunHasNewKeys(t *testing.T) {
	first, second := generate(t, testTime), generate(t, testTime)
	if bytes.Equal(first.ca.RawSubjectPublicKeyInfo, second.ca.RawSubjectPublicKeyInfo) ||
		bytes.Equal(first.server.RawSubjectPublicKeyInfo, second.server.RawSubjectPublicKeyInfo) {
		t.Error("two runs have the same key")
	}
	// Windows can cache a list by its address and use it for the next run.
	if first.RevocationPath == second.RevocationPath {
		t.Errorf("two runs have the revocation list at %s", first.RevocationPath)
	}
	if err := verify(second.ca, first.server, core.HostAuth, testTime); err == nil {
		t.Error("the CA of one run accepts the certificate of another run")
	}
}

func TestVerifyAcceptsOnlyTheGameHosts(t *testing.T) {
	made := generate(t, testTime)
	for _, host := range core.GameHosts() {
		if err := verify(made.ca, made.server, host, testTime); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	for _, host := range []string{"example.com", "nomanssky.com", "127.0.0.1"} {
		if err := verify(made.ca, made.server, host, testTime); err == nil {
			t.Errorf("%s is accepted", host)
		}
	}
}

// foreignTemplates are certificates that the CA must not be able to give. The key is the
// name for the verification.
func foreignTemplates(now time.Time) map[string]*x509.Certificate {
	templates := map[string]*x509.Certificate{
		"example.com":   serverTemplate(now, []string{"example.com"}),
		"nomanssky.com": serverTemplate(now, []string{"nomanssky.com"}),
		"127.0.0.1":     serverTemplate(now, nil),
		"::1":           serverTemplate(now, nil),
	}
	for _, address := range []string{"127.0.0.1", "::1"} {
		templates[address].IPAddresses = []net.IP{net.ParseIP(address)}
	}
	return templates
}

// signForeign lets one CA sign the certificate for the game hosts and the foreign ones.
// Only a test can do this: issue takes the templates, and the program has one caller.
func signForeign(t *testing.T, now time.Time) (made *issued, key *rsa.PrivateKey, names []string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	foreign := foreignTemplates(now)
	names = append([]string{core.HostAuth}, slices.Sorted(maps.Keys(foreign))...)
	templates := make([]*x509.Certificate, len(names))
	templates[0] = serverTemplate(now, core.GameHosts())
	for i, name := range names[1:] {
		templates[i+1] = foreign[name]
	}
	made, err = issue(now, &key.PublicKey, templates...)
	if err != nil {
		t.Fatal(err)
	}
	if len(made.servers) != len(names) {
		t.Fatalf("%d certificates, want %d", len(made.servers), len(names))
	}
	return made, key, names
}

// AC-15: a certificate from the same CA for another name is rejected.
func TestNameConstraintsRejectForeignCertificates(t *testing.T) {
	made, _, names := signForeign(t, testTime)
	ca := parse(t, made.ca)
	if err := verify(ca, parse(t, made.servers[0]), names[0], testTime); err != nil {
		t.Errorf("control %s: %v", names[0], err)
	}
	for i, name := range names[1:] {
		server := parse(t, made.servers[i+1])
		if err := server.CheckSignatureFrom(ca); err != nil {
			t.Errorf("%s: the CA did not sign it: %v", name, err)
		}
		if err := server.VerifyHostname(name); err != nil {
			t.Errorf("the certificate is not for %s: %v", name, err)
		}
		if err := verify(ca, server, name, testTime); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

func BenchmarkGenerate(b *testing.B) {
	for b.Loop() {
		if _, err := Generate(testTime); err != nil {
			b.Fatal(err)
		}
	}
}
