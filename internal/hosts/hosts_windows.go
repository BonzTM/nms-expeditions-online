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

// DefaultPath returns the hosts file of the system.
func DefaultPath() (string, error) { return systemPath(`drivers\etc\hosts`) }

// systemPath gets the folder from Windows and not from the environment, which the caller
// of the program can change.
func systemPath(name string) (string, error) {
	folder, err := windows.GetSystemDirectory()
	if err != nil {
		return "", fmt.Errorf("find the system folder: %w", err)
	}
	return filepath.Join(folder, name), nil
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
	return retryWhileBusy(ctx, func() error {
		file, err := openForRewrite(path)
		if err != nil {
			return err
		}
		return errors.Join(rewrite(file, original, content), file.Close())
	})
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
// DnsFlushResolverCache, but Microsoft does not document it.
func afterChange(ctx context.Context, _ string) error {
	program, err := systemPath("ipconfig.exe")
	if err != nil {
		return err
	}
	return unlessOff(run(ctx, flushTimeout, program, "/flushdns"), "Dnscache")
}

// unlessOff drops the error when the service is off. Without the DNS client service,
// there is no cache.
func unlessOff(err error, service string) error {
	if err != nil && isOff(serviceState(service)) {
		return nil
	}
	return err
}

// run kills the program when the time is over.
func run(ctx context.Context, limit time.Duration, program string, arguments ...string) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	err := exec.CommandContext(ctx, program, arguments...).Run() //nolint:gosec // the callers have constants only
	if err != nil {
		return fmt.Errorf("run %s: %w", filepath.Base(program), errors.Join(ctx.Err(), err))
	}
	return nil
}

func isOff(state uint32, err error) bool {
	return errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) || err == nil && state == windows.SERVICE_STOPPED
}

func serviceState(service string) (state uint32, err error) {
	name, err := windows.UTF16PtrFromString(service)
	if err != nil {
		return 0, err
	}
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, fmt.Errorf("open the service manager: %w", err)
	}
	defer func() { err = errors.Join(err, windows.CloseServiceHandle(manager)) }()
	handle, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, fmt.Errorf("open the service %s: %w", service, err)
	}
	defer func() { err = errors.Join(err, windows.CloseServiceHandle(handle)) }()
	var status windows.SERVICE_STATUS
	err = windows.QueryServiceStatus(handle, &status)
	return status.CurrentState, err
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

// isBusy also knows a mapped file, which can be written but not cut. A file that could not
// be restored is not busy: another attempt would take the damage for the original.
func isBusy(err error) bool {
	return !errors.Is(err, errNotRestored) && (errors.Is(err, windows.ERROR_SHARING_VIOLATION) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_USER_MAPPED_FILE))
}

func systemProblem(err error) Problem {
	switch {
	case isBusy(err):
		return ProblemBusy
	case errors.Is(err, windows.ERROR_DISK_FULL), errors.Is(err, windows.ERROR_HANDLE_DISK_FULL):
		return ProblemDiskFull
	case errors.Is(err, windows.ERROR_WRITE_PROTECT):
		return ProblemReadOnlyFilesystem
	}
	return ProblemOther
}
