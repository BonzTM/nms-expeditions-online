package hosts

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

// maxAttributeBytes is XATTR_LIST_MAX and XATTR_SIZE_MAX of the kernel, so no list and no
// value is larger.
const maxAttributeBytes = 64 << 10

// copyAttributes copies the extended attributes, such as the SELinux label and the ACL.
// A file system or a policy can refuse a single one. cp and 1.1.x ignore that too.
func copyAttributes(to, from *os.File) error {
	buffer := make([]byte, maxAttributeBytes)
	size, err := attributeCall(syscall.SYS_FLISTXATTR, from, nil, buffer)
	if err != nil {
		return ignoreRefusal("flistxattr", err)
	}
	names := strings.FieldsFunc(string(buffer[:size]), func(r rune) bool { return r == 0 })
	for _, name := range names {
		if err := copyAttribute(to, from, name, buffer); err != nil {
			return err
		}
	}
	return nil
}

func copyAttribute(to, from *os.File, name string, buffer []byte) error {
	terminated, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	size, err := attributeCall(syscall.SYS_FGETXATTR, from, terminated, buffer)
	if err != nil {
		return ignoreRefusal("fgetxattr", err)
	}
	_, err = attributeCall(syscall.SYS_FSETXATTR, to, terminated, buffer[:size])
	return ignoreRefusal("fsetxattr", err)
}

func ignoreRefusal(call string, err error) error {
	for _, refusal := range []error{syscall.EPERM, syscall.EACCES, syscall.EINVAL, syscall.ENODATA, syscall.ENOTSUP} {
		if errors.Is(err, refusal) {
			return nil
		}
	}
	return os.NewSyscallError(call, err)
}

// attributeCall does one of the three calls. The syscall package has them only with a
// path, and a path can be swapped. A list has no name.
func attributeCall(call uintptr, file *os.File, name *byte, value []byte) (int, error) {
	// An empty value has no first byte, and SliceData is valid for it.
	address, length := unsafe.Pointer(unsafe.SliceData(value)), uintptr(len(value))
	var size uintptr
	var errno syscall.Errno
	if name == nil {
		size, _, errno = syscall.Syscall(call, file.Fd(), uintptr(address), length)
	} else {
		size, _, errno = syscall.Syscall6(call, file.Fd(), uintptr(unsafe.Pointer(name)), uintptr(address), length, 0, 0)
	}
	if errno != 0 {
		return 0, errno
	}
	return int(size), nil
}
