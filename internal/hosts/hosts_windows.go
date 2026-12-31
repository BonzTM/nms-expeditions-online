package hosts

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

const (
	systemNewline   = hostsblock.CRLF
	asAdministrator = "as administrator"

	// An antivirus holds a file for a moment after each change. The waits double from
	// firstWait, so all attempts together wait 1.55 seconds.
	busyRetries = 5
	firstWait   = 50 * time.Millisecond

	flushTimeout = 10 * time.Second
)

// DefaultPath returns the hosts file of the system. The folder comes from Windows and not
// from the environment, which the caller of the program can change.
func DefaultPath() (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", fmt.Errorf("find the system folder: %w", err)
	}
	return filepath.Join(system, "drivers", "etc", "hosts"), nil
}

// repairMode does nothing: 1.1.x did not change the access rights on Windows.
func repairMode(string) error { return nil }

// writeFile writes into the existing file. A new file with its name would need the
// owner, the DACL, the streams and the attributes of the old one. Usually SYSTEM owns the
// hosts file, and only a caller with SeRestorePrivilege can give a file to SYSTEM.
// Microsoft promises for neither MoveFileEx nor ReplaceFile that a crash leaves the old or
// the new file, and lists errors of ReplaceFile after which the name does not exist:
// https://learn.microsoft.com/windows/win32/api/winbase/nf-winbase-replacefilew
//
// The price: a power loss during the write can leave a part of the block. See rewrite.
func writeFile(ctx context.Context, path string, original, content []byte) error {
	var file *os.File
	err := retryWhileBusy(ctx, func() (err error) {
		file, err = openForRewrite(path)
		return err
	})
	if err != nil {
		return err
	}
	return errors.Join(rewrite(file, original, content), file.Close())
}

// openForRewrite lets others read, but not write or delete, until the file is closed. It
// follows a symlink and never creates a file.
func openForRewrite(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) && isWriteProtected(path) {
			err = fmt.Errorf("%w: %w", errWriteProtected, err)
		}
		return nil, &fs.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func isWriteProtected(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().Perm()&0o200 == 0
}

// afterChange clears the DNS cache. ipconfig is the documented way. dnsapi.dll exports
// DnsFlushResolverCache, but Microsoft does not document it. The command fails when the
// DNS client service is off, and then there is no cache.
func afterChange(ctx context.Context, _ string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("clear the DNS cache: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, flushTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, filepath.Join(system, "ipconfig.exe"), "/flushdns") //nolint:gosec // Windows names the folder, and the rest is constant
	command.WaitDelay = time.Second
	if err := command.Run(); err != nil {
		return fmt.Errorf("clear the DNS cache: %w", err)
	}
	return nil
}

// retryWhileBusy tries again as long as another program holds the file.
func retryWhileBusy(ctx context.Context, attempt func() error) error {
	wait := firstWait
	for range busyRetries {
		err := attempt()
		if !isBusy(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(ctx.Err(), err)
		case <-time.After(wait):
		}
		wait *= 2
	}
	return attempt()
}

func isBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func systemProblem(err error) Problem {
	switch {
	case isBusy(err):
		return ProblemBusy
	case errors.Is(err, windows.ERROR_WRITE_PROTECT):
		return ProblemReadOnlyFilesystem
	}
	return ProblemOther
}
