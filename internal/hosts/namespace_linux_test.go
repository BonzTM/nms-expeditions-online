//go:build integration

// These tests need strace, unshare and newuidmap, and a range for the user in /etc/subuid.
// They fail without them, because a skipped test looks like a passed one:
//
//	go test -tags integration -count=1 -v ./internal/hosts
//
// They need no root. The mounts are in a private user and mount namespace, and no test
// uses the hosts file of the computer. Ubuntu 24.04 needs this setting first:
//
//	sudo sysctl kernel.apparmor_restrict_unprivileged_userns=0

package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
)

const (
	namespaceVariable = "NMS_TEST_NAMESPACE"
	installVariable   = "NMS_TEST_INSTALL"
	otherUser         = 1234
	otherGroup        = 5678
)

// TestMain lets strace see one install into the working directory and nothing of the
// test framework.
func TestMain(m *testing.M) {
	if os.Getenv(installVariable) == "" {
		os.Exit(m.Run())
	}
	result, err := New("hosts").Install(context.Background())
	fmt.Println(result, err)
	if err != nil || result.Warning != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

// The order of the system calls: content, owner, mode and fsync of the new file, then the
// rename, then the fsync of the folder. A test cannot cut the power.
func TestSystemCallsAreInTheSafeOrder(t *testing.T) {
	folder := t.TempDir()
	path, log := filepath.Join(folder, "hosts"), filepath.Join(t.TempDir(), "calls")
	put(t, path, user)
	command := exec.CommandContext(t.Context(), "strace", "-f", "-y", "-o", log,
		"-e", "trace=write,fchown,fchmod,fsync,rename,renameat,renameat2", os.Args[0])
	command.Env = append(os.Environ(), installVariable+"=1")
	command.Dir = folder
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	requireText(t, fileAt(path), user+block)
	var calls []string
	for line := range strings.Lines(contentOf(t, log)) {
		if strings.Contains(line, folder) {
			name, _, _ := strings.Cut(strings.Fields(line)[1], "(")
			calls = append(calls, name)
		}
	}
	if got := strings.Join(calls, " "); got != "write fchown fchmod fsync renameat fsync" {
		t.Errorf("system calls = %q\n%s", got, contentOf(t, log))
	}
}

func TestInNamespace(t *testing.T) {
	tests := []struct {
		name string
		run  func(*testing.T)
	}{
		{"owner", testOwner},
		{"mounted file", testMountedFile},
		{"mounted file in a read-only folder", testReadOnlyFolder},
		{"symlink to a mounted file", testLinkToMountedFile},
		{"read-only file system", testReadOnlyFileSystem},
		{"full disk", testFullDisk},
		{"mounted file on a full disk", testMountedFileOnAFullDisk},
	}
	if os.Getenv(namespaceVariable) != "" {
		for _, tt := range tests {
			t.Run(tt.name, tt.run)
		}
		return
	}
	command := exec.CommandContext(t.Context(), "unshare", "--user", "--map-root-user", "--map-auto",
		"--mount", "--propagation", "private", "--", os.Args[0], "-test.run=^TestInNamespace$", "-test.v")
	command.Env = append(os.Environ(), namespaceVariable+"=1")
	output, err := command.CombinedOutput()
	t.Logf("%s", output)
	if err != nil {
		t.Fatal(err)
	}
	passed := regexp.MustCompile(`(?m)^    --- PASS: TestInNamespace/`).FindAll(output, -1)
	if len(passed) != len(tests) {
		t.Errorf("%d of %d tests passed", len(passed), len(tests))
	}
}

func mount(t *testing.T, source, target, kind string, flags uintptr, data string) {
	t.Helper()
	if err := syscall.Mount(source, target, kind, flags, data); err != nil {
		t.Fatalf("mount %s: %v", target, err)
	}
	t.Cleanup(func() {
		if err := syscall.Unmount(target, 0); err != nil {
			t.Errorf("unmount %s: %v", target, err)
		}
	})
}

func readOnly(t *testing.T, target string) {
	t.Helper()
	if err := syscall.Mount("", target, "", syscall.MS_REMOUNT|syscall.MS_BIND|syscall.MS_RDONLY, ""); err != nil {
		t.Fatalf("remount %s: %v", target, err)
	}
}

// foreign gives the file to another user, with a mode that 1.1.x does not touch.
func foreign(t *testing.T, path string) {
	t.Helper()
	if err := os.Chown(path, otherUser, otherGroup); err != nil {
		t.Fatal(err)
	}
	chmod(t, path, 0o640)
}

func requireForeign(t *testing.T, path string) {
	t.Helper()
	info := statAt(t, path)
	if info.Uid != otherUser || info.Gid != otherGroup || info.Mode&modeBits != 0o640 {
		t.Errorf("owner %d:%d, mode %#o", info.Uid, info.Gid, info.Mode&modeBits)
	}
}

// mountedFile binds a file of another folder to the path of the hosts file. It first
// proves that a rename really fails.
func mountedFile(t *testing.T, folder, content string) (file *File, source string) {
	t.Helper()
	source = filepath.Join(t.TempDir(), "source")
	put(t, source, content)
	foreign(t, source)
	file = fileAt(filepath.Join(folder, "hosts"))
	put(t, file.path, "")
	mount(t, source, file.path, "", syscall.MS_BIND, "")
	control := filepath.Join(folder, "control")
	put(t, control, "")
	if err := os.Rename(control, file.path); !errors.Is(err, syscall.EBUSY) {
		t.Fatalf("the rename gives %v, want EBUSY", err)
	}
	if err := os.Remove(control); err != nil {
		t.Fatal(err)
	}
	return file, source
}

// installAndUninstall reads the result through the second path.
func installAndUninstall(t *testing.T, file *File, second string) {
	t.Helper()
	for _, step := range []struct {
		action  action
		content string
	}{{actions()[0], user + block}, {actions()[1], user}} {
		must(t, step.action.run, file)
		if got := contentOf(t, second); got != step.content {
			t.Errorf("content after %s = %q", step.action.name, got)
		}
		requireForeign(t, second)
	}
}

func testOwner(t *testing.T) {
	t.Helper()
	file := newFile(t, user)
	foreign(t, file.path)
	// An open file keeps its inode number. Without this, ext4 gives the number to the second new file.
	original, err := os.Open(file.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = original.Close() }()
	inode := statAt(t, file.path).Ino
	installAndUninstall(t, file, file.path)
	if statAt(t, file.path).Ino == inode {
		t.Error("the file was not replaced, so this test proves nothing about the copied owner")
	}
}

func testMountedFile(t *testing.T) {
	t.Helper()
	folder := t.TempDir()
	file, source := mountedFile(t, folder, user)
	installAndUninstall(t, file, source)
	requireNamesIn(t, folder, "hosts")
}

func testReadOnlyFolder(t *testing.T) {
	t.Helper()
	folder := t.TempDir()
	mount(t, folder, folder, "", syscall.MS_BIND, "")
	file, source := mountedFile(t, folder, user)
	readOnly(t, folder)
	if _, err := os.Create(filepath.Join(folder, "control")); !errors.Is(err, syscall.EROFS) {
		t.Fatalf("the folder gives %v, want EROFS", err)
	}
	installAndUninstall(t, file, source)
}

func testLinkToMountedFile(t *testing.T) {
	t.Helper()
	file, source := mountedFile(t, t.TempDir(), user)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(file.path, link); err != nil {
		t.Fatal(err)
	}
	installAndUninstall(t, fileAt(link), source)
	if got, err := os.Readlink(link); err != nil || got != file.path {
		t.Errorf("link = %q, %v", got, err)
	}
}

func testReadOnlyFileSystem(t *testing.T) {
	t.Helper()
	for _, action := range actions() {
		file := newFile(t, action.before)
		folder := filepath.Dir(file.path)
		mount(t, folder, folder, "", syscall.MS_BIND, "")
		readOnly(t, folder)
		_, err := action.run(file, t.Context())
		requireProblem(t, err, ProblemReadOnlyFilesystem)
		requireText(t, file, action.before)
	}
	file := newFile(t, user)
	chmod(t, file.path, brokenMode)
	folder := filepath.Dir(file.path)
	mount(t, folder, folder, "", syscall.MS_BIND, "")
	readOnly(t, folder)
	requireProblem(t, file.MakeReadable(), ProblemReadOnlyFilesystem)
}

// fullDisk has 4 pages, and the ballast takes all that the hosts file does not need.
func fullDisk(t *testing.T, content string) (folder, path string) {
	t.Helper()
	folder = t.TempDir()
	mount(t, "tmpfs", folder, "tmpfs", 0, "size=16k")
	path = filepath.Join(folder, "hosts")
	put(t, path, content)
	foreign(t, path)
	ballast := bytes.Repeat([]byte("x"), 16<<10)
	if err := os.WriteFile(filepath.Join(folder, "ballast"), ballast, 0o600); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("the disk is not full: %v", err)
	}
	return folder, path
}

func testFullDisk(t *testing.T) {
	t.Helper()
	folder, path := fullDisk(t, user)
	_, err := fileAt(path).Install(t.Context())
	requireProblem(t, err, ProblemDiskFull)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("error = %v", err)
	}
	requireText(t, fileAt(path), user)
	requireForeign(t, path)
	requireNamesIn(t, folder, "ballast", "hosts")
}

// The file ends 10 bytes before the end of its page, so the kernel writes a part of the
// block and then fails.
func testMountedFileOnAFullDisk(t *testing.T) {
	t.Helper()
	content := strings.Repeat("#", os.Getpagesize()-11) + "\n"
	_, source := fullDisk(t, content)
	folder := t.TempDir()
	file := fileAt(filepath.Join(folder, "hosts"))
	put(t, file.path, "")
	mount(t, source, file.path, "", syscall.MS_BIND, "")
	_, err := file.Install(t.Context())
	requireProblem(t, err, ProblemDiskFull)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("error = %v", err)
	}
	if contentOf(t, source) != content {
		t.Error("the original content is not back")
	}
	requireForeign(t, source)
	requireNamesIn(t, folder, "hosts")
}
