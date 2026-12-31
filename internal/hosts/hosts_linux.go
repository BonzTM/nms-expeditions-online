package hosts

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

const (
	systemNewline   = hostsblock.LF
	asAdministrator = "with sudo"

	// brokenMode is the mode that 1.1.1 and 1.1.2 leave.
	brokenMode = 0o600
	usualMode  = 0o644
	// modeBits are the bits that chmod sets, with setuid, setgid and sticky.
	modeBits = 0o7777
)

// DefaultPath returns the hosts file of the system.
func DefaultPath() (string, error) { return "/etc/hosts", nil }

// repairMode uses one descriptor, so the file that it checks is the file that it changes.
func repairMode(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errNotAFile
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer closeAfterRead(file)
	current, err := statOf(file)
	if err != nil {
		return err
	}
	if current.Mode&modeBits != brokenMode {
		return nil
	}
	return file.Chmod(usualMode)
}

// replacer has the two steps that fail when the hosts file is a mount of its own.
type replacer struct {
	createTemp func(dir, pattern string) (*os.File, error)
	rename     func(from, to string) error
}

func writeFile(ctx context.Context, path string, original, content []byte) error {
	return replacer{createTemp: os.CreateTemp, rename: os.Rename}.write(ctx, path, original, content)
}

// write replaces the target of a symlink, so the link stays. A container mounts the hosts
// file itself. Such a file can be written, but not replaced.
func (r replacer) write(_ context.Context, path string, original, content []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	err = r.replace(target, original, content)
	if isMountError(err) {
		return rewritePath(target, original, content)
	}
	return err
}

func isMountError(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EROFS)
}

// replace writes a temporary file in the same folder and renames it. So a reader and a
// crash see either the old or the new content.
func (r replacer) replace(target string, original, content []byte) (err error) {
	source, err := os.Open(target)
	if err != nil {
		return err
	}
	defer closeAfterRead(source)
	if err = requireContent(source, original); err != nil {
		return err
	}
	temp, err := r.createTemp(filepath.Dir(target), ".hosts_tmp_*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, removeTemp(temp.Name()))
		}
	}()
	if err = errors.Join(fill(temp, source, content), temp.Close()); err != nil {
		return err
	}
	return r.rename(temp.Name(), target)
}

// fill sets everything through the descriptor, so a swapped name cannot redirect it. The
// order matters: a new owner clears the setuid bit and capabilities.
func fill(temp, source *os.File, content []byte) error {
	info, err := statOf(source)
	if err != nil {
		return err
	}
	if _, err := temp.Write(content); err != nil {
		return err
	}
	if err := temp.Chown(int(info.Uid), int(info.Gid)); err != nil {
		return err
	}
	if err := copyAttributes(temp, source); err != nil {
		return err
	}
	// os.File.Chmod has its own names for the high bits, so pass the raw ones.
	if err := syscall.Fchmod(int(temp.Fd()), info.Mode&modeBits); err != nil {
		return os.NewSyscallError("fchmod", err)
	}
	return temp.Sync()
}

func statOf(file *os.File) (syscall.Stat_t, error) {
	var info syscall.Stat_t
	err := syscall.Fstat(int(file.Fd()), &info)
	return info, os.NewSyscallError("fstat", err)
}

func removeTemp(name string) error {
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func rewritePath(path string, original, content []byte) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return errors.Join(rewrite(file, original, content), file.Close())
}

// afterChange writes the folder to the disk, so the rename survives a power loss. Without
// it, the disk has the old or the new file, and both are complete.
func afterChange(_ context.Context, path string) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	folder, err := os.Open(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer closeAfterRead(folder)
	return folder.Sync()
}

// retryWhileBusy does not retry: Linux has no sharing violation.
func retryWhileBusy(_ context.Context, attempt func() error) error { return attempt() }

func systemProblem(err error) Problem {
	switch {
	case errors.Is(err, syscall.EROFS):
		return ProblemReadOnlyFilesystem
	case errors.Is(err, syscall.EBUSY), errors.Is(err, syscall.ETXTBSY):
		return ProblemBusy
	}
	return ProblemOther
}
