package yamlstore

import (
	"os"
	"path/filepath"
	"testing"

	"webircchat/internal/models"
)

func TestCustomFilterFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "custom-filters.txt")
	f := store(t, dir).Filters
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatal(data, err)
	}
	var changes []models.CustomFilters
	f.OnChange(func(v models.CustomFilters) { changes = append(changes, v) })
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Comments, spaces, line ends and a missing last one are all kept.
	const content = "\n.:: #MOVIEGODS ::. The Only Existing XDCC Channel...\r\n# yes: a rule  \nnick:!s\nab\n\n  nick: Bot"
	v, err := f.Save(content)
	if err != nil || v.Content != content || v.Count != 4 || v.Path != path {
		t.Fatal(v, err)
	}
	if data, _ := os.ReadFile(path); string(data) != content {
		t.Fatalf("%q", data)
	}
	if after, _ := os.Stat(path); os.SameFile(before, after) {
		t.Error("overwritten in place")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".webircchat-*")); len(left) != 0 {
		t.Error(left)
	}
	match := func(nick, text string) bool {
		return f.Rules().Match(models.Message{Target: "#a", Type: "privmsg", FromNick: nick, Text: text})
	}
	if !match("!S", "hi") || !match("x", "# YES: a rule") || match("x", "ab") {
		t.Fatal("rules are not active")
	}
	if _, err = f.Save("bad \xff"); err == nil {
		t.Error("accepted invalid UTF-8")
	}
	if v, err = f.Read(); err != nil || v.Content != content || len(changes) != 1 {
		t.Fatal(v, err, changes)
	}
	// A restart keeps the file, and a manual edit applies when it is read.
	f = store(t, dir).Filters
	f.OnChange(func(v models.CustomFilters) { changes = append(changes, v) })
	if !match("bot", "hi") {
		t.Fatal("not loaded")
	}
	write(t, dir, "custom-filters.txt", "edited")
	if v, err = f.Read(); err != nil || v.Count != 1 || !match("x", "Edited") || match("bot", "hi") || len(changes) != 2 || changes[1] != f.Active() {
		t.Fatal(v, err, changes)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if v, err = f.Read(); err != nil || v.Content != "" || v.Count != 0 || match("x", "Edited") {
		t.Fatal(v, err)
	}
}

func TestUpgradedPreferencesHideCustomFilters(t *testing.T) {
	for text, want := range map[string]bool{
		// ui.yml as version 1.3 wrote it.
		"monospace: true\nshowEvents: true\nhideAnnounces: true\nautoScroll: true\nstreamerMode: false\nonboardingDismissed: true\nuserListOpen: true\nnetworkSort: alpha\nnetworkOrder: []\nmuted: {}\nkeepUnread: []\nhidden: []\n": true,
		"hideCustomFilters: false\nmonospace: true": false,
		"hideCustomFilters: true\nmonospace: true":  true,
	} {
		dir := t.TempDir()
		write(t, dir, "ui.yml", text)
		p := loadPreferences(dir)
		if v, init := p.Get(); !init || !v.Monospace || v.HideCustomFilters != want {
			t.Errorf("%q: %+v", text, v)
		}
		if _, err := p.Update(nil); err != nil {
			t.Fatal(err)
		}
		if v, _ := loadPreferences(dir).Get(); v.HideCustomFilters != want {
			t.Errorf("%q: %+v after saving", text, v)
		}
	}
	if v, _ := loadPreferences(t.TempDir()).Get(); !v.HideCustomFilters {
		t.Error("off by default")
	}
}
