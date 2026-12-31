package hosts

import (
	"context"
	"errors"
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

// It clears the DNS cache of the computer, which Windows fills again.
func TestDNSCacheIsCleared(t *testing.T) {
	t.Setenv("SystemRoot", `X:\planted`)
	if err := afterChange(t.Context(), ""); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := afterChange(ctx, ""); err == nil {
		t.Error("a canceled command gives no error")
	}
}
