//go:build linux

package fsutil

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// renameat2 renames source to dest and fails with EEXIST if dest exists. Many
// network file systems and old kernels do not support that.
func renameat2(source, dest string) error {
	for {
		err := unix.Renameat2(unix.AT_FDCWD, source, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE)
		if err != syscall.EINTR {
			return err
		}
	}
}
