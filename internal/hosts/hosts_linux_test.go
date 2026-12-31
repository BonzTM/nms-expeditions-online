package hosts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func statAt(t *testing.T, path string) syscall.Stat_t {
	t.Helper()
	var info syscall.Stat_t
	if err := syscall.Stat(path, &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func modeAt(t *testing.T, path string) uint32 {
	t.Helper()
	return statAt(t, path).Mode & modeBits
}

func chmod(t *testing.T, path string, mode uint32) {
	t.Helper()
	if err := syscall.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	if got := modeAt(t, path); got != mode {
		t.Fatalf("the test cannot set the mode %#o, it got %#o", mode, got)
	}
}

func TestDefaultPath(t *testing.T) {
	if path, err := DefaultPath(); err != nil || path != "/etc/hosts" {
		t.Errorf("path = %q, %v", path, err)
	}
}

func TestAC1ModeIsUnchanged(t *testing.T) {
	for _, mode := range []uint32{0o644, 0o664, 0o444, 0o640, 0o400, 0o4600, 0o2644, 0o1644} {
		file := newFile(t, user)
		chmod(t, file.path, mode)
		for _, action := range actions() {
			mustChange(t, action.run, file)
			if got := modeAt(t, file.path); got != mode {
				t.Errorf("mode after %s = %#o, want %#o", action.name, got, mode)
			}
		}
	}
}

// Another owner needs root. The test with the tag integration has it.
func TestAC1GroupIsUnchanged(t *testing.T) {
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	file := newFile(t, user)
	own := int(statAt(t, file.path).Gid)
	for _, group := range groups {
		if group == own || os.Chown(file.path, -1, group) != nil {
			continue
		}
		for _, action := range actions() {
			mustChange(t, action.run, file)
			if got := int(statAt(t, file.path).Gid); got != group {
				t.Errorf("group after %s = %d, want %d", action.name, got, group)
			}
		}
		return
	}
	t.Skip("the user has only one group; the test with the tag integration covers it")
}

func TestAC1ExtendedAttributesAreUnchanged(t *testing.T) {
	file := newFile(t, user)
	// The value of user.empty has no bytes.
	attributes := map[string]string{
		"user.nms_test": "keep\x00\xff",
		"user.empty":    "",
		accessACL:       aclFor1,
	}
	for name, value := range attributes {
		if err := syscall.Setxattr(file.path, name, []byte(value), 0); err != nil {
			t.Fatalf("the test needs a file system with extended attributes in TMPDIR: %s: %v", name, err)
		}
	}
	for _, action := range actions() {
		mustChange(t, action.run, file)
		for name, want := range attributes {
			buffer := make([]byte, 256)
			size, err := syscall.Getxattr(file.path, name, buffer)
			if err != nil || string(buffer[:size]) != want {
				t.Errorf("after %s: %s = %q, %v", action.name, name, buffer[:max(size, 0)], err)
			}
		}
	}
}

func TestAC1SymlinkStaysASymlink(t *testing.T) {
	folder := t.TempDir()
	target := filepath.Join(folder, "elsewhere", "real_hosts")
	if err := os.Mkdir(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, target, user)
	link := filepath.Join(folder, "hosts")
	if err := os.Symlink("elsewhere/real_hosts", link); err != nil {
		t.Fatal(err)
	}
	file := fileAt(link)
	for _, want := range []struct {
		action  action
		content string
	}{{actions()[0], user + block}, {actions()[1], user}} {
		must(t, want.action.run, file)
		if got, err := os.Readlink(link); err != nil || got != "elsewhere/real_hosts" {
			t.Fatalf("after %s: link = %q, %v", want.action.name, got, err)
		}
		if got := contentOf(t, target); got != want.content {
			t.Errorf("after %s: target = %q", want.action.name, got)
		}
		requireNamesIn(t, filepath.Dir(target), "real_hosts")
	}
}

// Name caches such as nscd compare the time of the file.
func TestAC1ChangeHasANewTime(t *testing.T) {
	file := newFile(t, user)
	old := time.Unix(1, 0)
	if err := os.Chtimes(file.path, old, old); err != nil {
		t.Fatal(err)
	}
	must(t, (*File).Install, file)
	if got := infoOf(t, file.path).ModTime(); time.Since(got) > time.Hour {
		t.Errorf("time = %v", got)
	}
}

func TestAC2Mode0600Becomes0644(t *testing.T) {
	runs := map[string]func(*File, context.Context) (Result, error){
		"install": (*File).Install, "uninstall": (*File).Uninstall,
		"MakeReadable": func(f *File, _ context.Context) (Result, error) { return Result{}, f.MakeReadable() },
	}
	for name, run := range runs {
		for _, content := range []string{user, user + block} {
			file := newFile(t, content)
			chmod(t, file.path, 0o600)
			must(t, run, file)
			if got := modeAt(t, file.path); got != 0o644 {
				t.Errorf("mode after %s = %#o", name, got)
			}
		}
	}
}

func TestAC2MakeReadableKeepsAnyOtherMode(t *testing.T) {
	for _, mode := range []uint32{0o664, 0o640, 0o400, 0o4600, 0o1600} {
		file := newFile(t, user)
		chmod(t, file.path, mode)
		if err := file.MakeReadable(); err != nil {
			t.Fatal(err)
		}
		if got := modeAt(t, file.path); got != mode {
			t.Errorf("mode = %#o, want %#o", got, mode)
		}
		requireText(t, file, user)
	}
}

func TestAC5MissingFileOnMakeReadable(t *testing.T) {
	requireProblem(t, fileAt(filepath.Join(t.TempDir(), "hosts")).MakeReadable(), ProblemMissing)
	requireProblem(t, fileAt(t.TempDir()).MakeReadable(), ProblemNotAFile)
}

func TestAC5SystemErrors(t *testing.T) {
	for errno, want := range map[syscall.Errno]Problem{
		syscall.EROFS: ProblemReadOnlyFilesystem, syscall.EBUSY: ProblemBusy, syscall.ETXTBSY: ProblemBusy,
		syscall.ENOSPC: ProblemDiskFull, syscall.EDQUOT: ProblemDiskFull,
		syscall.ENOENT: ProblemMissing, syscall.EPERM: ProblemPermission, syscall.EIO: ProblemOther,
	} {
		if got := problemOf(&fs.PathError{Op: "open", Err: errno}); got != want {
			t.Errorf("%v: problem = %d, want %d", errno, got, want)
		}
	}
}

func TestAC5FileInAFolderWithoutWriteAccess(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write everywhere")
	}
	file := newFile(t, user)
	folder := filepath.Dir(file.path)
	chmod(t, folder, 0o555)
	t.Cleanup(func() { chmod(t, folder, 0o755) }) // before TempDir removes it
	_, err := file.Install(t.Context())
	requireProblem(t, err, ProblemPermission)
	requireText(t, file, user)
}

// The integration tests prove EBUSY and EROFS on real mounts.
func TestMountErrors(t *testing.T) {
	for errno, want := range map[syscall.Errno]bool{
		syscall.EBUSY: true, syscall.EXDEV: true, syscall.EROFS: true, syscall.EPERM: false, syscall.ENOSPC: false,
	} {
		if got := isMountError(&os.LinkError{Op: "rename", Err: errno}); got != want {
			t.Errorf("%v: %t", errno, got)
		}
	}
}

// Without the check, the program would replace the device or wait for the pipe forever.
func TestDeviceAndPipeAreRefused(t *testing.T) {
	folder := t.TempDir()
	device, pipe := filepath.Join(folder, "device"), filepath.Join(folder, "pipe")
	if err := errors.Join(os.Symlink("/dev/null", device), syscall.Mkfifo(pipe, 0o600)); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{device, pipe} {
		file := fileAt(path)
		_, err := file.Install(t.Context())
		requireProblem(t, err, ProblemNotAFile)
		requireProblem(t, file.MakeReadable(), ProblemNotAFile)
	}
}

func TestLastStepSyncsTheFolder(t *testing.T) {
	file := newFile(t, user)
	if err := afterChange(t.Context(), file.path); err != nil {
		t.Error(err)
	}
	if err := afterChange(t.Context(), filepath.Join(t.TempDir(), "hosts")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error = %v", err)
	}
}

// aclFor1 gives the user 1 the rights rwx. All others have the rights of 0644.
const aclFor1 = "\x02\x00\x00\x00" + // version 2
	"\x01\x00\x06\x00\xff\xff\xff\xff" + // owner rw
	"\x02\x00\x07\x00\x01\x00\x00\x00" + // user 1 rwx
	"\x04\x00\x04\x00\xff\xff\xff\xff" + // group r
	"\x10\x00\x07\x00\xff\xff\xff\xff" + // mask rwx
	"\x20\x00\x04\x00\xff\xff\xff\xff" // others r

func hasACL(t *testing.T, path string) bool {
	t.Helper()
	_, err := syscall.Getxattr(path, accessACL, make([]byte, 256))
	if err != nil && !errors.Is(err, syscall.ENODATA) {
		t.Fatal(err)
	}
	return err == nil
}

// AC-1: a folder can have rules for new files. The hosts file had none of them.
func TestAC1DefaultACLOfTheFolderIsNotAdded(t *testing.T) {
	file := newFile(t, user)
	folder := filepath.Dir(file.path)
	if err := syscall.Setxattr(folder, "system.posix_acl_default", []byte(aclFor1), 0); err != nil {
		t.Fatalf("the test needs a file system with ACLs in TMPDIR: %v", err)
	}
	control := filepath.Join(t.TempDir(), "control")
	if err := syscall.Setxattr(filepath.Dir(control), "system.posix_acl_default", []byte(aclFor1), 0); err != nil {
		t.Fatal(err)
	}
	put(t, control, "")
	if !hasACL(t, control) || hasACL(t, file.path) {
		t.Fatal("the folder gives new files no ACL, so this test proves nothing")
	}
	mode := modeAt(t, file.path)
	for _, action := range actions() {
		mustChange(t, action.run, file)
		if hasACL(t, file.path) || modeAt(t, file.path) != mode {
			t.Errorf("after %s: ACL %t, mode %#o", action.name, hasACL(t, file.path), modeAt(t, file.path))
		}
	}
}

func TestAC5MessageHasNoRawErrors(t *testing.T) {
	joined := errors.Join(&fs.PathError{Op: "write", Path: "/x/.hosts_tmp_1", Err: syscall.EIO}, errors.New("second cause"))
	message := (&Error{Problem: problemOf(joined), Path: "/x/hosts", Err: joined}).Message()
	if strings.ContainsAny(message, "\n") || strings.Contains(message, "tmp") || strings.Contains(message, "second") ||
		!strings.Contains(message, "input/output error") {
		t.Error(message)
	}
}
