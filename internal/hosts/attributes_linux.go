package hosts

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// maxAttributeBytes is XATTR_LIST_MAX and XATTR_SIZE_MAX of the kernel, so no list and no
// value is larger.
const maxAttributeBytes = 64 << 10

const accessACL = "system.posix_acl_access"

// copyAttributes copies the extended attributes, such as the SELinux label and the ACL.
// A file system or a policy can refuse a single one. cp and 1.1.x ignore that too.
func copyAttributes(to, from *os.File) error {
	target, source := descriptorPath(to), descriptorPath(from)
	// The new file can have an ACL from the folder, with rights that the old one never gave.
	err := syscall.Removexattr(target, accessACL)
	if err != nil && !errors.Is(err, syscall.ENODATA) && !errors.Is(err, syscall.ENOTSUP) {
		return os.NewSyscallError("removexattr", err)
	}
	buffer := make([]byte, maxAttributeBytes)
	size, err := syscall.Listxattr(source, buffer)
	if err != nil {
		return ignoreRefusal("listxattr", err)
	}
	for name := range strings.SplitSeq(string(buffer[:size]), "\x00") {
		if name == "" {
			continue // the end of the list
		}
		if size, err = syscall.Getxattr(source, name, buffer); err == nil {
			err = syscall.Setxattr(target, name, buffer[:size], 0)
		}
		if err = ignoreRefusal("copy "+name, err); err != nil {
			return err
		}
	}
	return nil
}

// descriptorPath names the open file itself, so nobody can swap it. The syscall package
// has these calls only with a path.
func descriptorPath(file *os.File) string {
	return "/proc/self/fd/" + strconv.Itoa(int(file.Fd()))
}

func ignoreRefusal(call string, err error) error {
	for _, refusal := range []error{syscall.EPERM, syscall.EACCES, syscall.EINVAL, syscall.ENODATA, syscall.ENOTSUP} {
		if errors.Is(err, refusal) {
			return nil
		}
	}
	return os.NewSyscallError(call, err)
}
