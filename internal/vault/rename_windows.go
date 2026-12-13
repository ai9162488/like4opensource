package vault

import (
	"errors"
	"syscall"
)

// Windows error codes of a file that someone else holds open.
const (
	errAccessDenied     syscall.Errno = 5
	errSharingViolation syscall.Errno = 32
	errLockViolation    syscall.Errno = 33
)

// renameBusy reports errors that go away once the other holder lets go.
func renameBusy(err error) bool {
	var en syscall.Errno
	if !errors.As(err, &en) {
		return false
	}
	return en == errAccessDenied || en == errSharingViolation || en == errLockViolation
}
