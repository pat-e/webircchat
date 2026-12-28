//go:build !linux

package fsutil

import "syscall"

func renameat2(source, dest string) error { return syscall.ENOSYS }
