package truststore

import (
	"crypto/rand"
	"crypto/x509/pkix"
	"errors"
	"io/fs"
	"maps"
	"slices"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The tests use a store in memory or a store of the current user with a name that only
// the test knows. Windows trusts neither of them. The real store has its own test
// behind the build tag machineroot.

func anyCertificate([]byte) bool { return true }

// openMemory returns an empty store in memory. The close at the end fails when the code
// did not free each context that it got from the store.
func openMemory(t *testing.T) windows.Handle {
	t.Helper()
	store, err := windows.CertOpenStore(windows.CERT_STORE_PROV_MEMORY, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.CertCloseStore(store, windows.CERT_CLOSE_STORE_CHECK_FLAG); err != nil {
			t.Errorf("a context was not freed: %v", err)
		}
	})
	return store
}

func mustAdd(t *testing.T, store windows.Handle, certificates ...[]byte) {
	t.Helper()
	for _, der := range certificates {
		if err := addTo(store, der); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
}

func sorted(thumbprints []Thumbprint) []string {
	texts := make([]string, 0, len(thumbprints))
	for _, thumbprint := range thumbprints {
		texts = append(texts, thumbprint.String())
	}
	slices.Sort(texts)
	return texts
}

func thumbprintsOf(certificates ...[]byte) []Thumbprint {
	thumbprints := make([]Thumbprint, 0, len(certificates))
	for _, der := range certificates {
		thumbprints = append(thumbprints, ThumbprintOf(der))
	}
	return thumbprints
}

func checkSet(t *testing.T, what string, got []Thumbprint, want ...[]byte) {
	t.Helper()
	if !slices.Equal(sorted(got), sorted(thumbprintsOf(want...))) {
		t.Errorf("%s = %v, want %v", what, sorted(got), sorted(thumbprintsOf(want...)))
	}
}

func checkContent(t *testing.T, store windows.Handle, want ...[]byte) {
	t.Helper()
	got, err := list(certificatesIn(store), anyCertificate)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	checkSet(t, "store", got, want...)
}

func TestMemoryAddTwiceKeepsOne(t *testing.T) {
	store := openMemory(t)
	checkContent(t, store)
	own := newOwnCA(t)
	mustAdd(t, store, own)
	checkContent(t, store, own)
	mustAdd(t, store, own)
	checkContent(t, store, own)
}

func TestMemoryAddRefusesDamagedCertificate(t *testing.T) {
	store := openMemory(t)
	if err := addTo(store, []byte("no certificate")); err == nil {
		t.Error("add accepted text")
	}
	checkContent(t, store)
}

func TestMemoryRemovesOneOfTwoWithTheSameName(t *testing.T) {
	store := openMemory(t)
	first, second := newOwnCA(t), newOwnCA(t)
	mustAdd(t, store, first, second)
	removed, _, err := deleteMatching(certificatesIn(store), hasThumbprint(ThumbprintOf(first)))
	if err != nil {
		t.Fatal(err)
	}
	checkSet(t, "removed", removed, first)
	checkContent(t, store, second)

	removed, _, err = deleteMatching(certificatesIn(store), hasThumbprint(ThumbprintOf(first)))
	if err != nil {
		t.Errorf("remove of an absent CA: %v", err)
	}
	checkSet(t, "removed", removed)
	checkContent(t, store, second)
}

// AC-30: leftovers go, also several in a row, and everything else stays.
func TestMemoryRemovesOnlyLeftovers(t *testing.T) {
	store := openMemory(t)
	own := [][]byte{python112DER(t), newOwnCA(t), newOwnCA(t)}
	foreign := slices.Collect(maps.Values(lookalikes(t)))
	mustAdd(t, store, own[:2]...)
	mustAdd(t, store, foreign...)
	mustAdd(t, store, own[2])

	removed, _, err := deleteMatching(certificatesIn(store), isOwnCA)
	if err != nil {
		t.Fatal(err)
	}
	checkSet(t, "removed", removed, own...)
	checkContent(t, store, foreign...)
}

// newPrivateStore creates a store of the current user in the registry and deletes it at
// the end.
func newPrivateStore(t *testing.T) Store {
	t.Helper()
	store := Store{
		provider:   windows.CERT_STORE_PROV_SYSTEM,
		flags:      windows.CERT_SYSTEM_STORE_CURRENT_USER,
		name:       "NMSExpeditionsTest-" + rand.Text(),
		closeFlags: windows.CERT_CLOSE_STORE_CHECK_FLAG,
	}
	create := store
	create.flags |= windows.CERT_STORE_CREATE_NEW_FLAG
	if err := create.use(func(windows.Handle) error { return nil }); err != nil {
		t.Fatalf("create the private store: %v", err)
	}
	store.flags |= windows.CERT_STORE_OPEN_EXISTING_FLAG
	t.Cleanup(func() {
		remove := store
		remove.flags = windows.CERT_SYSTEM_STORE_CURRENT_USER | windows.CERT_STORE_DELETE_FLAG
		// This call returns no handle in either case. The next open gives the answer.
		if err := remove.use(func(windows.Handle) error { return nil }); err == nil {
			t.Error("the deletion returned a handle")
		}
		// Windows deletes the store. Wine deletes the certificates and keeps empty keys.
		if err := store.use(func(handle windows.Handle) error {
			checkContent(t, handle)
			return nil
		}); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("look for the deleted store: %v", err)
		}
	})
	return store
}

