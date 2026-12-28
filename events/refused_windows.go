//go:build windows

package events

import "syscall"

// refusedErrno is WSAECONNREFUSED. Windows reports a refused connection with this code, not with
// syscall.ECONNREFUSED.
const refusedErrno = syscall.Errno(10061)
