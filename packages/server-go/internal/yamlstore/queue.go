package yamlstore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

const queueHeader = `# Active, queued and paused XDCC transfers (updated automatically).
# Stop the container and delete this file to discard pending transfers on next start.
# While stopped, remove individual entries or edit autoResume: true or false (default).
`

type QueueEntry struct {
	ID         string `yaml:"id"`
	NetworkID  string `yaml:"networkId"`
	Channel    string `yaml:"channel"`
	Bot        string `yaml:"bot"`
	PackNumber int    `yaml:"packNumber"`
	Filename   string `yaml:"filename"`
	AutoResume bool   `yaml:"autoResume"`
}

func (s *Store) queuePath() string { return filepath.Join(s.Dir, "downloads-queue.yml") }

// LoadQueue returns os.ErrNotExist for a missing file. Any invalid entry
// rejects the whole file, so a typo cannot silently cancel a download.
func (s *Store) LoadQueue() ([]QueueEntry, error) {
	data, err := os.ReadFile(s.queuePath())
	if err != nil {
		return nil, err
	}
	var doc struct {
		Downloads []QueueEntry `yaml:"downloads"`
	}
	if err = yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Downloads == nil {
		return nil, errors.New("expected a downloads list")
	}
	seen := map[string]bool{}
	for i := range doc.Downloads {
		e := &doc.Downloads[i]
		if e.ID == "" {
			e.ID = uuid.NewString()
		}
		if !config.Atom(e.ID) || !config.Atom(e.NetworkID) || !config.Atom(e.Bot) || e.Channel != "" && !config.Atom(e.Channel) || e.PackNumber < 0 {
			return nil, fmt.Errorf("invalid download %d", i+1)
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("duplicate transfer ID %s", e.ID)
		}
		seen[e.ID] = true
	}
	return doc.Downloads, nil
}

func (s *Store) SaveQueue(transfers []models.Transfer) error {
	entries := make([]QueueEntry, len(transfers))
	for i, t := range transfers {
		entries[i] = QueueEntry{t.ID, t.NetworkID, t.Channel, t.Bot, t.PackNumber, t.Filename, t.AutoResume}
	}
	data, err := yaml.Marshal(map[string]any{"downloads": entries})
	if err != nil {
		return err
	}
	return atomicWrite(s.queuePath(), append([]byte(queueHeader), data...))
}

func (s *Store) RemoveQueue() error { return remove(s.queuePath()) }
