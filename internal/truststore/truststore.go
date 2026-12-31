package truststore

import (
	"crypto/sha1" //nolint:gosec // SHA-1 names a certificate in Windows. It protects nothing here.
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"errors"

	"github.com/BonzTM/nms-expeditions-online/internal/core"
)

var (
	// ErrForeignCertificate means that a certificate does not have the name of our CA.
	// The next start could not find it again, so the program does not install it.
	ErrForeignCertificate = errors.New("the certificate does not have the name of the CA")

	// ErrStillPresent means that Windows reported no error, but the CA is still there.
	ErrStillPresent = errors.New("the CA is still in the store")

	// ErrUnreadable means that nobody knows what is in the store after the call.
	ErrUnreadable = errors.New("the content of the store is unknown")
)

// Thumbprint is the SHA-1 hash of an encoded certificate. Windows names a certificate
// with it.
type Thumbprint [sha1.Size]byte

// ThumbprintOf returns the thumbprint of a DER certificate.
func ThumbprintOf(der []byte) Thumbprint {
	return sha1.Sum(der) //nolint:gosec // see the import
}

// String returns the form that certutil accepts and prints.
func (t Thumbprint) String() string {
	return hex.EncodeToString(t[:])
}

// RemovalCommand returns the command with which an administrator removes the
// certificate by hand.
func (t Thumbprint) RemovalCommand() string {
	return "certutil -delstore Root " + t.String()
}

// Result says what a removal did.
type Result struct {
	// Skipped is true on a system without a Windows store. Nothing was read or changed.
	Skipped bool
	// Removed has one entry for each deleted certificate.
	Removed []Thumbprint
	// Remaining has each certificate that the call had to remove and that is still
	// there, or that could be there because the store cannot be read. It is empty when
	// the error is nil. Show the RemovalCommand of each one to the player.
	Remaining []Thumbprint
}

// isOwnCA reports whether subject and issuer are both exactly the name of our CA: one
// common name with this text and no other attribute. It compares the text and not the
// bytes, because Python writes a UTF8String and Go a PrintableString. A certificate
// that Go cannot read is not from this program.
func isOwnCA(der []byte) bool {
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		return false
	}
	return isOwnName(certificate.Subject) && isOwnName(certificate.Issuer)
}

func isOwnName(name pkix.Name) bool {
	commonName := asn1.ObjectIdentifier{2, 5, 4, 3}
	return len(name.Names) == 1 &&
		name.Names[0].Type.Equal(commonName) &&
		name.Names[0].Value == core.CACommonName
}
