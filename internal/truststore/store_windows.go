package truststore

import (
	"errors"
	"fmt"
	"io/fs"
	"runtime"
	"slices"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Who frees a certificate context. The quotes are from the page of each function at
// https://learn.microsoft.com/windows/win32/api/wincrypt/ :
//
//   - CertCreateCertificateContext: "When you have finished using the certificate
//     context, free it by calling the CertFreeCertificateContext function."
//   - CertAddCertificateContextToStore: "the function creates a new copy of the context
//     and adds it to the store." The caller still frees its own context.
//   - CertEnumCertificatesInStore: "A non-NULL pPrevCertContext passed to
//     CertEnumCertificatesInStore is always freed even for an error."
//   - CertDuplicateCertificateContext: "When you have finished using the duplicate
//     context, decrease its reference count by calling the CertFreeCertificateContext
//     function."
//   - CertDeleteCertificateFromStore: "always frees pCertContext by calling the
//     CertFreeCertificateContext function, even if an error is encountered."
//
// So the enumeration owns the context that it returned, and a deletion needs a duplicate.

// maxCertificateBytes is far above the size of our CA, which has less than 2 KiB.
const maxCertificateBytes = 1 << 20

// Store names a certificate store of Windows. Each call opens and closes it. Several
// goroutines can use a Store at the same time.
type Store struct {
	provider uintptr
	// flags has the location in the high word and the access in the low word.
	flags      uint32
	name       string
	closeFlags uint32
}

// MachineRoot returns the root store of the computer, where 1.1.x puts its CA. A change
// needs administrator rights. Without them the store opens for reading, so a failed
// removal can still say what remains.
func MachineRoot() Store {
	return Store{
		provider: windows.CERT_STORE_PROV_SYSTEM,
		flags: windows.CERT_SYSTEM_STORE_LOCAL_MACHINE |
			windows.CERT_STORE_OPEN_EXISTING_FLAG | windows.CERT_STORE_MAXIMUM_ALLOWED_FLAG,
		name: "Root",
	}
}

// Add puts the CA into the store. A second call with the same CA changes nothing. Call
// RemoveLeftovers first, because Add does not remove an older CA. An error is
// fs.ErrPermission when Windows denies the access.
func (s Store) Add(der []byte) error {
	if !isOwnCA(der) {
		return ErrForeignCertificate
	}
	return s.use(func(store windows.Handle) error { return addTo(store, der) })
}

// Remove deletes the CA with this thumbprint and no other certificate. An absent CA is
// not an error. An error is fs.ErrPermission when Windows denies the access.
func (s Store) Remove(target Thumbprint) (Result, error) {
	result, err := removeAll(s.use, hasThumbprint(target))
	if errors.Is(err, ErrUnreadable) {
		result.Remaining = union(result.Remaining, []Thumbprint{target})
	}
	return result, err
}

// RemoveLeftovers deletes each CA that an earlier run left, also a run of 1.1.x. With
// ErrUnreadable, more of them can be in the store than the result names.
//
// The caller must hold port 443 first. The CA of a second instance that runs has the
// same name, so this call removes it too. The port proves that no other instance runs.
func (s Store) RemoveLeftovers() (Result, error) {
	return removeAll(s.use, isOwnCA)
}

// removeAll opens the store again after the deletion, so the result does not depend on
// what the first handle remembers.
func removeAll(use func(func(windows.Handle) error) error, matches func([]byte) bool) (Result, error) {
	var result Result
	var failed []Thumbprint
	err := use(func(store windows.Handle) (err error) {
		result.Removed, failed, err = deleteMatching(certificatesIn(store), matches)
		return err
	})
	readErr := use(func(store windows.Handle) (err error) {
		result.Remaining, err = list(certificatesIn(store), matches)
		return err
	})
	if readErr != nil {
		result.Remaining = union(result.Remaining, failed)
		return result, errors.Join(err, fmt.Errorf("%w: %w", ErrUnreadable, readErr))
	}
	if err == nil && len(result.Remaining) > 0 {
		err = ErrStillPresent
	}
	return result, err
}

// use opens the store for the time of the work.
func (s Store) use(work func(windows.Handle) error) (err error) {
	name, err := windows.UTF16PtrFromString(s.name)
	if err != nil {
		return fmt.Errorf("store name: %w", err)
	}
	// Windows gets the address as a number, which does not keep the name alive.
	var pinner runtime.Pinner
	pinner.Pin(name)
	defer pinner.Unpin()
	store, err := windows.CertOpenStore(s.provider, 0, 0, s.flags, uintptr(unsafe.Pointer(name)))
	if err != nil {
		return storeError("open the certificate store", err)
	}
	defer func() {
		if closeErr := windows.CertCloseStore(store, s.closeFlags); closeErr != nil {
			err = errors.Join(err, storeError("close the certificate store", closeErr))
		}
	}()
	return work(store)
}

func addTo(store windows.Handle, der []byte) error {
	size := len(der)
	if size > maxCertificateBytes {
		return fmt.Errorf("the certificate has %d bytes, more than %d", size, maxCertificateBytes)
	}
	certificate, err := windows.CertCreateCertificateContext(
		windows.X509_ASN_ENCODING, unsafe.SliceData(der), uint32(size))
	if err != nil {
		return storeError("read the certificate", err)
	}
	defer windows.CertFreeCertificateContext(certificate) //nolint:errcheck // "The function always returns nonzero."
	// certutil -addstore -f replaces an equal certificate too.
	err = windows.CertAddCertificateContextToStore(store, certificate, windows.CERT_STORE_ADD_REPLACE_EXISTING, nil)
	if err != nil {
		return storeError("add the certificate", err)
	}
	return nil
}

// deleteMatching first collects and then deletes, so no deletion happens during the
// enumeration. It tries every match, also after a failure, and returns what it deleted
// and what it could not delete.
func deleteMatching(next enumeration, matches func([]byte) bool) (removed, failed []Thumbprint, err error) {
	var found []*windows.CertContext
	err = forEach(next, func(certificate *windows.CertContext) {
		if matches(encoded(certificate)) {
			found = append(found, windows.CertDuplicateCertificateContext(certificate))
		}
	})
	for _, duplicate := range found {
		thumbprint := ThumbprintOf(encoded(duplicate))
		if deleteErr := windows.CertDeleteCertificateFromStore(duplicate); deleteErr != nil {
			err = errors.Join(err, storeError("delete the certificate "+thumbprint.String(), deleteErr))
			failed = append(failed, thumbprint)
			continue
		}
		removed = append(removed, thumbprint)
	}
	return removed, failed, err
}

func list(next enumeration, matches func([]byte) bool) ([]Thumbprint, error) {
	var found []Thumbprint
	err := forEach(next, func(certificate *windows.CertContext) {
		if der := encoded(certificate); matches(der) {
			found = append(found, ThumbprintOf(der))
		}
	})
	return found, err
}

// enumeration returns the certificate after the previous one and frees the previous one,
// also with an error. After the last certificate it returns CRYPT_E_NOT_FOUND.
type enumeration func(previous *windows.CertContext) (*windows.CertContext, error)

func certificatesIn(store windows.Handle) enumeration {
	return func(previous *windows.CertContext) (*windows.CertContext, error) {
		return windows.CertEnumCertificatesInStore(store, previous)
	}
}

// forEach calls visit for each certificate. The context is valid only during the visit.
func forEach(next enumeration, visit func(*windows.CertContext)) error {
	var certificate *windows.CertContext
	for {
		var err error
		certificate, err = next(certificate)
		if errors.Is(err, syscall.Errno(windows.CRYPT_E_NOT_FOUND)) {
			return nil
		}
		if err != nil {
			return storeError("list the certificates", err)
		}
		visit(certificate)
	}
}

func union(seen, more []Thumbprint) []Thumbprint {
	for _, thumbprint := range more {
		if !slices.Contains(seen, thumbprint) {
			seen = append(seen, thumbprint)
		}
	}
	return seen
}

func hasThumbprint(target Thumbprint) func([]byte) bool {
	return func(der []byte) bool { return ThumbprintOf(der) == target }
}

// encoded returns the certificate in the memory of Windows. It is valid as long as the
// context.
func encoded(certificate *windows.CertContext) []byte {
	return unsafe.Slice(certificate.EncodedCert, certificate.Length)
}

// storeError adds fs.ErrPermission to the COM form of "access denied". Go does that
// only for ERROR_ACCESS_DENIED.
func storeError(action string, err error) error {
	if errors.Is(err, syscall.Errno(windows.E_ACCESSDENIED)) {
		return fmt.Errorf("%s: %w: %w", action, fs.ErrPermission, err)
	}
	return fmt.Errorf("%s: %w", action, err)
}