func contentOf(t *testing.T, store Store) []Thumbprint {
	t.Helper()
	return matchesIn(t, store, anyCertificate)
}

// checkNothingLost accepts new certificates, because Windows can add a root by itself.
func checkNothingLost(t *testing.T, step string, before, after []Thumbprint) {
	t.Helper()
	for _, thumbprint := range before {
		if !slices.Contains(after, thumbprint) {
			t.Errorf("%s: the certificate %s is gone", step, thumbprint)
		}
	}
}

func matchesIn(t *testing.T, store Store, matches func([]byte) bool) []Thumbprint {
	t.Helper()
	var content []Thumbprint
	err := store.use(func(handle windows.Handle) error {
		var err error
		content, err = list(certificatesIn(handle), matches)
		return err
	})
	if err != nil {
		t.Fatalf("read the store: %v", err)
	}
	return content
}

// put writes a certificate that Add refuses.
func put(t *testing.T, store Store, der []byte) {
	t.Helper()
	if err := store.use(func(handle windows.Handle) error { return addTo(handle, der) }); err != nil {
		t.Fatalf("put: %v", err)
	}
}

// checkLifecycle goes through the life of a CA in a store that can hold foreign
// certificates. The test of the real store runs the same steps.
func checkLifecycle(t *testing.T, store Store) {
	t.Helper()
	before := contentOf(t, store)
	current, old, older := newOwnCA(t), newOwnCA(t), python112DER(t)
	expect := func(step string, own ...[]byte) {
		t.Helper()
		checkNothingLost(t, step, before, contentOf(t, store))
		checkSet(t, step+": our CAs", matchesIn(t, store, isOwnCA), own...)
	}
	for _, der := range [][]byte{current, current, old, older} {
		if err := store.Add(der); err != nil {
			t.Fatalf("add: %v", err)
		}
	}
	expect("add", current, old, older)

	result, err := store.Remove(ThumbprintOf(current))
	if err != nil || result.Skipped {
		t.Errorf("remove = %+v, %v", result, err)
	}
	checkSet(t, "removed", result.Removed, current)
	checkSet(t, "remaining", result.Remaining)
	expect("remove", old, older)

	result, err = store.Remove(ThumbprintOf(current))
	if err != nil || len(result.Removed)+len(result.Remaining) != 0 {
		t.Errorf("second remove = %+v, %v", result, err)
	}

	result, err = store.RemoveLeftovers()
	if err != nil || result.Skipped {
		t.Errorf("leftovers = %+v, %v", result, err)
	}
	checkSet(t, "removed leftovers", result.Removed, old, older)
	checkSet(t, "remaining leftovers", result.Remaining)
	expect("leftovers")
}

func TestPrivateStoreLifecycle(t *testing.T) {
	store := newPrivateStore(t)
	foreign := slices.Collect(maps.Values(lookalikes(t)))
	for _, der := range foreign {
		put(t, store, der)
	}
	checkLifecycle(t, store)
	checkSet(t, "store", contentOf(t, store), foreign...)
}

func TestAddRefusesForeignCertificate(t *testing.T) {
	store := newPrivateStore(t)
	for name, der := range lookalikes(t) {
		if err := store.Add(der); !errors.Is(err, ErrForeignCertificate) {
			t.Errorf("%s: %v", name, err)
		}
	}
	checkSet(t, "store", contentOf(t, store))
}

func TestAccessDenied(t *testing.T) {
	store := newPrivateStore(t)
	own, other := newOwnCA(t), newOwnCA(t)
	put(t, store, own)
	denied := store
	denied.flags |= windows.CERT_STORE_READONLY_FLAG

	if err := denied.Add(other); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("add: %v, want a permission error", err)
	}
	calls := map[string]func() (Result, error){
		"remove":    func() (Result, error) { return denied.Remove(ThumbprintOf(own)) },
		"leftovers": denied.RemoveLeftovers,
	}
	for name, call := range calls {
		result, err := call()
		if !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s: %v, want a permission error", name, err)
		}
		checkSet(t, name+": removed", result.Removed)
		checkSet(t, name+": remaining", result.Remaining, own)
	}
	checkSet(t, "store", contentOf(t, store), own)
}

