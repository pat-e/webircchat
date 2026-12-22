package yamlstore

import (
	"errors"
	"log/slog"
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

type sessionRow struct {
	ID        string
	Name      string
	Host      string
	Connected bool
	Channels  []string
}

// Session records desired membership. Losing a socket must not forget channels
// that have yet to acknowledge a rejoin.
type Session struct {
	mu       sync.Mutex
	files    *Store
	networks func() ([]models.Network, error)
	rows     map[string]sessionRow
	timer    *time.Timer
	dirty    bool
}

func (s *Store) LoadSession(networks func() ([]models.Network, error)) (*Session, error) {
	saved, err := networks()
	if err != nil {
		return nil, err
	}
	session := &Session{files: s, networks: networks, rows: map[string]sessionRow{}}
	data, err := os.ReadFile(filepath.Join(s.Dir, "session.yml"))
	if errors.Is(err, os.ErrNotExist) {
		return session, nil
	}
	var doc struct{ Networks []map[string]any }
	if err == nil {
		err = yaml.Unmarshal(data, &doc)
	}
	if err != nil || doc.Networks == nil {
		slog.Warn("Cannot read session.yml. Check permissions and the networks list.", "error", err)
		return session, nil
	}
	// Reserve exact IDs first, even if a host-only entry appears earlier.
	for _, exact := range []bool{true, false} {
		for _, row := range doc.Networks {
			id, _ := row["id"].(string)
			host, _ := row["host"].(string)
			i := slices.IndexFunc(saved, func(n models.Network) bool { return n.ID == id })
			if (i >= 0) != exact {
				continue
			}
			if !exact {
				i = slices.IndexFunc(saved, func(n models.Network) bool {
					_, taken := session.rows[n.ID]
					return !taken && strings.EqualFold(n.Host, strings.TrimSpace(host))
				})
			}
			if i < 0 {
				continue
			}
			entry := sessionRow{Connected: row["connected"] != false}
			channels, _ := row["channels"].([]any)
			for _, v := range channels {
				ch, _ := v.(string)
				ch = strings.TrimSpace(ch)
				if !config.Atom(ch) {
					continue
				}
				if ch[0] != '#' && ch[0] != '&' {
					ch = "#" + ch
				}
				entry.membership(ch, true)
			}
			session.rows[saved[i].ID] = entry
		}
	}
	return session, nil
}

func (r *sessionRow) membership(ch string, join bool) {
	i := slices.IndexFunc(r.Channels, func(c string) bool { return strings.EqualFold(c, ch) })
	if join && i < 0 {
		r.Channels = append(r.Channels, ch)
	}
	if !join && i >= 0 {
		r.Channels = slices.Delete(r.Channels, i, i+1)
	}
}

func (s *Session) Get(id string) (connected, known bool, channels []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, known := s.rows[id]
	return row.Connected, known, slices.Clone(row.Channels)
}

func (s *Session) Update(id string, connected bool, channel string, joined bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.rows[id]
	row.Connected = connected
	if channel != "" {
		row.membership(channel, joined)
	}
	s.rows[id] = row
	s.schedule()
}

func (s *Session) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, id)
	s.schedule()
}

func (s *Session) schedule() {
	s.dirty = true
	if s.timer != nil {
		s.timer.Reset(300 * time.Millisecond)
		return
	}
	s.timer = time.AfterFunc(300*time.Millisecond, func() {
		if err := s.Flush(); err != nil {
			slog.Warn("Cannot save session.yml", "error", err)
		}
	})
}

func (s *Session) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if !s.dirty {
		return nil
	}
	saved, err := s.networks()
	if err != nil {
		return err
	}
	var doc struct{ Networks []sessionRow }
	for _, n := range saved {
		if row, ok := s.rows[n.ID]; ok {
			row.ID, row.Name, row.Host = n.ID, n.Name, n.Host
			doc.Networks = append(doc.Networks, row)
		}
	}
	data, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	const header = "# Active IRC session. Stop the server before editing reconnects and joined channels.\n"
	err = atomicWrite(filepath.Join(s.files.Dir, "session.yml"), append([]byte(header), data...))
	s.dirty = err != nil
	return err
}

func (s *Session) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	clear(s.rows)
	s.dirty = false
	return s.files.RemoveSession()
}
