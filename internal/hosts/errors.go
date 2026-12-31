package hosts

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"syscall"

	"github.com/BonzTM/nms-expeditions-online/internal/core/hostsblock"
)

// Problem is the reason of an Error.
type Problem int

// The problems. A problem can also come after a finished change, for example when the
// mode cannot be repaired. Result.Changed tells. Only with ProblemNotRestored can the
// lines of the user be damaged.
const (
	// ProblemOther is a failure without a more exact name. Err has it.
	ProblemOther Problem = iota
	ProblemMissing
	ProblemPermission
	// ProblemWriteProtected is the read-only attribute of Windows. The program does not
	// remove it, because somebody set it on purpose.
	ProblemWriteProtected
	ProblemReadOnlyFilesystem
	ProblemBusy
	ProblemDiskFull
	// ProblemChanged means that another program wrote the file between read and write.
	ProblemChanged
	ProblemTooLarge
	// ProblemNotAFile is a folder or a device, also behind a link.
	ProblemNotAFile
	// ProblemDamaged means that the markers do not enclose exactly one block. Err is a
	// *hostsblock.MarkerError.
	ProblemDamaged
	// ProblemNotRestored means that a write failed and the original could not be put back.
	ProblemNotRestored
	// ProblemLeftover means that redirects are active after an uninstall. Error.Hosts
	// names them.
	ProblemLeftover
)

var (
	errWriteProtected = errors.New("the file has the read-only attribute")
	errChanged        = errors.New("another program changed the file")
	errTooLarge       = fmt.Errorf("the file has more than %d bytes", maxBytes)
	errNotAFile       = errors.New("not a regular file")
	errNotRestored    = errors.New("the original content could not be restored")
	errLeftover       = errors.New("redirects are still active")
)

// openInEditor names the rights, because the editor cannot save the file without them.
const openInEditor = "Open the file in a text editor that you start " + asAdministrator

// Error is the error of every function of this package, except for a path that Windows
// does not tell. Error returns the text for a log and Message the text for the player.
type Error struct {
	Problem Problem
	Path    string
	// Hosts has the redirected hosts of ProblemLeftover, in alphabetical order.
	Hosts []string
	Err   error
}

func (e *Error) Error() string { return "hosts file " + e.Path + ": " + e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

// Message says what happened and what the player can do.
func (e *Error) Message() string {
	switch e.Problem {
	case ProblemMissing:
		return fmt.Sprintf("The hosts file %s does not exist. Create an empty file with this name %s, then try again.", e.Path, asAdministrator)
	case ProblemPermission:
		return fmt.Sprintf("Permission denied for the hosts file %s. Start the program %s. "+
			"If you did, the file is write-protected or another program, such as an antivirus, blocks it.", e.Path, asAdministrator)
	case ProblemWriteProtected:
		return fmt.Sprintf("The hosts file %s is write-protected. Open its properties, clear \"Read-only\", then try again.", e.Path)
	case ProblemReadOnlyFilesystem:
		return fmt.Sprintf("The hosts file %s is on a read-only filesystem. Make it writable, then try again.", e.Path)
	case ProblemBusy:
		return fmt.Sprintf("The hosts file %s is busy. Close programs that use it, then try again.", e.Path)
	case ProblemDiskFull:
		return fmt.Sprintf("The disk with the hosts file %s is full. Free some space, then try again.", e.Path)
	case ProblemChanged:
		return fmt.Sprintf("Another program changed the hosts file %s at the same time. Try again.", e.Path)
	case ProblemTooLarge:
		return fmt.Sprintf("The hosts file %s is larger than %d MiB. Use a smaller file, then try again.", e.Path, maxBytes>>20)
	case ProblemNotAFile:
		return e.Path + " is not a normal file, so it was not changed. Put a hosts file there, then try again."
	case ProblemDamaged:
		return e.damagedMessage()
	case ProblemNotRestored:
		return fmt.Sprintf("Writing the hosts file %s failed, and its original content could not be restored. "+
			"%s and check that your own lines are complete.", e.Path, openInEditor)
	case ProblemLeftover:
		return fmt.Sprintf("These redirects are still active in %s: %s. %s and "+
			"remove only these names. Keep everything else, also on the same lines.", e.Path, strings.Join(e.Hosts, ", "), openInEditor)
	case ProblemOther:
	}
	// The whole error can have several lines and internal names. The first code is the cause.
	if cause, ok := errors.AsType[syscall.Errno](e.Err); ok {
		return fmt.Sprintf("Could not read or change the hosts file %s: %s. Try again.", e.Path, strings.TrimRight(cause.Error(), "."))
	}
	return fmt.Sprintf("Could not read or change the hosts file %s. Try again.", e.Path)
}

func (e *Error) damagedMessage() string {
	problem := e.Err.Error()
	if damage, ok := errors.AsType[*hostsblock.MarkerError](e.Err); ok {
		problem = damage.Problem
	}
	return fmt.Sprintf("The NMS block in %s is damaged: %s. Nothing was changed. %s. "+
		"Remove only the NMS-EXPEDITIONS-ONLINE markers and the merged-nms names after 127.0.0.1. "+
		"Keep everything else, also on the same lines. Then try again.", e.Path, problem, openInEditor)
}

// problemOf puts our own errors first, because they can wrap one of the system.
func problemOf(err error) Problem {
	if _, damaged := errors.AsType[*hostsblock.MarkerError](err); damaged {
		return ProblemDamaged
	}
	for _, known := range []struct {
		err     error
		problem Problem
	}{
		{errNotRestored, ProblemNotRestored},
		{errLeftover, ProblemLeftover},
		{errWriteProtected, ProblemWriteProtected},
		{errChanged, ProblemChanged},
		{errTooLarge, ProblemTooLarge},
		{errNotAFile, ProblemNotAFile},
		{fs.ErrNotExist, ProblemMissing},
		{fs.ErrPermission, ProblemPermission},
	} {
		if errors.Is(err, known.err) {
			return known.problem
		}
	}
	return systemProblem(err)
}
