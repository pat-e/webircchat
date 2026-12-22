package yamlstore

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const passwordsHeader = `# Archive passwords tried in order during automatic extraction.
# Changes apply to the next archive. Quote entries that contain YAML syntax,
# for example "#secret" or "yes: no".
`

// PasswordFile is the API view of extract-passwords.yml. Content holds one
// literal password per line, which is what the settings editor displays.
type PasswordFile struct {
	Content string `json:"content"`
	Count   int    `json:"count"`
	Path    string `json:"path"`
}

func (s *Store) passwordsPath() string { return filepath.Join(s.Dir, "extract-passwords.yml") }

func parsePasswords(text string) []string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	lines := strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			kept = append(kept, line)
		}
	}
	return unique(kept)
}

// ExtractPasswords returns the passwords in the order they are tried.
func (s *Store) ExtractPasswords() ([]string, error) {
	data, err := os.ReadFile(s.passwordsPath())
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Decode nodes, not strings, so 007 or null keep their literal spelling.
	var doc struct {
		Passwords yaml.Node `yaml:"passwords"`
	}
	if err = yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %w", s.passwordsPath(), err)
	}
	list := doc.Passwords
	if list.IsZero() || list.Tag == "!!null" {
		return []string{}, nil
	}
	if list.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s: passwords must be a list", s.passwordsPath())
	}
	values := []string{}
	for _, item := range list.Content {
		if item.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("%s: line %d is not a password. Quote it if it contains YAML syntax", s.passwordsPath(), item.Line)
		}
		if strings.TrimSpace(item.Value) != "" {
			values = append(values, item.Value)
		}
	}
	return unique(values), nil
}

func (s *Store) passwordFile(list []string) PasswordFile {
	content := strings.Join(list, "\n")
	if content != "" {
		content += "\n"
	}
	return PasswordFile{Content: content, Count: len(list), Path: s.passwordsPath()}
}

func (s *Store) ReadExtractPasswords() (PasswordFile, error) {
	list, err := s.ExtractPasswords()
	return s.passwordFile(list), err
}

func (s *Store) SaveExtractPasswords(content string) (PasswordFile, error) {
	list := parsePasswords(content)
	data, err := yaml.Marshal(map[string][]string{"passwords": list})
	if err == nil {
		err = atomicWrite(s.passwordsPath(), append([]byte(passwordsHeader), data...))
	}
	return s.passwordFile(list), err
}

// seedExtractPasswords creates the file once and imports v1's plain text list.
func (s *Store) seedExtractPasswords() error {
	if _, err := os.Stat(s.passwordsPath()); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	legacy, err := os.ReadFile(filepath.Join(s.Dir, "extract-passwords.txt"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	saved, err := s.SaveExtractPasswords(string(legacy))
	if err == nil && saved.Count > 0 {
		slog.Info("Imported extract-passwords.txt", "count", saved.Count, "path", saved.Path)
	}
	return err
}
