package yamlstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

type Store struct {
	Dir, Root string
	UI        *Preferences
	Filters   *CustomFilters
}

func Open(dir, root string) (*Store, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	s := &Store{Dir: dir, Root: root}
	for _, name := range []string{"presets.yml", "presets_manual.yml", "request-rules.yml"} {
		if err := s.seed(name); err != nil {
			slog.Warn("Cannot seed YAML", "name", name, "error", err)
		}
	}
	if err := SeedExtractPasswords(dir); err != nil {
		slog.Warn("Cannot seed archive passwords", "path", filepath.Join(dir, passwordsName), "error", err)
	}
	s.Filters = loadCustomFilters(dir)
	s.UI = loadPreferences(dir)
	return s, nil
}

func remove(path string) error {
	if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// ResetManualPresets removes custom presets. It keeps presets.yml and restores
// the shipped copy only if the file is missing.
func (s *Store) ResetManualPresets() error {
	if _, err := os.Stat(filepath.Join(s.Dir, "presets.yml")); errors.Is(err, os.ErrNotExist) {
		if err = s.seed("presets.yml"); err != nil {
			return err
		}
	}
	return remove(filepath.Join(s.Dir, "presets_manual.yml"))
}

// RemoveSession deletes the snapshot of connected networks and channels.
func (s *Store) RemoveSession() error { return remove(filepath.Join(s.Dir, "session.yml")) }

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".webircchat-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (s *Store) seed(name string) error {
	path := filepath.Join(s.Dir, name)
	current, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		data, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil {
			return err
		}
		return atomicWrite(path, data)
	}
	if err != nil {
		return err
	}
	var doc map[string]any
	if yaml.Unmarshal(current, &doc) != nil || doc["includeBuiltIn"] != true {
		return nil
	}
	switch name {
	case "request-rules.yml":
		rules, ok := doc["rules"].([]any)
		if !ok || len(rules) != 0 {
			return nil
		}
	case "presets.yml":
		manual := filepath.Join(s.Dir, "presets_manual.yml")
		if _, err := os.Stat(manual); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		presets, ok := doc["presets"].([]any)
		if _, exists := doc["presets"]; exists && !ok {
			return errors.New("expected a presets list")
		}
		defaults, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil {
			return err
		}
		// Persist overrides first so an interrupted migration never loses entries.
		if len(presets) > 0 {
			data, err := yaml.Marshal(map[string]any{"includeDefaults": true, "presets": presets})
			if err != nil {
				return err
			}
			if err = atomicWrite(manual, data); err != nil {
				return err
			}
		}
		return atomicWrite(path, defaults)
	default:
		return nil
	}
	data, err := os.ReadFile(filepath.Join(s.Root, name))
	if err != nil {
		return err
	}
	return atomicWrite(path, data)
}

func (s *Store) document(name string, warnings *[]string) map[string]any {
	path := filepath.Join(s.Dir, name)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if name == "presets_manual.yml" {
			return nil
		}
		path = filepath.Join(s.Root, name)
		data, err = os.ReadFile(path)
	}
	var doc map[string]any
	if err != nil || yaml.Unmarshal(data, &doc) != nil || doc == nil {
		*warnings = append(*warnings, "Cannot read or parse "+path+". Check file permissions and YAML syntax.")
		return nil
	}
	return doc
}

// Validate each entry independently. Use JSON field names and types rather
// than YAML's implicit coercion of strings such as "yes" into booleans.
func entries[T any](doc map[string]any, key, path string, warnings *[]string, visit func(*T, map[string]any) bool) {
	raw, ok := doc[key]
	if !ok {
		return
	}
	list, ok := raw.([]any)
	if !ok {
		*warnings = append(*warnings, path+": "+key+" must be a list.")
		return
	}
	for i, item := range list {
		fields, ok := item.(map[string]any)
		var v T
		data, err := json.Marshal(fields)
		if !ok || err != nil || json.Unmarshal(data, &v) != nil || !visit(&v, fields) {
			*warnings = append(*warnings, fmt.Sprintf("%s: skipped %s %d (invalid entry).", path, strings.TrimSuffix(key, "s"), i+1))
		}
	}
}

func put[T any](list *[]T, indices map[string]int, id string, v T) {
	if i, ok := indices[id]; ok {
		(*list)[i] = v
		return
	}
	indices[id] = len(*list)
	*list = append(*list, v)
}

