package extractor

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/yamlstore"
)

// The password of the archives in testdata. Every character has to survive
// extract-passwords.txt and the command line.
const secret = " p#a$s\\w ö`\"%@/ "

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func need(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
}

type dirs struct{ config, downloads, incomplete string }

func setup(t *testing.T) dirs {
	t.Helper()
	root := t.TempDir()
	d := dirs{filepath.Join(root, "config"), filepath.Join(root, "downloads"), filepath.Join(root, "incomplete")}
	for _, dir := range []string{d.config, d.downloads, d.incomplete} {
		check(t, os.Mkdir(dir, 0755))
	}
	return d
}

// empty checks that no staging directory is left.
func (d dirs) empty(t *testing.T) {
	t.Helper()
	for _, dir := range []string{d.downloads, d.incomplete} {
		entries, err := os.ReadDir(dir)
		check(t, err)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				t.Fatal("left behind", dir, e.Name())
			}
		}
	}
}

func names(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	check(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(dir, path); rel != "." {
			out = append(out, rel)
		}
		return err
	}))
	slices.Sort(out)
	return strings.Join(out, " ")
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	check(t, err)
	return string(data)
}

func fixture(t *testing.T, dir string, files ...string) {
	t.Helper()
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		check(t, err)
		check(t, os.WriteFile(filepath.Join(dir, name), data, 0644))
	}
}

type entry struct {
	name, body, link string
	kind             byte
}

func tarFile(t *testing.T, path string, entries ...entry) {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0644, Size: int64(len(e.body)), Typeflag: e.kind, Linkname: e.link}
		if e.kind == tar.TypeDir {
			h.Mode = 0555
		}
		check(t, w.WriteHeader(h))
		_, err := io.WriteString(w, e.body)
		check(t, err)
	}
	check(t, w.Close())
	check(t, os.WriteFile(path, buf.Bytes(), 0644))
}

func zipFile(t *testing.T, path string, entries ...entry) {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(0644)
		if e.link != "" {
			h.SetMode(0777 | os.ModeSymlink)
			e.body = e.link
		}
		f, err := w.CreateHeader(h)
		check(t, err)
		_, err = io.WriteString(f, e.body)
		check(t, err)
	}
	check(t, w.Close())
	check(t, os.WriteFile(path, buf.Bytes(), 0644))
}

func TestNames(t *testing.T) {
	for name, want := range map[string]bool{
		"a.tar": true, "a.TAR.GZ": true, "a.tgz": true, "a.tar.bz2": true, "a.tbz2": true, "a.tar.xz": true, "a.txz": true,
		"a.tar.zst": true, "a.tzst": true, "a.zip": true, "a.7z": true, "a.rar": true, "/x/a.part1.rar": true, "a.part001.RAR": true,
		"a.part2.rar": false, "a.part10.rar": false, "a.r00": false, "a.mkv": false, "a.gz": false, "rar": false,
	} {
		if Supported(name) != want {
			t.Error(name)
		}
	}
	for name, want := range map[string]string{
		"My.Show.part01.rar": "my.show.part true", "my.show.PART12.rar": "my.show.part false", "My.Show.rar": "my.show. true",
		"my.show.r00": "my.show. false", "my.show.s15": "my.show. false", "my.show.zip": " false",
	} {
		set, first := RarSet(name)
		if got := set + map[bool]string{true: " true", false: " false"}[first]; got != want {
			t.Error(name, got)
		}
	}
	for name, want := range map[string]string{"a.b.tar.gz": "a.b", "a.part01.rar": "a", "x.7z": "x", ".zip": "extracted"} {
		if got := stem(name); got != want {
			t.Error(name, got)
		}
	}
	for _, bad := range []string{"../x", "a/../../x", "/etc/passwd", `\x`, `..\x`, `a\..\x`, "C:x", "a/.."} {
		if validate([]string{"ok", bad}) == nil {
			t.Error(bad)
		}
	}
	check(t, validate([]string{"", "a..b", "..a/b", "a/b..", "a b/c"}))
}

