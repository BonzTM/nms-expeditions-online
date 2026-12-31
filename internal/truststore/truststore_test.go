package truststore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

// python112CA is a CA that init_ca of the tag 1.1.2 made with cryptography 51. Nobody
// checks its dates, so it does not expire here. Its key was never written.
const python112CA = `
-----BEGIN CERTIFICATE-----
MIIC5TCCAc2gAwIBAgIULtv3lb+Tu8IJWIYud41uP/YeYqcwDQYJKoZIhvcNAQEL
BQAwIjEgMB4GA1UEAwwXTk1TIEV4cGVkaXRpb24gUHJveHkgQ0EwHhcNMjYxMjMx
MTk1MzA4WhcNMjcwMTAyMTk1MzA4WjAiMSAwHgYDVQQDDBdOTVMgRXhwZWRpdGlv
biBQcm94eSBDQTCCASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoCggEBAK6ca7cP
teNnyw/XV0xXw3nSn/YVOSYZBz60/fTYBw43rm1ajnbL+EjRTZNIfSjISNI3o5d0
7IRnTxOuCPvQs+BYLmlq2dFlvZo1BseuI2XG+vlUIgOIMmhCT/a9WR3HXQ24FJ5B
dd/3FzLPJsidbxK2+Gi4X5o5tnrlhWEMuwb+h1gGKuuj1YzY8xOecY4AIqihd4nl
syq6uzdue7rueTBh7lTKyppDsgbuWW4YaWC6/UpATiCZiTzRllUcw3rbD4Sek0sb
2Z3fn6UpZMZh7OQ6qSIsDJ+RO5myh+ABC58W4jFoa6HCkFHxtDh/u/h3qw6DD3qs
G2RExNL3tT+23csCAwEAAaMTMBEwDwYDVR0TAQH/BAUwAwEB/zANBgkqhkiG9w0B
AQsFAAOCAQEAdX1QjI9hHJEkm3ebLM8zf7oTWyYV2XBYBEM9OD6XIzqF3jnr+b81
KOM7jRAh8PAq3prhWid2jQ4ZI1V1GZTGqAbGsYLQf4r9y11z8aHJgSnadnd0wdGU
qKmFMZT9wscPoneL4LnrRYY55GyUwgPOhpgP0TEri0QyPtof/qaV5HfDYn6jSJnf
nDA4ih7nFAgeG/pNuoMu6vE5jOKsMwnleF+dJBeZaixRIUhLcA6ZtDR03XttcBDs
J82/g9mW0xKru2Qp49PdFNJLCKO27Figmj24aOfg0mtipb6foL6n3ofhl/SWSNzT
gqLqcxQEP/i5Qm/CndIUJnVuJ5+Xkl+Q7A==
-----END CERTIFICATE-----
`

func python112DER(t *testing.T) []byte {
	t.Helper()
	block, _ := pem.Decode([]byte(python112CA))
	if block == nil {
		t.Fatal("the fixture is not PEM")
	}
	return block.Bytes
}

func commonName(text string) pkix.Name { return pkix.Name{CommonName: text} }

func ownName() pkix.Name { return commonName(core.CACommonName) }

// newCertificate returns a new certificate. Nobody checks its signature, so the issuer
// needs no certificate of its own.
func newCertificate(t *testing.T, subject, issuer pkix.Name, extensions ...pkix.Extension) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial, Subject: subject, NotBefore: now, NotAfter: now.Add(time.Hour),
		ExtraExtensions: extensions,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, &x509.Certificate{Subject: issuer}, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func newOwnCA(t *testing.T) []byte {
	t.Helper()
	return newCertificate(t, ownName(), ownName())
}

// lookalikes are certificates of somebody else. No call may remove one of them.
func lookalikes(t *testing.T) map[string][]byte {
	t.Helper()
	own := core.CACommonName
	organization := pkix.Name{CommonName: own, Organization: []string{"Somebody"}}
	names := func(texts ...string) pkix.Name {
		var name pkix.Name
		for _, text := range texts {
			name.ExtraNames = append(name.ExtraNames, pkix.AttributeTypeAndValue{Type: []int{2, 5, 4, 3}, Value: text})
		}
		return name
	}
	otherAttribute := pkix.Name{Organization: []string{own}}
	same := func(name pkix.Name) []byte { return newCertificate(t, name, name) }
	return map[string][]byte{
		"longer at the end":      same(commonName(own + " 2")),
		"longer at the start":    same(commonName("My " + own)),
		"shorter":                same(commonName("NMS Expedition Proxy")),
		"other case":             same(commonName("nms expedition proxy ca")),
		"other issuer":           newCertificate(t, ownName(), commonName("Somebody")),
		"issued by our CA":       newCertificate(t, commonName("nomanssky.com"), ownName()),
		"one more attribute":     same(organization),
		"our name is second":     same(names("Somebody", own)),
		"our name is first":      same(names(own, "Somebody")),
		"name as organization":   same(otherAttribute),
		"certificate of another": same(commonName("Somebody")),
	}
}

func TestIsOwnCA(t *testing.T) {
	extension := pkix.Extension{Id: []int{1, 2, 3, 4}, Value: []byte{5, 0}}
	for name, der := range map[string][]byte{
		"1.1.2":             python112DER(t),
		"this program":      newOwnCA(t),
		"with an extension": newCertificate(t, ownName(), ownName(), extension),
	} {
		if !isOwnCA(der) {
			t.Errorf("%s: the CA was not recognized", name)
		}
	}
	for name, der := range lookalikes(t) {
		if isOwnCA(der) {
			t.Errorf("%s: a foreign certificate was taken for the CA", name)
		}
	}
	for name, der := range map[string][]byte{"empty": nil, "not DER": []byte("NMS Expedition Proxy CA")} {
		if isOwnCA(der) {
			t.Errorf("%s: taken for the CA", name)
		}
	}
}

// The expected value comes from `openssl x509 -fingerprint -sha1`.
func TestRemovalCommand(t *testing.T) {
	got := ThumbprintOf(python112DER(t)).RemovalCommand()
	want := "certutil -delstore Root 959e31b682dfed0a19329dd94a82e0c8cb330198"
	if got != want {
		t.Errorf("command = %q, want %q", got, want)
	}
}
