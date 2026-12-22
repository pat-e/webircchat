package yamlstore

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestExtractPasswords(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir)
	got, err := s.ReadExtractPasswords()
	check(t, err)
	if got != (PasswordFile{Path: filepath.Join(dir, "extract-passwords.yml")}) {
		t.Fatal(got)
	}
	if _, err = os.Stat(got.Path); err != nil {
		t.Fatal("not seeded")
	}
	want := []string{"#change_me", "  spaced  ", "yes", "007", "null", `a: "b"`, "- x", "ünï", `back\slash`, "'", "1.10"}
	got, err = s.SaveExtractPasswords(strings.Join(want, "\r\n") + "\n\n  \nyes\r007")
	check(t, err)
	if got.Content != strings.Join(want, "\n")+"\n" || got.Count != len(want) {
		t.Fatalf("%q", got)
	}
	again, err := s.ReadExtractPasswords()
	check(t, err)
	if again != got {
		t.Fatalf("%q", again)
	}
	// Reopening keeps the file, and unquoted scalars stay literal.
	write(t, dir, "extract-passwords.yml", "passwords:\n - 007\n - yes\n - 1.10\n - ~\n - \"#x\"\n - 2020-01-01\n -\n")
	list, err := store(t, dir).ExtractPasswords()
	check(t, err)
	if !slices.Equal(list, []string{"007", "yes", "1.10", "~", "#x", "2020-01-01"}) {
		t.Fatalf("%q", list)
	}
	for _, text := range []string{"", "passwords:", "passwords: []", "# comment"} {
		write(t, dir, "extract-passwords.yml", text)
		if got, err = s.ReadExtractPasswords(); err != nil || got.Count != 0 || got.Content != "" {
			t.Fatal(text, got, err)
		}
	}
	for _, text := range []string{"passwords: [", "passwords: text", "passwords:\n - a: b", "plain text"} {
		write(t, dir, "extract-passwords.yml", text)
		if _, err = s.ReadExtractPasswords(); err == nil {
			t.Fatal(text)
		}
	}
	check(t, os.Remove(got.Path))
	if got, err = s.ReadExtractPasswords(); err != nil || got.Count != 0 {
		t.Fatal(got, err)
	}
	files, err := filepath.Glob(filepath.Join(dir, ".webircchat-*"))
	check(t, err)
	if len(files) != 0 {
		t.Fatal(files)
	}
}

func TestImportTextPasswords(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "extract-passwords.txt", "#one\r\ntwo\n\ntwo\n")
	got, err := store(t, dir).ReadExtractPasswords()
	check(t, err)
	if got.Content != "#one\ntwo\n" {
		t.Fatalf("%q", got)
	}
	if _, err = store(t, dir).SaveExtractPasswords(""); err != nil {
		t.Fatal(err)
	}
	if got, err = store(t, dir).ReadExtractPasswords(); err != nil || got.Count != 0 {
		t.Fatal("imported twice", got, err)
	}
}

func TestQueueFile(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir)
	if _, err := s.LoadQueue(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	check(t, s.SaveQueue([]models.Transfer{
		{ID: "a", NetworkID: "n", Channel: "#c", Bot: "Bot|1", PackNumber: 5, Filename: `x: "y" #z`, AutoResume: true, Status: "queued"},
		{ID: "b", NetworkID: "n", Bot: "123"},
	}))
	got, err := s.LoadQueue()
	check(t, err)
	if len(got) != 2 || got[0] != (QueueEntry{"a", "n", "#c", "Bot|1", 5, `x: "y" #z`, true}) || got[1].Bot != "123" {
		t.Fatal(got)
	}
	check(t, s.SaveQueue(nil))
	if got, err = s.LoadQueue(); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	write(t, dir, "downloads-queue.yml", "downloads:\n - {networkId: n, bot: b, packNumber: 1}")
	if got, err = s.LoadQueue(); err != nil || got[0].ID == "" || got[0].AutoResume {
		t.Fatal(got, err)
	}
	for _, text := range []string{"", "downloads:", "downloads: {}", "downloads: [", "downloads: [{networkId: n, bot: 'a b', packNumber: 1}]",
		"downloads: [{bot: b, packNumber: 1}]", "downloads: [{networkId: n, bot: b, packNumber: -1}]", "downloads: [{networkId: n, bot: b, packNumber: x}]",
		"downloads: [{networkId: n, bot: b, channel: 'a,b'}]", "downloads: [{id: x, networkId: n, bot: b}, {id: x, networkId: n, bot: b}]"} {
		write(t, dir, "downloads-queue.yml", text)
		if _, err = s.LoadQueue(); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Error(text, err)
		}
	}
	check(t, s.RemoveQueue())
	check(t, s.RemoveQueue())
	if _, err = s.LoadQueue(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestReset(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir)
	write(t, dir, "presets.yml", "presets:\n - {name: Edited, host: edited.test}")
	write(t, dir, "presets_manual.yml", "presets:\n - {name: Custom, host: custom.test}")
	check(t, s.ResetManualPresets())
	if p := s.Presets(); len(p.Presets) != 1 || p.Presets[0].Name != "Edited" || p.Warning != "" {
		t.Fatal(p)
	}
	check(t, os.Remove(filepath.Join(dir, "presets.yml")))
	check(t, s.ResetManualPresets())
	if _, err := os.Stat(filepath.Join(dir, "presets.yml")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ui.yml", "ui-prefs.yml"} {
		dir := t.TempDir()
		write(t, dir, name, "monospace: true")
		p := loadPreferences(dir)
		check(t, p.Reset())
		for _, p := range []*Preferences{p, loadPreferences(dir)} {
			if v, init := p.Get(); init || v.Monospace || !v.ShowEvents {
				t.Fatal(name, v)
			}
		}
		if _, err := p.Update(config.Patch{"monospace": []byte("true")}); err != nil {
			t.Fatal(err)
		}
		if v, init := loadPreferences(dir).Get(); !init || !v.Monospace {
			t.Fatal(v)
		}
	}
}
