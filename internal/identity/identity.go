package identity

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // Windows finds a certificate by its SHA-1 thumbprint. Nothing trusts the hash.
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"time"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

const (
	// Both keys are RSA with 2048 bits, and all signatures use SHA-256, as in 1.1.x. A TLS
	// 1.3 client must accept this (RFC 8446, section 9.1), and Schannel has RSA suites for
	// TLS 1.2 in its default list.
	keyBits = 2048

	lifetime = 48 * time.Hour
	// backdate allows a clock that goes back a little during the run.
	backdate = time.Hour
)

// Identity is the key material of one run. It is only in memory, and nobody changes it
// after its creation, so several goroutines can read it at the same time.
type Identity struct {
	// Server is the certificate for the game hosts, with its key.
	Server tls.Certificate
	// CA is the certificate that a client must trust, in DER form.
	CA []byte
	// Thumbprint is the SHA-1 hash of CA. The Windows store finds the certificate by it.
	Thumbprint [sha1.Size]byte
	// RevocationList is the empty list of the CA, in DER form. Windows asks for it at
	// core.RevocationListAddress with RevocationPath.
	RevocationList []byte
	// RevocationPath is /crl/ and the serial number of the CA in hexadecimal digits. It is
	// different in each run, because Windows can cache a list by its address.
	RevocationPath string
}

// Generate makes a new CA, a server certificate for the game hosts and an empty
// revocation list. They are valid from one hour before now until 48 hours after now.
func Generate(now time.Time) (*Identity, error) {
	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return nil, fmt.Errorf("make the server key: %w", err)
	}
	made, err := issue(now, &key.PublicKey, serverTemplate(now, core.GameHosts()))
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(made.servers[0])
	if err != nil {
		return nil, fmt.Errorf("read the server certificate: %w", err)
	}
	return &Identity{
		Server:         tls.Certificate{Certificate: made.servers, PrivateKey: key, Leaf: leaf},
		CA:             made.ca,
		Thumbprint:     sha1.Sum(made.ca), //nolint:gosec // see the import
		RevocationList: made.revocationList,
		RevocationPath: made.revocationPath,
	}, nil
}

// issued is everything that one CA signed, in DER form.
type issued struct {
	ca, revocationList []byte
	servers            [][]byte
	revocationPath     string
}

// issue makes a CA and signs one certificate for each template. It writes the address of
// the revocation list into each template, because that has the serial number of the CA. The
// key of the CA is a local variable, so nobody can sign with it after the return.
func issue(now time.Time, serverKey *rsa.PublicKey, templates ...*x509.Certificate) (*issued, error) {
	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return nil, fmt.Errorf("make the CA key: %w", err)
	}
	template := caTemplate(now)
	made := &issued{}
	if made.ca, err = x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key); err != nil {
		return nil, fmt.Errorf("sign the CA certificate: %w", err)
	}
	// The parsed form has the key identifier, which the next signatures copy.
	ca, err := x509.ParseCertificate(made.ca)
	if err != nil {
		return nil, fmt.Errorf("read the CA certificate: %w", err)
	}
	made.revocationPath = "/crl/" + ca.SerialNumber.Text(16)
	for _, template := range templates {
		template.CRLDistributionPoints = []string{"http://" + core.RevocationListAddress + made.revocationPath}
		var server []byte
		if server, err = x509.CreateCertificate(rand.Reader, template, ca, serverKey, key); err != nil {
			return nil, fmt.Errorf("sign the server certificate: %w", err)
		}
		made.servers = append(made.servers, server)
	}
	made.revocationList, err = x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number:     big.NewInt(1),
		ThisUpdate: now.Add(-backdate),
		NextUpdate: now.Add(lifetime),
	}, ca, key)
	if err != nil {
		return nil, fmt.Errorf("sign the revocation list: %w", err)
	}
	return made, nil
}

// caTemplate limits the CA to the game hosts. Permitted names alone do not limit
// addresses, so all addresses are excluded.
func caTemplate(now time.Time) *x509.Certificate {
	return &x509.Certificate{
		Subject:                     pkix.Name{CommonName: core.CACommonName},
		NotBefore:                   now.Add(-backdate),
		NotAfter:                    now.Add(lifetime),
		KeyUsage:                    x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true, // the flag of the whole extension
		PermittedDNSDomains:         core.GameHosts(),
		ExcludedIPRanges: []*net.IPNet{
			{IP: net.IPv4zero.To4(), Mask: net.CIDRMask(0, 8*net.IPv4len)},
			{IP: net.IPv6zero, Mask: net.CIDRMask(0, 8*net.IPv6len)},
		},
	}
}

func serverTemplate(now time.Time, hosts []string) *x509.Certificate {
	return &x509.Certificate{
		Subject:               pkix.Name{CommonName: core.HostAuth},
		DNSNames:              hosts,
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.Add(lifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
}
