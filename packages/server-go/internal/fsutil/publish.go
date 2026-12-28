// Package fsutil moves finished downloads into place without overwriting files.
package fsutil

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// tempPrefix marks unfinished copies in the download directory. run tells the
// copies of this process from those that a crash left behind.
const tempPrefix = ".webircchat-tmp-"

var run = rand.Text()[:10]

// Tests replace these to act like a network share.
var (
	renameNoReplace = renameat2
	symlink         = os.Symlink
)

// Publish moves a file or directory to dir/name and returns the new path. If
// the name is taken it uses "name (1).ext". Two downloads finishing together
// cannot replace each other. Across devices it copies the source under a hidden
// name first, so that the final name only ever holds the complete result. A
// failure leaves the source in place.
func Publish(ctx context.Context, source, dir, name string) (string, error) {
	return publish(ctx, source, dir, dir, name)
}

// publish keeps unfinished copies in stage, which is dir or a parent of it.
func publish(ctx context.Context, source, stage, dir, name string) (string, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return "", err
	}
	stem, ext := name, ""
	if !info.IsDir() {
		if ext = filepath.Ext(name); ext == name {
			ext = ""
		}
		stem = strings.TrimSuffix(name, ext)
	}
	var dest string
	err = deliver(ctx, source, stage, dir, func(from string) error {
		dest = filepath.Join(dir, name)
		for i := 1; ; i++ {
			if err := rename(from, dest); !errors.Is(err, fs.ErrExist) {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			dest = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		}
	})
	if err != nil {
		return "", err
	}
	return dest, nil
}

// deliver passes source to place, which renames it. If that needs another
// device, place gets a complete copy instead and the source is removed.
func deliver(ctx context.Context, source, stage, dir string, place func(from string) error) error {
	err := place(source)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	err = deliverCopy(ctx, source, stage, place)
	if stage != dir && errors.Is(err, syscall.EXDEV) {
		// A folder inside the download directory can be a mount of its own.
		err = deliverCopy(ctx, source, dir, place)
	}
	if err != nil {
		return err
	}
	if err = RemoveAll(source); err != nil {
		slog.Warn("Cannot remove the source of a finished move", "path", source, "error", err)
	}
	return nil
}

func deliverCopy(ctx context.Context, source, stage string, place func(from string) error) error {
	temp := filepath.Join(stage, tempPrefix+run+"-"+rand.Text()[:10])
	err := copyTree(ctx, source, temp)
	if err == nil {
		err = place(temp)
	}
	if err != nil {
		return errors.Join(err, RemoveAll(temp))
	}
	return nil
}

// fallback serializes renames that have to check for an existing file first.
var fallback sync.Mutex

// rename moves source to dest but never replaces anything. It does not reserve
// the name with an empty file, because SMB shares can refuse to rename over it
// and leave it behind.
func rename(source, dest string) error {
	err := renameNoReplace(source, dest)
	if errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EOPNOTSUPP) {
		fallback.Lock()
		defer fallback.Unlock()
		if _, err = os.Lstat(dest); errors.Is(err, fs.ErrNotExist) {
			return os.Rename(source, dest)
		} else if err != nil {
			return err
		}
		err = syscall.EEXIST
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: source, New: dest, Err: err}
	}
	return nil
}

// RemoveStale deletes the unfinished copies that a crash left in dir. Copies
// that this process is making are safe.
func RemoveStale(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("Cannot look for unfinished copies", "error", err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), tempPrefix) || strings.HasPrefix(e.Name(), tempPrefix+run) {
			continue
		}
		if err := RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			slog.Warn("Cannot remove unfinished copy", "error", err)
		}
	}
}

// PublishMerge publishes extracted output like Publish, merging existing
// directories without following symlinks. A merged wrapper with one child
// returns that child's published path. Completed moves survive a later error.
func PublishMerge(ctx context.Context, source, dir, name string) (string, error) {
	return publishMerge(ctx, source, dir, dir, name)
}

func publishMerge(ctx context.Context, source, stage, dir, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return publish(ctx, source, stage, dir, name)
	}

	dest := filepath.Join(dir, name)
	// Look first, so that a tree to be merged is not copied as a whole.
	info, err = os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		err = deliver(ctx, source, stage, dir, func(from string) error { return rename(from, dest) })
		if err == nil {
			return dest, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		info, err = os.Lstat(dest) // It appeared in the meantime.
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return publish(ctx, source, stage, dir, name)
	}

	entries, err := os.ReadDir(source)
	if err != nil {
		return "", err
	}
	result := dest
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		move := publish
		if e.IsDir() {
			move = publishMerge
		}
		path, err := move(ctx, filepath.Join(source, e.Name()), stage, dest, e.Name())
		if errors.Is(err, errNoSymlinks) {
			slog.Warn("Skipping symbolic link", "path", e.Name(), "error", err)
			continue
		}
		if err != nil {
			return "", err
		}
		if len(entries) == 1 {
			result = path
		}
	}
	if err := RemoveAll(source); err != nil {
		return "", err
	}
	return result, nil
}

// Move renames source to dest, or copies it if they are on different devices.
// It replaces an existing file or empty directory.
func Move(ctx context.Context, source, dest string) error {
	// os.Rename refuses to replace a directory, even an empty one.
	err := syscall.Rename(source, dest)
	if err == nil {
		return nil
	}
	if err != syscall.EXDEV {
		return &os.LinkError{Op: "rename", Old: source, New: dest, Err: err}
	}
	if err = copyTree(ctx, source, dest); err != nil {
		return err
	}
	return RemoveAll(source)
}

func copyTree(ctx context.Context, source, dest string) error {
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dest, rel)
		switch {
		case d.IsDir():
			if err = os.Mkdir(to, 0777); errors.Is(err, fs.ErrExist) {
				return nil
			}
			return err
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err = symlink(link, to); !unsupportedLink(err) {
				return err
			}
			err = fmt.Errorf("%w: %w", errNoSymlinks, err)
			if path == source {
				return err // There is nothing else to copy.
			}
			slog.Warn("Skipping symbolic link", "path", rel, "error", err)
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("cannot copy special file %s", rel)
		}
		return copyFile(ctx, path, to)
	})
}

var errNoSymlinks = errors.New("the destination does not support symbolic links")

// unsupportedLink matches the errors of SMB and FUSE mounts without symlinks.
func unsupportedLink(err error) bool {
	for _, e := range []error{syscall.EACCES, syscall.EPERM, syscall.EOPNOTSUPP, syscall.ENOSYS, syscall.EIO} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func copyFile(ctx context.Context, source, dest string) (err error) {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	// A network share may report a failed write only here.
	defer func() { err = errors.Join(err, out.Close()) }()
	for {
		// Copy in parts so that shutdown does not wait long for a slow share.
		if err = ctx.Err(); err != nil {
			return err
		}
		if _, err = io.CopyN(out, in, 8<<20); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// RemoveAll also removes trees with read-only directories, which archives can
// contain.
func RemoveAll(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}
	filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(p, 0700)
		}
		return nil
	})
	return os.RemoveAll(path)
}
