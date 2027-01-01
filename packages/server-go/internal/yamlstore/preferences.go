package yamlstore

import (
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

type Preferences struct {
	mu          sync.Mutex
	path        string
	initialized bool
	data        models.UiPrefs
	onChange    func(models.UiPrefs)
}

func defaultPreferences() models.UiPrefs {
	return models.UiPrefs{
		ShowEvents: true, HideCustomFilters: true, AutoScroll: true, UserListOpen: true, NetworkSort: "alpha", NetworkOrder: []string{}, Muted: map[string]models.MuteEntry{}, KeepUnread: []string{}, Hidden: []string{},
	}
}

func loadPreferences(dir string) *Preferences {
	p := &Preferences{path: filepath.Join(dir, "ui.yml"), data: defaultPreferences()}
	data, err := os.ReadFile(p.path)
	if errors.Is(err, os.ErrNotExist) {
		alias := filepath.Join(dir, "ui-prefs.yml")
		data, err = os.ReadFile(alias)
		if errors.Is(err, os.ErrNotExist) {
			return p
		}
		p.path = alias
	}
	p.initialized = true
	var raw map[string]any
	if err == nil {
		err = yaml.Unmarshal(data, &raw)
	}
	if err == nil && raw != nil {
		var patch config.Patch
		patch, err = config.Fields(raw)
		if err == nil {
			var next models.UiPrefs
			next, err = merge(p.data, patch)
			if err == nil {
				p.data = next
				p.Get()
				return p
			}
		}
	}
	slog.Warn("Invalid UI preferences", "path", p.path, "error", err)
	return p
}

func unique(items []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, v := range items {
		if v != "" && !seen[v] {
			out = append(out, v)
			seen[v] = true
		}
	}
	return out
}

func merge(next models.UiPrefs, patch config.Patch) (models.UiPrefs, error) {
	// Start with fresh collections. A patch replaces each supplied list or map.
	next.Muted = maps.Clone(next.Muted)
	if _, ok := patch["muted"]; ok {
		next.Muted = nil
	}
	next.NetworkOrder = slices.Clone(next.NetworkOrder)
	next.KeepUnread = slices.Clone(next.KeepUnread)
	next.Hidden = slices.Clone(next.Hidden)
	if err := patch.Apply(&next, true); err != nil {
		return next, err
	}
	if next.NetworkSort != "alpha" && next.NetworkSort != "manual" {
		return next, errors.New("invalid networkSort")
	}
	if raw, ok := patch["muted"]; ok {
		var entries map[string]config.Patch
		if err := json.Unmarshal(raw, &entries); err != nil {
			return next, err
		}
		for key, m := range next.Muted {
			fields := entries[key]
			if _, ok := fields["until"]; !ok || m.Until != nil && *m.Until <= 0 {
				return next, errors.New("invalid mute expiry")
			}
			if _, ok := fields["preset"]; !ok {
				m.Preset = "forever"
			}
			switch m.Preset {
			case "15m", "1h", "3h", "8h", "24h", "forever":
			default:
				return next, errors.New("invalid mute preset")
			}
			next.Muted[key] = m
		}
	}
	next.NetworkOrder = unique(next.NetworkOrder)
	next.KeepUnread = unique(next.KeepUnread)
	next.Hidden = unique(next.Hidden)
	return next, nil
}

func prune(next *models.UiPrefs) bool {
	now := time.Now().UnixMilli()
	kept := map[string]models.MuteEntry{}
	for key, m := range next.Muted {
		if m.Until == nil || *m.Until > now {
			kept[key] = m
		}
	}
	changed := len(next.Muted) != len(kept)
	next.Muted = kept
	return changed
}

func (p *Preferences) save(next models.UiPrefs) error {
	data, err := yaml.Marshal(next)
	if err != nil {
		return err
	}
	const header = "# UI preferences synced across browsers and devices (updated automatically).\n# Stop the container and delete this file to reset UI preferences, or edit it directly.\n"
	if err = atomicWrite(p.path, append([]byte(header), data...)); err != nil {
		return err
	}
	if !p.initialized {
		// Keep a single source of truth for both filenames on new installations.
		alias := filepath.Join(filepath.Dir(p.path), "ui-prefs.yml")
		if err = os.Symlink("ui.yml", alias); err != nil && !errors.Is(err, os.ErrExist) {
			slog.Warn("Cannot link UI preferences", "error", err)
		}
	}
	p.data = next
	p.initialized = true
	return nil
}

func (p *Preferences) Get() (models.UiPrefs, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.data
	if prune(&next) {
		if err := p.save(next); err != nil {
			slog.Warn("Cannot prune expired mutes", "error", err)
		}
	}
	return next, p.initialized
}

// OnChange sets the function that receives changed preferences. It must not call
// back. It runs under mu, which keeps the order of changes.
func (p *Preferences) OnChange(fn func(models.UiPrefs)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.onChange = fn
}

// change saves new preferences and announces them.
func (p *Preferences) change(next models.UiPrefs) error {
	prune(&next)
	if err := p.save(next); err != nil {
		return err
	}
	if p.onChange != nil {
		p.onChange(next)
	}
	return nil
}

// chatKey is the key that the client writes for a chat.
func chatKey(networkID, target string) string { return networkID + "/" + strings.ToLower(target) }

// hasChat also finds keys that were edited by hand with capital letters.
func hasChat(keys []string, networkID, target string) bool {
	return slices.ContainsFunc(keys, isChat(networkID, target))
}

func isChat(networkID, target string) func(string) bool {
	return func(key string) bool {
		network, name, _ := strings.Cut(key, "/")
		return network == networkID && strings.EqualFold(name, target)
	}
}

// IsHidden reports whether a chat is hidden from the sidebar.
func (p *Preferences) IsHidden(networkID, target string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return hasChat(p.data.Hidden, networkID, target)
}

// Hide removes a chat from the sidebar. It reports false for a protected chat
// (keepUnread), which stays.
func (p *Preferences) Hide(networkID, target string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if hasChat(p.data.KeepUnread, networkID, target) {
		return false, nil
	}
	if hasChat(p.data.Hidden, networkID, target) {
		return true, nil
	}
	next := p.data
	next.Hidden = append(slices.Clone(next.Hidden), chatKey(networkID, target))
	err := p.change(next)
	return err == nil, err
}

// Show returns a hidden chat to the sidebar.
func (p *Preferences) Show(networkID, target string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !hasChat(p.data.Hidden, networkID, target) {
		return nil
	}
	next := p.data
	next.Hidden = slices.DeleteFunc(slices.Clone(next.Hidden), isChat(networkID, target))
	return p.change(next)
}

func (p *Preferences) Update(patch config.Patch) (models.UiPrefs, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next, err := merge(p.data, patch)
	if err != nil {
		return p.data, err
	}
	err = p.change(next)
	return p.data, err
}

// Reset restores the defaults and removes both filenames, so an old
// ui-prefs.yml cannot come back on the next start.
func (p *Preferences) Reset() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	dir := filepath.Dir(p.path)
	p.path = filepath.Join(dir, "ui.yml")
	p.data = defaultPreferences()
	p.initialized = false
	return errors.Join(remove(p.path), remove(filepath.Join(dir, "ui-prefs.yml")))
}
