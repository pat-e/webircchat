package fsutil

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	check(t, os.MkdirAll(filepath.Dir(path), 0755))
	check(t, os.WriteFile(path, []byte(text), 0644))
}

func same(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	if string(data) != want {
		t.Fatalf("%s: %q", path, data)
	}
}

// otherDevice returns a directory on another file system.
func otherDevice(t *testing.T, than string) string {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "publish")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var a, b syscall.Stat_t
	check(t, syscall.Stat(dir, &a))
	check(t, syscall.Stat(than, &b))
	if a.Dev == b.Dev {
		t.Skip("needs two file systems")
	}
	return dir
}

func TestPublishNames(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	for name, want := range map[string][]string{
		"a.tar.gz": {"a.tar.gz", "a.tar (1).gz", "a.tar (2).gz"},
		"plain":    {"plain", "plain (1)"},
		".hidden":  {".hidden", ".hidden (1)"},
	} {
		for _, w := range want {
			write(t, filepath.Join(src, "f"), w)
			path, err := Publish(t.Context(), filepath.Join(src, "f"), dst, name)
			check(t, err)
			if filepath.Base(path) != w {
				t.Fatal(path)
			}
			same(t, path, w)
		}
	}
	for _, want := range []string{"v1.0", "v1.0 (1)"} {
		write(t, filepath.Join(src, "d/sub/x"), want)
		path, err := Publish(t.Context(), filepath.Join(src, "d"), dst, "v1.0")
		check(t, err)
		if filepath.Base(path) != want {
			t.Fatal(path)
		}
		same(t, filepath.Join(path, "sub/x"), want)
	}
	if _, err := Publish(t.Context(), filepath.Join(src, "gone"), dst, "gone"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "gone")); err == nil {
		t.Fatal("left a placeholder")
	}
}

func TestPublishAcrossDevices(t *testing.T) {
	dst := t.TempDir()
	src := otherDevice(t, dst)
	file := filepath.Join(src, "file.bin")
	write(t, file, "data")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Publish(cancelled, file, dst, "file.bin"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	same(t, file, "data")
	if entries, _ := os.ReadDir(dst); len(entries) != 0 {
		t.Fatal("left an unfinished copy")
	}
	path, err := Publish(t.Context(), file, dst, "file.bin")
	check(t, err)
	same(t, path, "data")
	tree := filepath.Join(src, "tree")
	write(t, filepath.Join(tree, "sub/x"), "x")
	check(t, os.Symlink("sub/x", filepath.Join(tree, "link")))
	path, err = Publish(t.Context(), tree, dst, "tree")
	check(t, err)
	same(t, filepath.Join(path, "link"), "x")
	if link, _ := os.Readlink(filepath.Join(path, "link")); link != "sub/x" {
		t.Fatal(link)
	}
	if entries, _ := os.ReadDir(src); len(entries) != 0 {
		t.Fatal("source not removed")
	}
}

func TestPublishMerge(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "tree"), t.TempDir()
	dest := filepath.Join(dst, "tree")
	write(t, filepath.Join(dest, "sub/a.txt"), "old")
	write(t, filepath.Join(src, "sub/a.txt"), "new")
	write(t, filepath.Join(src, "b.txt"), "b")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PublishMerge(ctx, src, dst, "tree"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	path, err := PublishMerge(t.Context(), src, dst, "tree")
	check(t, err)
	if path != dest {
		t.Fatal(path)
	}
	same(t, filepath.Join(dest, "sub/a.txt"), "old")
	same(t, filepath.Join(dest, "sub/a (1).txt"), "new")
	same(t, filepath.Join(dest, "b.txt"), "b")
	if _, err := os.Stat(src); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("source still present", err)
	}
}

func TestPublishMergeNonDirectoryDestination(t *testing.T) {
	dst, outside := t.TempDir(), t.TempDir()
	write(t, filepath.Join(dst, "file"), "original")
	check(t, os.Symlink(outside, filepath.Join(dst, "link")))
	for _, name := range []string{"file", "link"} {
		src := filepath.Join(t.TempDir(), "tree")
		write(t, filepath.Join(src, "child"), "new")
		path, err := PublishMerge(t.Context(), src, dst, name)
		check(t, err)
		if path != filepath.Join(dst, name+" (1)") {
			t.Fatal(path)
		}
		same(t, filepath.Join(path, "child"), "new")
	}
	same(t, filepath.Join(dst, "file"), "original")
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