func TestTarFormats(t *testing.T) {
	for suffix, tool := range map[string]string{
		".tar": "tar", ".tar.gz": "gzip", ".tgz": "gzip", ".tar.bz2": "bzip2", ".tbz2": "bzip2", ".tar.xz": "xz", ".txz": "xz", ".tar.zst": "zstd", ".tzst": "zstd",
	} {
		t.Run(suffix, func(t *testing.T) {
			need(t, "tar", tool)
			d := setup(t)
			// Colons, brackets and quotes must not confuse the tools.
			path := filepath.Join(d.incomplete, "[Grp] a'b:c"+suffix)
			tarFile(t, path, entry{name: "hello.txt", body: "hello"}, entry{name: "sub", kind: tar.TypeDir}, entry{name: "ünï.txt", body: "x"})
			if tool != "tar" {
				cmd := exec.Command(tool, "-c")
				cmd.Stdin = strings.NewReader(read(t, path))
				out, err := cmd.Output()
				check(t, err)
				check(t, os.WriteFile(path, out, 0644))
			}
			var messages []string
			r, err := Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, Progress: func(m string) { messages = append(messages, m) }})
			check(t, err)
			if r.Path != filepath.Join(d.downloads, "[Grp] a'b:c") || r.SourceDeleted || r.UsedPassword {
				t.Fatal(r)
			}
			if got := names(t, r.Path); got != "hello.txt sub ünï.txt" || read(t, r.Path, "hello.txt") != "hello" {
				t.Fatal(got)
			}
			if len(messages) != 2 || !strings.HasPrefix(messages[0], "Extracting [Grp]") || messages[1] != "Moving to downloads…" {
				t.Fatal(messages)
			}
			check(t, os.Chmod(filepath.Join(r.Path, "sub"), 0755))
			d.empty(t)
			// A second run merges the folder and deletes the source.
			r, err = Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, DeleteSource: true})
			check(t, err)
			if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) || !r.SourceDeleted || filepath.Base(r.Path) != "[Grp] a'b:c" || read(t, r.Path, "hello (1).txt") != "hello" {
				t.Fatal(r, err)
			}
		})
	}
}

func TestExtractSharedWrapper(t *testing.T) {
	need(t, "tar")
	d := setup(t)
	wrapper := filepath.Join(d.downloads, "#Zombie.Warez")
	for _, tc := range []struct{ archive, file, body, want string }{
		{"first.tar", "MovieA/a.mkv", "original", wrapper},
		{"second.tar", "MovieB/b.mkv", "second", filepath.Join(wrapper, "MovieB")},
		{"repeat.tar", "MovieA/a.mkv", "repeat", filepath.Join(wrapper, "MovieA/a (1).mkv")},
	} {
		path := filepath.Join(d.incomplete, tc.archive)
		tarFile(t, path, entry{name: "#Zombie.Warez/" + tc.file, body: tc.body})
		r, err := Extract(t.Context(), path, d.downloads, Options{})
		check(t, err)
		if r.Path != tc.want {
			t.Fatalf("got %q, want %q", r.Path, tc.want)
		}
	}
	if _, err := os.Lstat(wrapper + " (1)"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected numbered wrapper", err)
	}
	if read(t, wrapper, "MovieA/a.mkv") != "original" || read(t, wrapper, "MovieA/a (1).mkv") != "repeat" || read(t, wrapper, "MovieB/b.mkv") != "second" {
		t.Fatal("incorrect merged files")
	}
	d.empty(t)
}

