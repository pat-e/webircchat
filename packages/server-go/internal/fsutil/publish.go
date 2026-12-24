// Package fsutil moves finished downloads into place without overwriting files.
package fsutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Publish moves a file or directory to dir/name and returns the new path. If
// the name is taken it uses "name (1).ext". Reserving the name first means two
// downloads finishing together cannot replace each other. Across devices it
// copies the source and then removes it. A failure leaves the source in place.
func Publish(ctx context.Context, source, dir, name string) (string, error) {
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
	for i := 0; ; i++ {
		dest := filepath.Join(dir, name)
		if i > 0 {
			dest = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		}
		if err = reserve(dest, info.IsDir()); errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err = Move(ctx, source, dest); err != nil {
			return "", errors.Join(err, RemoveAll(dest))
		}
		return dest, nil
	}
}

// PublishMerge publishes extracted output like Publish, merging existing
// directories without following symlinks. A merged wrapper with one child
// returns that child's published path. Completed moves survive a later error.
func PublishMerge(ctx context.Context, source, dir, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return Publish(ctx, source, dir, name)
	}

	dest := filepath.Join(dir, name)
	if err = reserve(dest, true); err == nil {
		if err = Move(ctx, source, dest); err != nil {
			return "", errors.Join(err, RemoveAll(dest))
		}
		return dest, nil
	} else if !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err = os.Lstat(dest)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return Publish(ctx, source, dir, name)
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
		publish := Publish
		if e.IsDir() {
			publish = PublishMerge
		}
		path, err := publish(ctx, filepath.Join(source, e.Name()), dest, e.Name())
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

func reserve(path string, dir bool) error {
	if dir {
		return os.Mkdir(path, 0777)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return err
	}
	return f.Close()
}

// Move renames source to dest, or copies it if they are on different devices.
// It replaces an existing file or empty directory.
func Move(ctx context.Context, source, dest string) error {
	// os.Rename refuses to replace a directory, even the one just reserved.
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
			return os.Symlink(link, to)
		case !d.Type().IsRegular():
			return fmt.Errorf("cannot copy special file %s", rel)
		}
		return copyFile(ctx, path, to)
	})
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
	defer func() { err = errors.Join(err, out.Close()) }()
	for {
		// Copy in parts so that shutdown does not wait for a whole file.
		if err = ctx.Err(); err != nil {
			return err
		}
		if _, err = io.CopyN(out, in, 64<<20); err == io.EOF {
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