type PresetList struct {
	Presets         []models.NetworkPreset `json:"presets"`
	IncludeDefaults bool                   `json:"includeDefaults"`
	ManualPath      string                 `json:"manualPath"`
	ConfigPath      string                 `json:"configPath"`
	Warning         string                 `json:"warning,omitempty"`
}

func (s *Store) Presets() PresetList {
	out := PresetList{Presets: []models.NetworkPreset{}, IncludeDefaults: true, ManualPath: filepath.Join(s.Dir, "presets_manual.yml"), ConfigPath: filepath.Join(s.Dir, "presets.yml")}
	var warnings []string
	indices := map[string]int{}
	for _, path := range []string{out.ConfigPath, out.ManualPath} {
		doc := s.document(filepath.Base(path), &warnings)
		builtIn := path == out.ConfigPath
		if !builtIn {
			flag, ok := doc["includeDefaults"]
			if !ok {
				flag, ok = doc["includeBuiltIn"]
			}
			if ok {
				if b, valid := flag.(bool); valid {
					out.IncludeDefaults = b
					if !b {
						clear(indices)
						out.Presets = []models.NetworkPreset{}
					}
				} else {
					warnings = append(warnings, path+": includeDefaults must be true or false.")
				}
			}
		}
		entries(doc, "presets", path, &warnings, func(p *models.NetworkPreset, fields map[string]any) bool {
			if !config.Line(p.Name) || !config.Line(p.Language) || !config.Atom(p.Host) {
				return false
			}
			p.Name = strings.TrimSpace(p.Name)
			p.Language = strings.TrimSpace(p.Language)
			if p.Name == "" {
				return false
			}
			if _, ok := fields["language"]; ok && p.Language == "" {
				return false
			}
			for _, k := range []string{"tls", "rejectUnauthorized", "autoJoin"} {
				if v, ok := fields[k]; ok && v == nil {
					return false
				}
			}
			for _, ch := range p.AutoJoin {
				if !config.Atom(ch) {
					return false
				}
			}
			if _, ok := fields["tls"]; !ok {
				p.TLS = true
			}
			if _, ok := fields["port"]; !ok {
				p.Port = 6667
				if p.TLS {
					p.Port = 6697
				}
			}
			if p.Port < 1 || p.Port > 65535 {
				return false
			}
			p.ID = fmt.Sprintf("%s:%d", strings.ToLower(p.Host), p.Port)
			p.BuiltIn = builtIn
			put(&out.Presets, indices, p.ID, *p)
			return true
		})
	}
	out.Warning = strings.Join(warnings, " ")
	return out
}

type RuleList struct {
	Rules      []models.ChannelRequestRule `json:"rules"`
	ConfigPath string                      `json:"configPath"`
	Warning    string                      `json:"warning,omitempty"`
}

func (s *Store) Rules() RuleList {
	out := RuleList{Rules: []models.ChannelRequestRule{}, ConfigPath: filepath.Join(s.Dir, "request-rules.yml")}
	indices := map[string]int{}
	var warnings []string
	doc := s.document("request-rules.yml", &warnings)
	entries(doc, "rules", out.ConfigPath, &warnings, func(r *models.ChannelRequestRule, fields map[string]any) bool {
		for _, v := range []*string{&r.Host, &r.AnnounceChannel, &r.RequestChannel, &r.CommandPrefix, &r.SSLCommandPrefix, &r.Note} {
			if !config.Line(*v) {
				return false
			}
			*v = strings.TrimSpace(*v)
		}
		if !config.Atom(r.AnnounceChannel) || len(r.AnnounceChannel) < 2 || !strings.ContainsAny(r.AnnounceChannel[:1], "#&+!") || !config.Atom(r.RequestChannel) || r.CommandPrefix == "" {
			return false
		}
		if v, ok := fields["host"]; ok && v == nil {
			return false
		}
		if _, ok := fields["sslCommandPrefix"]; ok && r.SSLCommandPrefix == "" {
			return false
		}
		if _, ok := fields["note"]; ok && r.Note == "" {
			return false
		}
		if r.Note == "" {
			r.Note = fmt.Sprintf("Packs announced in %s are requested manually in %s using %s.", r.AnnounceChannel, r.RequestChannel, r.CommandPrefix)
		}
		r.ID = strings.ToLower(r.Host + "|" + r.AnnounceChannel)
		put(&out.Rules, indices, r.ID, *r)
		return true
	})
	out.Warning = strings.Join(warnings, " ")
	return out
}
