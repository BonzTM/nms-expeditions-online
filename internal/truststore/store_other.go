//go:build !windows

package truststore

// Store stands for a certificate store that this system does not have. The game runs
// through Proton there, and 1.1.x installs no CA either.
type Store struct{}

// MachineRoot returns a store that does nothing.
func MachineRoot() Store { return Store{} }

// Add changes nothing. It refuses the same certificates as on Windows.
func (Store) Add(der []byte) (Result, error) {
	if !isOwnCA(der) {
		return Result{Skipped: true}, ErrForeignCertificate
	}
	return Result{Skipped: true}, nil
}

// Remove changes nothing.
func (Store) Remove(Thumbprint) (Result, error) { return Result{Skipped: true}, nil }

// RemoveLeftovers changes nothing.
func (Store) RemoveLeftovers() (Result, error) { return Result{Skipped: true}, nil }