// The target could still be there when nobody can look, so the player gets its command.
func TestUnreadableStoreNamesTheTarget(t *testing.T) {
	missing := newPrivateStore(t)
	missing.name += "-missing"
	own := newOwnCA(t)
	if err := missing.Add(own); err == nil {
		t.Error("add: no error")
	}
	result, err := missing.Remove(ThumbprintOf(own))
	if err == nil {
		t.Error("remove: no error")
	}
	checkSet(t, "remaining", result.Remaining, own)
	if _, err := missing.RemoveLeftovers(); err == nil {
		t.Error("leftovers: no error")
	}
}

// The deletion fails, and then nobody can look: the player still gets each command.
func TestFailedDeletionIsNamedWithoutASecondLook(t *testing.T) {
	denied := newPrivateStore(t)
	first, second := newOwnCA(t), newOwnCA(t)
	put(t, denied, first)
	put(t, denied, second)
	denied.flags |= windows.CERT_STORE_READONLY_FLAG
	opened := 0
	result, err := removeAll(func(work func(windows.Handle) error) error {
		opened++
		if opened > 1 {
			return fs.ErrClosed
		}
		return denied.use(work)
	}, isOwnCA)
	if !errors.Is(err, ErrUnreadable) || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error = %v, want ErrUnreadable and a permission error", err)
	}
	checkSet(t, "removed", result.Removed)
	checkSet(t, "remaining", result.Remaining, first, second)
}

// failAfterFirst breaks the enumeration of a real store. An invalid handle is no
// alternative: Windows does not promise an error for it and can crash.
func failAfterFirst(store windows.Handle) enumeration {
	next := certificatesIn(store)
	return func(previous *windows.CertContext) (*windows.CertContext, error) {
		if previous == nil {
			return next(nil)
		}
		if err := windows.CertFreeCertificateContext(previous); err != nil {
			return nil, err
		}
		return nil, syscall.Errno(windows.E_INVALIDARG)
	}
}

func TestBrokenEnumerationIsAnError(t *testing.T) {
	store := openMemory(t)
	mustAdd(t, store, newOwnCA(t), newOwnCA(t))
	want := syscall.Errno(windows.E_INVALIDARG)
	if found, err := list(failAfterFirst(store), isOwnCA); !errors.Is(err, want) || len(found) != 1 {
		t.Errorf("list = %v, %v; want one CA and the error", found, err)
	}
	removed, failed, err := deleteMatching(failAfterFirst(store), isOwnCA)
	if !errors.Is(err, want) || len(removed) != 1 || len(failed) != 0 {
		t.Errorf("delete = %v, %v, %v; want one deleted CA and the error", removed, failed, err)
	}
}

// Another program can add the CA again between the deletion and the check.
func TestCAThatComesBackIsAnError(t *testing.T) {
	store := newPrivateStore(t)
	own := newOwnCA(t)
	put(t, store, own)
	looks := 0
	result, err := removeAll(store.use, func([]byte) bool {
		looks++
		return looks > 1 // the deletion does not see it, the check does
	})
	if !errors.Is(err, ErrStillPresent) {
		t.Errorf("error = %v, want ErrStillPresent", err)
	}
	checkSet(t, "remaining", result.Remaining, own)
}

// The check flag of a store does not see a context without a store, or a store that
// nobody closed. These two tests use a large CA and measure the memory of the process.
const (
	largeBytes = 1 << 19
	repeat     = 100
)

func newLargeCA(t *testing.T) []byte {
	t.Helper()
	return newCertificate(t, ownName(), ownName(),
		pkix.Extension{Id: []int{1, 2, 3, 4}, Value: make([]byte, largeBytes)})
}

func checkKeepsNoMemory(t *testing.T, work func()) {
	t.Helper()
	work()
	before := privateBytes(t)
	for range repeat {
		work()
	}
	if growth := privateBytes(t) - before; growth > largeBytes*repeat/4 {
		t.Errorf("%d calls keep %d bytes", repeat, growth)
	}
}

func TestAddFreesItsContext(t *testing.T) {
	store := openMemory(t)
	own := newLargeCA(t)
	checkKeepsNoMemory(t, func() { mustAdd(t, store, own) })
	checkContent(t, store, own)
}

func TestEachCallClosesTheStore(t *testing.T) {
	store := newPrivateStore(t)
	own := newLargeCA(t)
	put(t, store, own)
	absent := ThumbprintOf(nil)
	checkKeepsNoMemory(t, func() {
		if _, err := store.Remove(absent); err != nil {
			t.Fatal(err)
		}
	})
	checkSet(t, "store", contentOf(t, store), own)
}

func privateBytes(t *testing.T) int64 {
	t.Helper()
	// PROCESS_MEMORY_COUNTERS of psapi.h
	var counters struct {
		size, pageFaults           uint32
		peakWorkingSet, workingSet uintptr
		pools                      [4]uintptr
		pagefile, peakPagefile     uintptr
	}
	counters.size = uint32(unsafe.Sizeof(counters))
	result, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo").Call(
		uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&counters)), uintptr(counters.size))
	if result == 0 || counters.pagefile == 0 {
		t.Fatalf("read the memory of the process: %v", err)
	}
	return int64(counters.pagefile)
}
