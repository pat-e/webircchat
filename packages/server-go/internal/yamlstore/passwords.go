package yamlstore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const passwordsName = "extract-passwords.txt"

// PasswordFile is the API view of extract-passwords.txt. Content holds one
// literal password per line, which is what the settings editor displays.
type PasswordFile struct {
	Content string `json:"content"`
	Count   int    `json:"count"`
	Path    string `json:"path"`
}

func SeedExtractPasswords(configDir string) error {
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return err
	}
	return seedEmpty(filepath.Join(configDir, passwordsName))
}

// seedEmpty creates a missing text file.
func seedEmpty(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func ParseExtractPasswords(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := lines[:0]
	for _, raw := range lines {
		if strings.TrimSpace(raw) != "" {
			kept = append(kept, raw)
		}
	}
	return unique(kept)
}

func ReadExtractPasswordsFile(configDir string) (PasswordFile, error) {
	path := filepath.Join(configDir, passwordsName)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return PasswordFile{}, err
	}
	content := string(data)
	return PasswordFile{Content: content, Count: len(ParseExtractPasswords(content)), Path: path}, nil
}

func SaveExtractPasswordsFile(configDir, content string) (PasswordFile, error) {
	if !utf8.ValidString(content) {
		return PasswordFile{}, errors.New("archive passwords must be valid UTF-8")
	}
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return PasswordFile{}, err
	}
	content = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(content)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	path := filepath.Join(configDir, passwordsName)
	if err := atomicWrite(path, []byte(content)); err != nil {
		return PasswordFile{}, err
	}
	return PasswordFile{Content: content, Count: len(ParseExtractPasswords(content)), Path: path}, nil
}

func LoadExtractPasswords(configDir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, passwordsName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return ParseExtractPasswords(string(data)), nil
}

func (s *Store) ExtractPasswords() ([]string, error)         { return LoadExtractPasswords(s.Dir) }
func (s *Store) ReadExtractPasswords() (PasswordFile, error) { return ReadExtractPasswordsFile(s.Dir) }
func (s *Store) SaveExtractPasswords(content string) (PasswordFile, error) {
	return SaveExtractPasswordsFile(s.Dir, content)
}
