//go:build !windows

package events

import "syscall"

// refusedErrno is 0 here: on this platform syscall.ECONNREFUSED covers a refused connection.
const refusedErrno = syscall.Errno(0)
