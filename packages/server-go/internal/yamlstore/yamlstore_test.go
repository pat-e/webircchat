package yamlstore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func store(t *testing.T, dir string) *Store {
	t.Helper()
	root := t.TempDir()
	write(t, root, "presets.yml", "presets:\n - { name: Original, host: a.test }\n - { name: B, host: b.test, tls: false }")
	write(t, root, "presets_manual.yml", "includeDefaults: true\npresets: []")
	write(t, root, "request-rules.yml", `rules:
 - {announceChannel: '#a', requestChannel: '#b', commandPrefix: '!get'}`)
	s, err := Open(dir, root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSeedAndMerge(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir)
	p := s.Presets()
	if len(p.Presets) != 2 || p.Presets[0].Port != 6697 || p.Presets[1].Port != 6667 || !p.Presets[1].BuiltIn || p.Warning != "" {
		t.Fatal(p)
	}
	write(t, dir, "presets_manual.yml", `presets:
 - {name: Custom, host: A.TEST, autoJoin: ['#chat'], rejectUnauthorized: false}
 - {name: Bad, host: 'invalid host'}`)
	p = store(t, dir).Presets()
	if len(p.Presets) != 2 || p.Presets[0].BuiltIn || p.Presets[0].Name != "Custom" || p.Presets[0].AutoJoin[0] != "#chat" || p.Presets[0].RejectUnauthorized == nil || !strings.Contains(p.Warning, "skipped preset 2") {
		t.Fatal(p)
	}
	for _, flag := range []string{"includeDefaults", "includeBuiltIn"} {
		write(t, dir, "presets_manual.yml", flag+": false\npresets: []")
		if got := s.Presets(); got.IncludeDefaults || len(got.Presets) != 0 {
			t.Fatal(got)
		}
	}
	write(t, dir, "presets_manual.yml", "presets: [")
	if got := s.Presets(); got.Warning == "" || len(got.Presets) != 2 {
		t.Fatal(got)
	}
}

func TestLegacyFiles(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "presets.yml", "includeBuiltIn: true\npresets:\n - {name: Mine, host: foo.test}")
	write(t, dir, "request-rules.yml", "includeBuiltIn: true\nrules: []")
	s := store(t, dir)
	p := s.Presets()
	if len(p.Presets) != 3 || p.Presets[2].BuiltIn || p.Presets[2].Name != "Mine" || !p.IncludeDefaults {
		t.Fatal(p)
	}
	if len(s.Rules().Rules) != 1 {
		t.Fatal(s.Rules())
	}
	write(t, dir, "request-rules.yml", "rules: []")
	if len(store(t, dir).Rules().Rules) != 0 {
		t.Fatal("overwrote empty list")
	}
}

func TestReloadRules(t *testing.T) {
	dir := t.TempDir()
	s := store(t, dir)
	write(t, dir, "request-rules.yml", `rules:
 - {host: TEST, announceChannel: '#A', requestChannel: '#b', commandPrefix: '!get'}
 - {host: test, announceChannel: '#a', requestChannel: '#c', commandPrefix: '!send', sslCommandPrefix: '!ssend'}
 - {announceChannel: invalid, requestChannel: '#b', commandPrefix: '!get'}`)
	got := s.Rules()
	if len(got.Rules) != 1 || got.Rules[0].ID != "test|#a" || got.Rules[0].SSLCommandPrefix != "!ssend" || !strings.Contains(got.Rules[0].Note, "#c") || !strings.Contains(got.Warning, "skipped rule 3") {
		t.Fatal(got)
	}
	write(t, dir, "request-rules.yml", "rules: [")
	if s.Rules().Warning == "" {
		t.Fatal("missing warning")
	}
}

func TestPreferences(t *testing.T) {
	dir := t.TempDir()
	p := store(t, dir).UI
	v, init := p.Get()
	if init || !v.ShowEvents || !v.AutoScroll || !v.UserListOpen || v.NetworkSort != "alpha" {
		t.Fatal(v)
	}
	update := func(text string) error {
		var patch config.Patch
		if err := json.Unmarshal([]byte(text), &patch); err != nil {
			t.Fatal(err)
		}
		_, err := p.Update(patch)
		return err
	}
	if err := update(`{"monospace":true,"networkOrder":["x","x",""],"muted":{"a":{"until":1},"b":{"until":null}}}`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ui.yml", "ui-prefs.yml"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	p = loadPreferences(dir)
	v, init = p.Get()
	if !init || !v.Monospace || len(v.NetworkOrder) != 1 || len(v.Muted) != 1 || v.Muted["b"].Preset != "forever" {
		t.Fatal(v)
	}
	for _, bad := range []string{`{"muted":{"a":{"preset":"1h"}}}`, `{"hidden":[null]}`, `{"hidden":null}`, `{"networkSort":"bogus"}`, `{"extra":true}`} {
		if update(bad) == nil {
			t.Error(bad)
		}
	}
	for _, want := range []bool{false, true} {
		if err := update(fmt.Sprintf(`{"autoScroll":%t}`, want)); err != nil {
			t.Fatal(err)
		}
		if v, _ := loadPreferences(dir).Get(); v.AutoScroll != want || !v.Monospace {
			t.Fatal(want, v)
		}
	}
	if err := update(`{"muted":{}}`); err != nil {
		t.Fatal(err)
	}
	if v, _ = p.Get(); len(v.Muted) != 0 {
		t.Fatal(v)
	}
}

func TestExistingPreferences(t *testing.T) {
	for _, name := range []string{"ui.yml", "ui-prefs.yml"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, name, "userListOpen: false\nmuted:\n  old: {until: 1, preset: 15m}")
			v, init := loadPreferences(dir).Get()
			if !init || v.UserListOpen || !v.AutoScroll || len(v.Muted) != 0 {
				t.Fatal(v)
			}
		})
	}
}

func TestHiddenChats(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "ui.yml", "keepUnread: [n/Kept]\nhidden: [n/Old, m/bot]")
	p := loadPreferences(dir)
	var changes []string
	p.OnChange(func(v models.UiPrefs) { changes = append(changes, strings.Join(v.Hidden, " ")) })
	hide := func(network, target string, want bool) {
		t.Helper()
		if got, err := p.Hide(network, target); err != nil || got != want || p.IsHidden(network, target) != want {
			t.Fatal(got, err)
		}
	}
	hide("n", "kepT", false)
	hide("n", "OLD", true)
	if len(changes) != 0 {
		t.Fatal(changes)
	}
	hide("n", "Bot", true)
	hide("n", "BOT", true)
	for range 2 {
		if err := p.Show("n", "oLd"); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"n/Old m/bot n/bot", "m/bot n/bot"}; !slices.Equal(changes, want) {
		t.Fatal(changes)
	}
	if p = loadPreferences(dir); !p.IsHidden("n", "Bot") || p.IsHidden("n", "old") || p.IsHidden("x", "bot") {
		t.Fatal(p.Get())
	}
}