func TestSingleEntry(t *testing.T) {
	need(t, "tar")
	d := setup(t)
	path := filepath.Join(d.incomplete, "pack.tar")
	tarFile(t, path, entry{name: "movie.mkv", body: "film"})
	for _, want := range []string{"movie.mkv", "movie (1).mkv"} {
		r, err := Extract(t.Context(), path, d.downloads, Options{})
		check(t, err)
		if filepath.Base(r.Path) != want || read(t, r.Path) != "film" {
			t.Fatal(r)
		}
	}
	tarFile(t, path, entry{name: "Folder/", kind: tar.TypeDir}, entry{name: "Folder/a", body: "a"})
	r, err := Extract(t.Context(), path, d.downloads, Options{})
	check(t, err)
	if got := names(t, d.downloads); got != "Folder Folder/a movie (1).mkv movie.mkv" {
		t.Fatal(got, r)
	}
	tarFile(t, path)
	if _, err = Extract(t.Context(), path, d.downloads, Options{}); err == nil {
		t.Fatal("accepted an empty archive")
	}
	if _, err = Extract(t.Context(), "x.mkv", d.downloads, Options{}); err == nil {
		t.Fatal("accepted a video")
	}
	d.empty(t)
}

func TestTraversalAndLinks(t *testing.T) {
	outside := t.TempDir()
	check(t, os.WriteFile(filepath.Join(outside, "private"), []byte("private"), 0644))
	for _, format := range []struct {
		suffix, tool string
		write        func(*testing.T, string, ...entry)
	}{{".tar", "tar", tarFile}, {".zip", "unzip", zipFile}, {".zip", "7z", zipFile}} {
		t.Run(format.tool, func(t *testing.T) {
			need(t, format.tool)
			d := setup(t)
			path := filepath.Join(d.incomplete, "evil"+format.suffix)
			open := func() (Result, error) {
				if format.tool == "7z" {
					// Test the fallback for a missing unzip.
					t.Setenv("PATH", only(t, "7z"))
				}
				return Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, DeleteSource: true})
			}
			for _, name := range []string{"../evil.txt", "a/../../evil.txt", "/tmp/evil.txt"} {
				format.write(t, path, entry{name: "ok", body: "ok"}, entry{name: name, body: "evil"})
				if _, err := open(); err == nil || !strings.Contains(err.Error(), "Unsafe archive path") {
					t.Fatal(name, err)
				}
			}
			if got := names(t, filepath.Dir(d.downloads)); got != "config downloads incomplete incomplete/evil"+format.suffix {
				t.Fatal("must keep the archive and nothing else:", got)
			}
			// Writing through a link must not reach its target.
			symlink := entry{name: "link", link: outside, kind: tar.TypeSymlink}
			format.write(t, path, symlink, entry{name: "link/evil.txt", body: "evil"}, entry{name: "link/private", body: "evil"})
			open()
			if got := names(t, outside); got != "private" || read(t, outside, "private") != "private" {
				t.Fatal("wrote through a link", got)
			}
			check(t, os.RemoveAll(d.downloads))
			// Links out of the archive are dropped, or the archive is refused.
			format.write(t, path, entry{name: "real.txt", body: "real"}, symlink,
				entry{name: "up", link: "../../..", kind: tar.TypeSymlink}, entry{name: "good", link: "real.txt", kind: tar.TypeSymlink})
			r, err := open()
			if format.tool == "7z" {
				if err == nil {
					t.Fatal("7z accepts dangerous links now")
				}
				return
			}
			check(t, err)
			if got := names(t, r.Path); got != "good real.txt" || read(t, r.Path, "good") != "real" {
				t.Fatal(got)
			}
		})
	}
}

// only returns a PATH with a single tool, to exercise fallbacks.
func only(t *testing.T, tool string) string {
	t.Helper()
	path, err := exec.LookPath(tool)
	check(t, err)
	path, err = filepath.EvalSymlinks(path)
	check(t, err)
	dir := t.TempDir()
	// Debian's 7z is a script that finds its binary by its own path.
	check(t, os.WriteFile(filepath.Join(dir, tool), []byte("#!/bin/sh\nexec "+path+" \"$@\"\n"), 0755))
	return dir
}

