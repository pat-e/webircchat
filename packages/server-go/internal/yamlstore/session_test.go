package yamlstore

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
)

func TestSession(t *testing.T) {
	files := store(t, t.TempDir())
	networks := func() ([]models.Network, error) {
		return []models.Network{
			{PublicNetwork: models.PublicNetwork{ID: "first", Host: "irc.test", Name: "First"}, Password: "private"},
			{PublicNetwork: models.PublicNetwork{ID: "second", Host: "irc.test", Name: "Second"}},
		}, nil
	}
	write(t, files.Dir, "session.yml", `networks:
 - host: IRC.TEST
   channels: [room, '#ROOM', ' &chat ', 'bad channel', 3]
 - id: first
   connected: false
   channels: ['#parted']
`)
	session, err := files.LoadSession(networks)
	if err != nil {
		t.Fatal(err)
	}
	if connected, known, channels := session.Get("first"); connected || !known || !slices.Equal(channels, []string{"#parted"}) {
		t.Fatal(connected, known, channels)
	}
	if connected, known, channels := session.Get("second"); !connected || !known || !slices.Equal(channels, []string{"#room", "&chat"}) {
		t.Fatal(connected, known, channels)
	}
	session.Update("second", true, "#ROOM", false)
	session.Update("second", true, "#joined", true)
	session.Update("second", true, "#Joined", true)
	session.Forget("first")
	path := filepath.Join(files.Dir, "session.yml")
	for deadline := time.Now().Add(3 * time.Second); ; {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "#joined") {
			if strings.Contains(string(data), "private") || strings.Contains(string(data), "first") {
				t.Fatal(string(data))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("automatic save did not run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	next, err := files.LoadSession(networks)
	if err != nil {
		t.Fatal(err)
	}
	if connected, known, channels := next.Get("second"); !connected || !known || !slices.Equal(channels, []string{"&chat", "#joined"}) {
		t.Fatal(connected, known, channels)
	}
	next.Update("first", true, "#a", true)
	if err := next.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := next.Flush(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
