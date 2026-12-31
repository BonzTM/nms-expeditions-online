package hosts

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

func TestDefaultPath(t *testing.T) {
	t.Setenv("SystemRoot", `X:\planted`)
	path, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) || !strings.HasSuffix(strings.ToLower(path), `\windows\system32\drivers\etc\hosts`) {
		t.Errorf("path = %s", path)
	}
}

// Windows itself fills the list, so nobody can write a wrong expectation.
func securityOf(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
}

// protect gives the file a DACL that differs from the one of its folder, and the group
// Administrators as the owner. Both survive only if the program keeps them.
func protect(t *testing.T, path string) {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;0x1200a9;;;BU)(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatal(err)
	}
	err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)
	if err != nil {
		t.Fatalf("set owner and DACL; the test needs administrator rights: %v", err)
	}
}

func identityOf(t *testing.T, path string) [3]uint32 {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, 0, 7, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }() //nolint:errcheck // the handle only reads
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		t.Fatal(err)
	}
	return [3]uint32{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}
}

func TestAC1OwnerAndDACLAreUnchanged(t *testing.T) {
	file := newFile(t, user)
	inherited := securityOf(t, file.path)
	protect(t, file.path)
	want, identity := securityOf(t, file.path), identityOf(t, file.path)
	if want == inherited {
		t.Fatalf("the test did not change owner and DACL: %s", want)
	}
	for _, action := range actions() {
		mustChange(t, action.run, file)
		if got := securityOf(t, file.path); got != want {
			t.Errorf("security after %s = %s\nwant %s", action.name, got, want)
		}
		if identityOf(t, file.path) != identity {
			t.Errorf("%s replaced the file", action.name)
		}
	}
	// Control: a new file with this name has other rights, and securityOf sees it.
	temp := filepath.Join(filepath.Dir(file.path), "temp")
	put(t, temp, user)
	if err := os.Rename(temp, file.path); err != nil {
		t.Fatal(err)
	}
	if securityOf(t, file.path) == want {
		t.Error("a replaced file has the same rights, so this test proves nothing")
	}
}

func TestAC1AttributesAndStreamsAreUnchanged(t *testing.T) {
	file := newFile(t, user)
	put(t, file.path+":nms_test", "keep")
	name, err := windows.UTF16PtrFromString(file.path)
	if err != nil {
		t.Fatal(err)
	}
	const attributes = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_ARCHIVE
	if err := windows.SetFileAttributes(name, attributes); err != nil {
		t.Fatal(err)
	}
	for _, action := range actions() {
		mustChange(t, action.run, file)
		if got, err := windows.GetFileAttributes(name); err != nil || got != attributes {
			t.Errorf("attributes after %s = %#x, %v", action.name, got, err)
		}
		if got := contentOf(t, file.path+":nms_test"); got != "keep" {
			t.Errorf("stream after %s = %q", action.name, got)
		}
	}
}

func TestAC5ReadOnlyAttributeStaysAndIsNamed(t *testing.T) {
	for _, action := range actions() {
		file := newFile(t, action.before)
		if err := os.Chmod(file.path, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(file.path, 0o644) }) //nolint:errcheck // only for the removal of TempDir
		_, err := action.run(file, t.Context())
		message := requireProblem(t, err, ProblemWriteProtected)
		if !strings.Contains(message, "Read-only") {
			t.Errorf("message: %s", message)
		}
		requireText(t, file, action.before)
		if !isWriteProtected(file.path) {
			t.Error("the attribute is gone")
		}
	}
}

// hold opens the file like another program and returns the function that closes it.
func hold(t *testing.T, path string, access, share uint32) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := windows.CloseHandle(handle); err != nil {
			t.Error(err)
		}
	}
}

func TestAC5FileThatAnotherProgramHolds(t *testing.T) {
	for name, share := range map[string]uint32{"no sharing": 0, "only reading": windows.FILE_SHARE_READ} {
		for _, action := range actions() {
			t.Run(name+"/"+action.name, func(t *testing.T) {
				file := newFile(t, action.before)
				release := hold(t, file.path, windows.GENERIC_READ, share)
				start := time.Now()
				_, err := action.run(file, t.Context())
				release()
				requireProblem(t, err, ProblemBusy)
				if waited := time.Since(start); waited < time.Second || waited > 10*time.Second {
					t.Errorf("waited %v", waited)
				}
				requireText(t, file, action.before)
				must(t, action.run, file) // control: only the other program was in the way
			})
		}
	}
}

func TestAC5ShortBlockIsWaitedFor(t *testing.T) {
	file := newFile(t, user)
	release := hold(t, file.path, windows.GENERIC_READ, 0)
	done := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { defer close(done); release() })
	must(t, (*File).Install, file)
	<-done
	requireText(t, file, user+block)
}

// A reader that shares everything, such as the DNS client, does not disturb. While the
// program writes, others can read and cannot write.
func TestSharingDuringTheWrite(t *testing.T) {
	file := newFile(t, user)
	release := hold(t, file.path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	must(t, (*File).Install, file)
	release()
	open, err := openForRewrite(file.path)
	if err != nil {
		t.Fatal(err)
	}
	requireText(t, file, user+block)
	if err := os.WriteFile(file.path, nil, 0o644); !isBusy(err) {
		t.Errorf("another writer gets %v", err)
	}
	if err := open.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file.path, nil, 0o644); err != nil {
		t.Errorf("after the close: %v", err)
	}
}

func TestAC2MakeReadableDoesNothing(t *testing.T) {
	file := newFile(t, user)
	before := securityOf(t, file.path)
	if err := file.MakeReadable(); err != nil || securityOf(t, file.path) != before {
		t.Errorf("error = %v", err)
	}
}

func TestRetryIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start, attempts := time.Now(), 0
		err := retryWhileBusy(t.Context(), func() error { attempts++; return windows.ERROR_SHARING_VIOLATION })
		if !isBusy(err) || attempts != 6 || time.Since(start) != 1550*time.Millisecond {
			t.Errorf("%d attempts in %v: %v", attempts, time.Since(start), err)
		}
		attempts = 0
		err = retryWhileBusy(t.Context(), func() error { attempts++; return windows.ERROR_ACCESS_DENIED })
		if attempts != 1 || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Errorf("%d attempts for another error: %v", attempts, err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
		defer cancel()
		start = time.Now()
		err = retryWhileBusy(ctx, func() error { return windows.ERROR_LOCK_VIOLATION })
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 60*time.Millisecond {
			t.Errorf("canceled after %v: %v", time.Since(start), err)
		}
	})
}

// mapFile maps the file like a scanner and returns the function that ends it. The file
// handle is closed, so only the mapping is in the way.
func mapFile(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := windows.CreateFile(name, windows.GENERIC_READ, 7, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := windows.CreateFileMapping(file, nil, windows.PAGE_READONLY, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := windows.MapViewOfFile(mapping, windows.FILE_MAP_READ, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, handle := range []windows.Handle{mapping, file} {
		if err := windows.CloseHandle(handle); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		if err := windows.UnmapViewOfFile(view); err != nil {
			t.Error(err)
		}
	}
}

func TestAC5MappedFileIsBusy(t *testing.T) {
	content := user + block + after
	file := newFile(t, content)
	unmap := mapFile(t, file.path)
	start := time.Now()
	_, err := file.Uninstall(t.Context())
	waited := time.Since(start)
	unmap()
	requireProblem(t, err, ProblemBusy)
	if waited < time.Second || waited > 10*time.Second {
		t.Errorf("waited %v", waited)
	}
	requireText(t, file, content)
}

func TestAC5ShortMappingIsWaitedFor(t *testing.T) {
	file := newFile(t, user+block+after)
	unmap := mapFile(t, file.path)
	done := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { defer close(done); unmap() })
	must(t, (*File).Uninstall, file)
	<-done
	requireText(t, file, user+after)
}

func TestDamagedFileIsNotRetried(t *testing.T) {
	attempts := 0
	damaged := fmt.Errorf("%w: %w", errNotRestored, windows.ERROR_USER_MAPPED_FILE)
	err := retryWhileBusy(t.Context(), func() error { attempts++; return damaged })
	if attempts != 1 || problemOf(err) != ProblemNotRestored {
		t.Errorf("%d attempts: %v", attempts, err)
	}
}

func TestAC5SystemErrors(t *testing.T) {
	for errno, want := range map[error]Problem{
		windows.ERROR_DISK_FULL: ProblemDiskFull, windows.ERROR_HANDLE_DISK_FULL: ProblemDiskFull,
		windows.ERROR_WRITE_PROTECT: ProblemReadOnlyFilesystem, windows.ERROR_USER_MAPPED_FILE: ProblemBusy,
		windows.ERROR_ACCESS_DENIED: ProblemPermission, windows.ERROR_CRC: ProblemOther,
	} {
		if got := problemOf(&os.PathError{Op: "write", Err: errno}); got != want {
			t.Errorf("%v: problem = %d, want %d", errno, got, want)
		}
	}
}

const hangVariable = "NMS_TEST_HANG"

// TestMain is also the program that never ends.
func TestMain(m *testing.M) {
	if os.Getenv(hangVariable) != "" {
		time.Sleep(time.Minute)
	}
	os.Exit(m.Run())
}

func TestHangingProgramIsKilled(t *testing.T) {
	t.Setenv(hangVariable, "1")
	start := time.Now()
	err := run(t.Context(), 500*time.Millisecond, os.Args[0], "-test.run=^$")
	if waited := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || waited < 500*time.Millisecond || waited > 10*time.Second {
		t.Errorf("after %v: %v", waited, err)
	}
}

// It clears the DNS cache of the computer, which Windows fills again. Wine fails here,
// because its ipconfig does not know /flushdns.
func TestDNSCacheIsCleared(t *testing.T) {
	program, err := systemPath("ipconfig.exe")
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), flushTimeout, program, "/flushdns"); err != nil {
		t.Error(err)
	}
	if err := afterChange(t.Context(), ""); err != nil {
		t.Error(err)
	}
}

func TestErrorIsKeptUnlessTheServiceIsOff(t *testing.T) {
	failed := errors.New("failed")
	if err := unlessOff(failed, "RpcSs"); !errors.Is(err, failed) {
		t.Errorf("the service runs: %v", err)
	}
	if err := unlessOff(failed, "nms-no-such-service"); err != nil {
		t.Errorf("the service is missing: %v", err)
	}
}

func TestServiceThatIsOff(t *testing.T) {
	if state, err := serviceState("RpcSs"); err != nil || state != windows.SERVICE_RUNNING || isOff(state, err) {
		t.Errorf("RpcSs: state %d, %v", state, err)
	}
	if state, err := serviceState("nms-no-such-service"); !isOff(state, err) {
		t.Errorf("a missing service: state %d, %v", state, err)
	}
	if !isOff(windows.SERVICE_STOPPED, nil) || isOff(windows.SERVICE_STOPPED, windows.ERROR_ACCESS_DENIED) {
		t.Error("a stopped service is off, and an unknown state is not")
	}
}
