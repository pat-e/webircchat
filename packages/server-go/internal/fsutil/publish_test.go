package fsutil

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

// modes runs a test with and without RENAME_NOREPLACE.
func modes(t *testing.T, test func(t *testing.T)) {
	t.Run("native", test)
	for _, code := range []syscall.Errno{syscall.ENOSYS, syscall.EINVAL, syscall.EOPNOTSUPP} {
		t.Run(code.Error(), func(t *testing.T) {
			hook(t, func(source, dest string) error { return code })
			test(t)
		})
	}
}

func hook(t *testing.T, fn func(source, dest string) error) {
	old := renameNoReplace
	renameNoReplace = fn
	t.Cleanup(func() { renameNoReplace = old })
}

func isTemp(path string) bool { return strings.HasPrefix(filepath.Base(path), tempPrefix) }

// remote makes renames into dst fail like those onto another device. Renames
// inside dst work, and check sees them first.
func remote(t *testing.T, dst string, check func(source, dest string)) {
	hook(t, func(source, dest string) error {
		if !strings.HasPrefix(source, dst+"/") {
			return syscall.EXDEV
		}
		if check != nil {
			check(source, dest)
		}
		return renameat2(source, dest)
	})
}

func empty(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("not empty", entries, err)
	}
}

func TestPublishNames(t *testing.T) { modes(t, testPublishNames) }

