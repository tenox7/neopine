//go:build !plan9

package cache

import "syscall"

// netErrnos are the system errors of a lost or refused connection.
var netErrnos = []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.ENETUNREACH,
	syscall.EHOSTUNREACH, syscall.ENETDOWN, syscall.ETIMEDOUT, syscall.EPIPE}
