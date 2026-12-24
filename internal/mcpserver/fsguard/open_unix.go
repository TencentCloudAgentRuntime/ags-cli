//go:build unix

package fsguard

import "syscall"

const nonblock = syscall.O_NONBLOCK