func testPublishNames(t *testing.T) {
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

func TestPublishConcurrently(t *testing.T) {
	modes(t, func(t *testing.T) {
		src, dst := t.TempDir(), t.TempDir()
		var wg sync.WaitGroup
		for i := range 40 {
			text := strconv.Itoa(i)
			file := filepath.Join(src, text)
			write(t, file, text)
			wg.Go(func() {
				path, err := Publish(t.Context(), file, dst, "same.bin")
				if err != nil {
					t.Error(err)
				} else if data, err := os.ReadFile(path); err != nil || string(data) != text {
					t.Errorf("%s: %q %v", path, data, err)
				}
			})
		}
		wg.Wait()
		if entries, _ := os.ReadDir(dst); len(entries) != 40 {
			t.Fatal(entries)
		}
	})
}

// An existing file must survive, whatever it is, and a new name must never
// appear before the finished file does.
func TestPublishWithoutPlaceholder(t *testing.T) {
	modes(t, func(t *testing.T) {
		dst := t.TempDir()
		inner := renameNoReplace
		calls := 0
		hook(t, func(source, dest string) error {
			calls++
			if _, err := os.Lstat(dest); calls == 4 && !errors.Is(err, os.ErrNotExist) {
				t.Error("placeholder", dest, err)
			}
			return inner(source, dest)
		})
		write(t, filepath.Join(dst, "a.bin"), "")
		check(t, os.Mkdir(filepath.Join(dst, "a (1).bin"), 0755))
		check(t, os.Symlink("nowhere", filepath.Join(dst, "a (2).bin")))
		file := filepath.Join(t.TempDir(), "f")
		write(t, file, "new")
		path, err := Publish(t.Context(), file, dst, "a.bin")
		check(t, err)
		if filepath.Base(path) != "a (3).bin" || calls != 4 {
			t.Fatal(path, calls)
		}
		same(t, path, "new")
		same(t, filepath.Join(dst, "a.bin"), "")
		// A failure leaves no file behind and does not look like a taken name.
		write(t, file, "new")
		if _, err = Publish(t.Context(), file, filepath.Join(dst, "missing"), "x"); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		same(t, file, "new")
	})
}

func TestPublishCopiesUnderHiddenName(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	file := filepath.Join(src, "f")
	write(t, filepath.Join(dst, "f.bin"), "old")
	renames := 0
	remote(t, dst, func(source, dest string) {
		renames++
		if !isTemp(source) || filepath.Dir(source) != dst {
			t.Error("copied to", source)
		}
		same(t, source, "data")
	})
	write(t, file, "data")
	path, err := Publish(t.Context(), file, dst, "f.bin")
	check(t, err)
	if filepath.Base(path) != "f (1).bin" || renames != 2 {
		t.Fatal(path, renames)
	}
	same(t, path, "data")
	same(t, filepath.Join(dst, "f.bin"), "old")
	empty(t, src)
	if entries, _ := os.ReadDir(dst); len(entries) != 2 {
		t.Fatal(entries)
	}
}

func TestPublishCopyFailures(t *testing.T) {
	tree := func(t *testing.T) string {
		dir := filepath.Join(t.TempDir(), "tree")
		write(t, filepath.Join(dir, "a"), "a")
		check(t, os.Symlink("a", filepath.Join(dir, "b")))
		write(t, filepath.Join(dir, "c"), "c")
		return dir
	}
	t.Run("cancel", func(t *testing.T) {
		src, dst := tree(t), t.TempDir()
		remote(t, dst, nil)
		ctx, cancel := context.WithCancel(t.Context())
		hookSymlink(t, func(string, string) error {
			if entries, _ := os.ReadDir(dst); len(entries) != 1 || !isTemp(entries[0].Name()) {
				t.Error(entries)
			}
			cancel()
			return nil
		})
		if _, err := Publish(ctx, src, dst, "tree"); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		empty(t, dst)
		same(t, filepath.Join(src, "a"), "a")
	})
	t.Run("error", func(t *testing.T) {
		src, dst := tree(t), t.TempDir()
		remote(t, dst, nil)
		hookSymlink(t, func(string, string) error { return syscall.ENOSPC })
		if _, err := PublishMerge(t.Context(), src, dst, "tree"); !errors.Is(err, syscall.ENOSPC) {
			t.Fatal(err)
		}
		empty(t, dst)
		same(t, filepath.Join(src, "c"), "c")
	})
	t.Run("final rename", func(t *testing.T) {
		src, dst := tree(t), t.TempDir()
		hook(t, func(source, dest string) error {
			if isTemp(source) {
				return syscall.EACCES
			}
			return syscall.EXDEV
		})
		if _, err := Publish(t.Context(), src, dst, "tree"); !errors.Is(err, syscall.EACCES) {
			t.Fatal(err)
		}
		empty(t, dst)
		same(t, filepath.Join(src, "c"), "c")
	})
	for _, code := range []syscall.Errno{syscall.EACCES, syscall.EPERM, syscall.EOPNOTSUPP, syscall.EIO} {
		t.Run("no symlinks: "+code.Error(), func(t *testing.T) {
			src, dst := tree(t), t.TempDir()
			remote(t, dst, nil)
			hookSymlink(t, func(from, to string) error { return &os.LinkError{Op: "symlink", Old: from, New: to, Err: code} })
			// The second round merges into the folder of the first.
			for _, name := range []string{"c", "c (1)"} {
				path, err := PublishMerge(t.Context(), src, dst, "tree")
				check(t, err)
				same(t, filepath.Join(path, name), "c")
				if _, err = os.Lstat(filepath.Join(path, "b")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if _, err = os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("source remains", err)
				}
				check(t, os.Rename(tree(t), src))
			}
		})
	}
}

func hookSymlink(t *testing.T, fn func(from, to string) error) {
	symlink = fn
	t.Cleanup(func() { symlink = os.Symlink })
}

// Copies for nested folders belong to the top, where RemoveStale looks, unless
// the nested folder is another mount.
func TestPublishMergeAcrossDevices(t *testing.T) {
	for _, nestedMount := range []bool{false, true} {
		src, dst := filepath.Join(t.TempDir(), "tree"), t.TempDir()
		write(t, filepath.Join(src, "sub/x"), "new")
		write(t, filepath.Join(dst, "tree/sub/x"), "old")
		var stages []string
		hook(t, func(source, dest string) error {
			if !isTemp(source) {
				return syscall.EXDEV
			}
			stages = append(stages, filepath.Dir(source))
			if nestedMount && filepath.Dir(source) != filepath.Dir(dest) {
				return syscall.EXDEV
			}
			return renameat2(source, dest)
		})
		path, err := PublishMerge(t.Context(), src, dst, "tree")
		check(t, err)
		if path != filepath.Join(dst, "tree/sub/x (1)") || stages[0] != dst {
			t.Fatal(path, stages)
		}
		same(t, path, "new")
		same(t, filepath.Join(dst, "tree/sub/x"), "old")
		for _, dir := range []string{dst, filepath.Join(dst, "tree/sub")} {
			entries, _ := os.ReadDir(dir)
			for _, e := range entries {
				if isTemp(e.Name()) {
					t.Fatal("left", e.Name())
				}
			}
		}
	}
}

func TestRemoveStale(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, tempPrefix+"OLD-1"), "x")
	write(t, filepath.Join(dir, tempPrefix+"OLD-2/sub/x"), "x")
	check(t, os.Chmod(filepath.Join(dir, tempPrefix+"OLD-2/sub"), 0500))
	write(t, filepath.Join(dir, tempPrefix+run+"-1"), "in use")
	write(t, filepath.Join(dir, "movie"+tempPrefix+"1"), "mine")
	RemoveStale(dir)
	entries, err := os.ReadDir(dir)
	check(t, err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	RemoveStale(filepath.Join(dir, "missing"))
	RemoveStale(filepath.Join(dir, "movie"+tempPrefix+"1"))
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
