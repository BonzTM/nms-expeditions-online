package hosts

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

// maxBytes is far above the largest block lists in use, which have some ten megabytes.
const maxBytes = 64 << 20

// State says what the program finds of itself in the hosts file.
type State int

// The states. StateUnknown is the zero value: the file cannot be read.
const (
	StateUnknown State = iota
	// StateAbsent means that no redirect is active.
	StateAbsent
	// StateInstalled means that all four redirects are active inside a valid block.
	StateInstalled
	// StateLeftover means that a redirect is active, but the block is absent or incomplete.
	StateLeftover
	// StateDamaged means that install and uninstall refuse the file. Redirects can be active.
	StateDamaged
)

// Status is the result of File.Status.
type Status struct {
	State State
	// Redirects has every redirected host in alphabetical order, in each state.
	Redirects []string
}

// Result says what a call did. It is also valid together with an error.
type Result struct {
	Changed bool
	// Warning is a step that failed after the change, such as the flush of the DNS
	// cache. The hosts file itself is correct.
	Warning error
}

// File is one hosts file. It has no state of its own, but it does not lock the file: two
// changes at the same time can end with ProblemChanged.
type File struct {
	path string
	// write replaces the content. The original is what the caller read before.
	write func(ctx context.Context, path string, original, content []byte) error
	// afterChange makes a finished change durable or visible.
	afterChange func(ctx context.Context, path string) error
}

// New returns the hosts file with this path. DefaultPath has the one of the system.
func New(path string) *File {
	return &File{path: path, write: writeFile, afterChange: afterChange}
}

// Status reads the file and changes nothing.
func (f *File) Status(ctx context.Context) (Status, error) {
	content, err := f.read(ctx)
	if err != nil {
		return Status{}, f.failure(err)
	}
	return statusOf(content), nil
}

func statusOf(content []byte) Status {
	status := Status{State: StateAbsent, Redirects: hostsblock.ActiveHosts(content)}
	if _, err := hostsblock.Remove(content); err != nil {
		status.State = StateDamaged
	} else if hostsblock.Complete(content) {
		status.State = StateInstalled
	} else if len(status.Redirects) > 0 {
		status.State = StateLeftover
	}
	return status
}

// Install adds the redirects, or renews an incomplete block. It also does what
// MakeReadable does.
func (f *File) Install(ctx context.Context) (Result, error) {
	result, err := f.change(ctx, func(content []byte) ([]byte, error) {
		return hostsblock.Add(content, systemNewline)
	})
	if err != nil {
		return result, err
	}
	return result, f.MakeReadable()
}

// Uninstall removes the block, does what MakeReadable does, and reads the file again. It
// gives ProblemLeftover if a redirect is still active, also one outside the block.
func (f *File) Uninstall(ctx context.Context) (Result, error) {
	result, err := f.change(ctx, hostsblock.Remove)
	if err != nil {
		return result, err
	}
	if err = f.MakeReadable(); err != nil {
		return result, err
	}
	content, err := f.read(ctx)
	if err != nil {
		return result, f.failure(err)
	}
	if hosts := hostsblock.ActiveHosts(content); len(hosts) > 0 {
		return result, &Error{Problem: ProblemLeftover, Path: f.path, Hosts: hosts, Err: errLeftover}
	}
	return result, nil
}

// MakeReadable gives a file with the mode 0600 the mode 0644 on Linux. The versions 1.1.1
// and 1.1.2 left it so, and other users then cannot look up names. Any other mode is the
// choice of the user. On Windows it does nothing.
func (f *File) MakeReadable() error {
	if err := repairMode(f.path); err != nil {
		return f.failure(err)
	}
	return nil
}

func (f *File) change(ctx context.Context, edit func([]byte) ([]byte, error)) (Result, error) {
	original, err := f.read(ctx)
	if err != nil {
		return Result{}, f.failure(err)
	}
	content, err := edit(original)
	if err != nil {
		return Result{}, f.failure(err)
	}
	if bytes.Equal(content, original) {
		return Result{}, nil
	}
	if len(content) > maxBytes {
		return Result{}, f.failure(errTooLarge) // the uninstall could not read it
	}
	if err := f.write(ctx, f.path, original, content); err != nil {
		return Result{}, f.failure(err)
	}
	// The change is done, so a cancellation must not skip its last step.
	return Result{Changed: true, Warning: f.afterChange(context.WithoutCancel(ctx), f.path)}, nil
}

func (f *File) read(ctx context.Context) (content []byte, err error) {
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	err = retryWhileBusy(ctx, func() error {
		content, err = readRegular(f.path)
		return err
	})
	return content, err
}

func (f *File) failure(err error) error {
	return &Error{Problem: problemOf(err), Path: f.path, Err: err}
}

// readRegular refuses a device before it opens it. A pipe would block, and a link to
// /dev/null would replace the device.
func readRegular(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %v", errNotAFile, info.Mode().Type())
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer closeAfterRead(file)
	return readAll(file)
}

// readAll reads from the start and leaves the position of the file as it is.
func readAll(file io.ReaderAt) ([]byte, error) {
	content, err := io.ReadAll(io.NewSectionReader(file, 0, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxBytes {
		return nil, errTooLarge
	}
	return content, nil
}

// closeAfterRead ignores the error: nothing was written that a close could lose.
func closeAfterRead(file *os.File) {
	_ = file.Close()
}