func TestSanitize(t *testing.T) {
	root := t.TempDir()
	check(t, os.MkdirAll(filepath.Join(root, "x/y"), 0755))
	check(t, os.WriteFile(filepath.Join(root, "x/file"), nil, 0644))
	for name, target := range map[string]string{
		"ok": "x/file", "x/up": "../x/y", "abs": filepath.Join(root, "x/file"), "dangling": "nope", "out": "..", "etc": "/etc",
		// Lexically x/secret, but x/y/top leads to the root's parent.
		"x/y/top": "../..", "sneaky": "x/y/top/../secret",
	} {
		check(t, os.Symlink(target, filepath.Join(root, name)))
	}
	check(t, os.WriteFile(filepath.Join(filepath.Dir(root), "secret"), nil, 0644))
	check(t, sanitize(root))
	if got := names(t, root); got != "ok x x/file x/up x/y x/y/top" {
		t.Fatal(got)
	}
}

func TestPasswords(t *testing.T) {
	for _, tc := range []struct{ file, tool, password string }{
		{"protected.zip", "unzip", secret}, {"mixed.zip", "unzip", secret}, {"aes.zip", "unzip", "p#a$s w"},
		{"protected.rar", "unrar", secret}, {"headers.rar", "unrar", secret},
		{"plain.7z", "7z", secret}, {"headers.7z", "7z", secret},
	} {
		t.Run(tc.file, func(t *testing.T) {
			need(t, tc.tool)
			if tc.file == "aes.zip" {
				need(t, "7z")
			}
			d := setup(t)
			path := filepath.Join(d.incomplete, tc.file)
			if tc.tool == "7z" {
				source := filepath.Join(t.TempDir(), "hello.txt")
				check(t, os.WriteFile(source, []byte("hello from an archive\n"), 0644))
				cmd := exec.Command("7z", "a", "-bd", "-p"+tc.password, "-mhe="+map[string]string{"plain.7z": "off", "headers.7z": "on"}[tc.file], path, source)
				cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatal(string(out))
				}
			} else {
				fixture(t, d.incomplete, tc.file)
			}
			open := func(content string) (Result, error) {
				t.Helper()
				check(t, os.WriteFile(filepath.Join(d.config, "extract-passwords.txt"), []byte(content), 0600))
				passwords, err := yamlstore.LoadExtractPasswords(d.config)
				check(t, err)
				return Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, Passwords: passwords})
			}
			if _, err := open(""); err == nil || !strings.Contains(err.Error(), "add passwords to /config/extract-passwords.txt") {
				t.Fatal(err)
			}
			// A trimmed copy or a "comment" is a different password.
			if _, err := open("# not a comment\n" + strings.TrimSpace(tc.password) + "x\n"); err == nil || !strings.Contains(err.Error(), "tried 2 saved passwords") {
				t.Fatal(err)
			}
			if got := names(t, d.downloads); got != "" {
				t.Fatal("published after failing", got)
			}
			r, err := open("# not a comment\nwrong\n\n" + tc.password + "\nlast\n")
			check(t, err)
			file := r.Path
			if tc.file == "mixed.zip" {
				if got := names(t, r.Path); got != "hello.txt plain.txt" {
					t.Fatal(got)
				}
				file = filepath.Join(r.Path, "hello.txt")
			}
			if !r.UsedPassword || read(t, file) != "hello from an archive\n" {
				t.Fatal(r)
			}
			d.empty(t)
		})
	}
}

func TestRarVolumes(t *testing.T) {
	need(t, "unrar")
	for first, others := range map[string][]string{
		"Set.part1.rar": {"Set.part2.rar", "Set.part3.rar"},
		"old.rar":       {"old.r00"},
	} {
		t.Run(first, func(t *testing.T) {
			d := setup(t)
			fixture(t, d.downloads, append(others[1:], first)...)
			unrelated := filepath.Join(d.downloads, strings.TrimSuffix(first, filepath.Ext(first))+".extra.r00")
			check(t, os.WriteFile(unrelated, nil, 0644))
			path := filepath.Join(d.downloads, first)
			options := Options{StagingDir: d.incomplete, DeleteSource: true}
			if _, err := Extract(t.Context(), path, d.downloads, options); !errors.Is(err, ErrMissingVolume) {
				t.Fatal(err)
			}
			d.empty(t)
			fixture(t, d.downloads, others[0])
			set, _ := RarSet(first)
			found, all, err := Volumes(d.downloads, set)
			check(t, err)
			if found != path || len(all) != len(others)+1 {
				t.Fatal(found, all)
			}
			r, err := Extract(t.Context(), path, d.downloads, options)
			check(t, err)
			numbers := read(t, r.Path, "numbers.txt")
			if !strings.HasPrefix(numbers, "1\n2\n") || !strings.HasSuffix(numbers, "\n700\n") || read(t, r.Path, "hello.txt") == "" {
				t.Fatal(r)
			}
			if got := names(t, d.downloads); strings.Count(got, ".r") != 1 {
				t.Fatal("must delete all volumes and nothing else:", got)
			}
		})
	}
}

