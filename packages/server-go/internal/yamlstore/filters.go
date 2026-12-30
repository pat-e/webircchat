package yamlstore

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"webircchat/internal/models"
	"webircchat/internal/parser"
)

const filtersName = "custom-filters.txt"

// CustomFilterFile is the API view of custom-filters.txt.
type CustomFilterFile struct {
	models.CustomFilters
	Path string `json:"path"`
}

// CustomFilters keeps the compiled rules of custom-filters.txt. The file holds
// one literal rule per line, and its content is kept verbatim.
type CustomFilters struct {
	path  string
	rules atomic.Pointer[parser.CustomFilters]
	// mu keeps the file, the rules and the order of changes in line.
	mu       sync.Mutex
	content  string
	onChange func(models.CustomFilters)
}

func loadCustomFilters(dir string) *CustomFilters {
	f := &CustomFilters{path: filepath.Join(dir, filtersName)}
	if err := seedEmpty(f.path); err != nil {
		slog.Warn("Cannot seed custom filters", "path", f.path, "error", err)
	}
	if _, err := f.Read(); err != nil {
		slog.Warn("Cannot read custom filters", "path", f.path, "error", err)
	}
	return f
}

// Rules returns the active rules.
func (f *CustomFilters) Rules() *parser.CustomFilters { return f.rules.Load() }

// OnChange sets the function that receives new rules. It must not call back.
func (f *CustomFilters) OnChange(fn func(models.CustomFilters)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onChange = fn
}

// Active returns the rules in use without reading the file.
func (f *CustomFilters) Active() models.CustomFilters {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active()
}

func (f *CustomFilters) active() models.CustomFilters {
	return models.CustomFilters{Content: f.content, Count: f.rules.Load().Count()}
}

func (f *CustomFilters) apply(content string) CustomFilterFile {
	f.content = content
	f.rules.Store(parser.ParseCustomFilters(content))
	v := f.active()
	if f.onChange != nil {
		f.onChange(v)
	}
	return CustomFilterFile{v, f.path}
}

// Read also applies changes that were made to the file by hand.
func (f *CustomFilters) Read() (CustomFilterFile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(f.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return CustomFilterFile{}, err
	}
	if content := string(data); content != f.content {
		return f.apply(content), nil
	}
	return CustomFilterFile{f.active(), f.path}, nil
}

// Save replaces the file with exactly this content and applies it.
func (f *CustomFilters) Save(content string) (CustomFilterFile, error) {
	if !utf8.ValidString(content) {
		return CustomFilterFile{}, errors.New("custom filters must be valid UTF-8")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(f.path), 0755); err != nil {
		return CustomFilterFile{}, err
	}
	if err := atomicWrite(f.path, []byte(content)); err != nil {
		return CustomFilterFile{}, err
	}
	return f.apply(content), nil
}
