package debuglog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	check(t, err)
	return string(b)
}

func files(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	check(t, err)
	return len(entries)
}

func TestLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	l := New(dir, 0, func() { t.Error("unexpected limit") })
	if n := testing.AllocsPerRun(100, func() { l.Log("IRC", "net", "test %d", 1) }); n != 0 {
		t.Fatal(n)
	}
	// Quick toggles within one second still give each case its own file.
	var paths []string
	for _, name := range []string{"case one", "case two", "case three"} {
		check(t, l.SetEnabled(true, ""))
		l.Log("IRC", "net", "%s\r\nend", name)
		check(t, l.SetEnabled(true, "")) // Saving other settings.
		check(t, l.SetEnabled(false, ""))
		paths = append(paths, l.Path())
	}
	if files(t, dir) != 3 {
		t.Fatal(paths)
	}
	for i, name := range []string{"case one", "case two", "case three"} {
		s := text(t, paths[i])
		if !caseFile.MatchString(filepath.Base(paths[i])) || strings.Count(s, "case ") != 1 || strings.Count(s, "log started") != 1 ||
			!strings.Contains(s, "[IRC     ] [net] "+name+"  end\n") || !strings.HasSuffix(s, "Debug trace log stopped (manual off)\n") {
			t.Fatal(paths[i], s)
		}
	}
}

func TestResume(t *testing.T) {
	dir := t.TempDir()
	l := New(dir, 0, nil)
	check(t, l.SetEnabled(true, ""))
	l.Log("IRC", "", "evidence")
	check(t, l.Close())
	path := l.Path()
	// Neither a renamed copy nor other text files are cases.
	check(t, os.WriteFile(filepath.Join(dir, "debug-modek.txt"), []byte("copy\n"), 0600))
	l = New(dir, 0, nil)
	check(t, l.Resume())
	if s := text(t, path); l.Path() != path || !strings.Contains(s, "evidence") || !strings.HasSuffix(s, "resumed after server start\n") {
		t.Fatal(l.Path(), s)
	}
	// A crash leaves no final line. A half-written one must not matter either.
	check(t, l.file.Close())
	l = New(dir, 0, nil)
	check(t, l.Resume())
	if l.Path() != path {
		t.Fatal(l.Path())
	}
	// A finished case stays closed, even if the unfinished one was moved away.
	check(t, l.SetEnabled(false, ""))
	done := text(t, path)
	l = New(dir, 0, nil)
	check(t, l.Resume())
	check(t, l.Close())
	if l.Path() == path || text(t, path) != done || text(t, filepath.Join(dir, "debug-modek.txt")) != "copy\n" {
		t.Fatal(l.Path())
	}
}

func TestLimit(t *testing.T) {
	called := make(chan struct{}, 10)
	limited := func() {
		t.Helper()
		select {
		case <-called:
		case <-time.After(time.Second):
			t.Fatal("no callback")
		}
	}
	dir := t.TempDir()
	l := New(dir, 512, func() { called <- struct{}{} })
	check(t, l.SetEnabled(true, ""))
	for range 20 {
		l.Log("DCC", "", "old event")
	}
	limited()
	old := l.Path()
	s := text(t, old)
	if l.Enabled() || len(s) > 512 || !strings.HasSuffix(s, limitFooter+"\n") {
		t.Fatal(s)
	}
	check(t, l.SetEnabled(true, ""))
	l.Log("QUEUE", "", "new event")
	if got := text(t, l.Path()); l.Path() == old || text(t, old) != s || strings.Contains(got, "old event") || !strings.Contains(got, "new event") {
		t.Fatal(got)
	}
	check(t, l.Close())
	// Resuming a full file turns tracing off and keeps the file.
	full := strings.Repeat("x", 512)
	check(t, os.WriteFile(l.Path(), []byte(full), 0600))
	check(t, os.Chtimes(old, time.Time{}, time.Now().Add(-time.Hour)))
	check(t, l.Resume())
	limited()
	if l.Enabled() || text(t, l.Path()) != full {
		t.Fatal(l.Path())
	}
}

func TestScrubIRC(t *testing.T) {
	for _, line := range []string{"PASS secret", "AUTHENTICATE secret", "OPER me secret", "PRIVMSG NickServ :IDENTIFY secret", "PRIVMSG NickServ :GHOST me secret", "notice nickserv@services :REGISTER secret me@test", "@tag=x :NickServ!user@host NOTICE me :Your password is secret", "PRIVMSG bot :known"} {
		got := ScrubIRC(line, []string{"known"})
		if strings.Contains(got, "secret") || strings.Contains(got, "known") || !strings.Contains(got, "********") {
			t.Error(got)
		}
	}
	for _, s := range []string{"AUTHENTICATE +", "AUTHENTICATE PLAIN", "AUTHENTICATE EXTERNAL", "PRIVMSG bot :xdcc send #7"} {
		if got := ScrubIRC(s, nil); got != s {
			t.Error(got)
		}
	}
}