func TestNestedRar(t *testing.T) {
	need(t, "tar", "unrar")
	d := setup(t)
	src := t.TempDir()
	volumes := []string{"Set.part1.rar", "Set.part2.rar", "Set.part3.rar"}
	fixture(t, src, append(volumes, "protected.rar")...)
	entries := []entry{{name: "Release/info.nfo", body: "info"}}
	for _, name := range append(volumes, "protected.rar") {
		entries = append(entries, entry{name: "Release/" + name, body: read(t, src, name)})
	}
	path := filepath.Join(d.incomplete, "release.tar")
	tarFile(t, path, entries...)
	r, err := Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, Passwords: []string{secret}, DeleteSource: true})
	check(t, err)
	if got := names(t, d.downloads); got != "Release Release/hello.txt Release/info.nfo Release/numbers.txt" || !r.UsedPassword {
		t.Fatal(got, r)
	}
	d.empty(t)
}

func TestCorrupt(t *testing.T) {
	for name, tool := range map[string]string{"encrypted password.tar": "tar", "password.zip": "unzip", "password.7z": "7z", "password.rar": "unrar"} {
		t.Run(tool, func(t *testing.T) {
			need(t, tool)
			d := setup(t)
			path := filepath.Join(d.incomplete, name)
			check(t, os.WriteFile(path, []byte("not an archive"), 0644))
			_, err := Extract(t.Context(), path, d.downloads, Options{StagingDir: d.incomplete, Passwords: []string{"x"}, DeleteSource: true})
			// The filename must not make this look like a password problem.
			if err == nil || !strings.HasPrefix(err.Error(), tool+" failed: ") {
				t.Fatal(err)
			}
			if read(t, path) != "not an archive" {
				t.Fatal("deleted the archive")
			}
			d.empty(t)
		})
	}
}

func TestCancel(t *testing.T) {
	d := setup(t)
	bin := t.TempDir()
	pid := filepath.Join(bin, "pid")
	// A slow tar with a child process that ignores its parent's death.
	check(t, os.WriteFile(filepath.Join(bin, "tar"), []byte("#!/bin/sh\n/bin/sleep 60 &\necho $! > "+pid+"\nwait\n"), 0755))
	t.Setenv("PATH", bin)
	path := filepath.Join(d.incomplete, "a.tar")
	check(t, os.WriteFile(path, nil, 0644))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for {
			if data, _ := os.ReadFile(pid); len(data) > 1 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, err := Extract(ctx, path, d.downloads, Options{StagingDir: d.incomplete, DeleteSource: true})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 10*time.Second {
		t.Fatal(err, time.Since(start))
	}
	child := strings.TrimSpace(read(t, pid))
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		// Without an init process the killed child can stay a zombie.
		stat, err := os.ReadFile("/proc/" + child + "/stat")
		if err != nil || strings.Contains(string(stat), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child process survived")
		}
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
	d.empty(t)
}

func TestLeftovers(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, ".extract-0f8fad5b-d9cb-469f-a165-70867728950e")
	check(t, os.Mkdir(stale, 0755))
	check(t, os.Mkdir(filepath.Join(dir, ".extract-mine"), 0755))
	if got := Leftovers(dir); len(got) != 1 || got[0] != stale {
		t.Fatal(got)
	}
}
