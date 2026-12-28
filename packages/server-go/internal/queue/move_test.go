package queue

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"webircchat/internal/dcc"
	"webircchat/internal/models"
)

// blockMove replaces the download directory with a file, as if its share had
// gone away. Nothing can be moved there until unblock is called.
func (f *fixture) blockMove() (unblock func()) {
	f.t.Helper()
	check(f.t, os.RemoveAll(f.conf.DownloadDir))
	check(f.t, os.WriteFile(f.conf.DownloadDir, nil, 0644))
	return func() { check(f.t, os.Remove(f.conf.DownloadDir)) }
}

// failMove downloads a whole file that cannot be moved.
func (f *fixture) failMove(b bot, name, data string) (id string, unblock func()) {
	f.t.Helper()
	id = f.add(5).ID
	b.offer("SEND", name, len(data))
	peer := b.accept()
	f.reach(id, "downloading")
	unblock = f.blockMove()
	_, err := peer.Write([]byte(data))
	check(f.t, err)
	f.reach(id, "failed")
	f.calls()
	return id, unblock
}

func (f *fixture) finished(id, name, data string) {
	f.t.Helper()
	v := f.reach(id, "completed")
	if v.FileComplete || v.IncompletePath != nil || *v.LocalPath != filepath.Join(f.conf.DownloadDir, name) || v.Error != nil || content(f.t, *v.LocalPath) != data {
		f.t.Fatalf("%+v", v)
	}
	if left, _ := os.ReadDir(f.conf.IncompleteDir); len(left) != 0 {
		f.t.Fatal(left)
	}
	if calls := f.calls(); strings.Contains(calls, "xdcc") || strings.Contains(calls, "CTCP") {
		f.t.Fatal("asked the bot: " + calls)
	}
}

func TestFailedMoveRetriesOnlyTheMove(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"retryCount": 2})
	id := f.add(5).ID
	f.calls()
	b.offer("SEND", "film.mkv", 4)
	peer := b.accept()
	f.reach(id, "downloading")
	unblock := f.blockMove()
	peer.Write([]byte("film"))
	v := f.reach(id, "failed")
	if v.Retries != 2 || !v.FileComplete || !strings.HasPrefix(*v.Error, "Cannot move to downloads: ") {
		t.Fatalf("%+v", v)
	}
	if got := content(t, f.conf.IncompleteDir, "film.mkv"); got != "film" {
		t.Fatal(got)
	}
	events, calls := f.fake.take()
	if calls != "started Bot" { // Neither "xdcc cancel" nor another request.
		t.Fatal(calls)
	}
	if !strings.Contains(events, dcc.Moving) {
		t.Fatal(events)
	}
	b.l.Close()
	f.fake.setReady(false) // The move does not need IRC.
	unblock()
	_, err := f.Retry(id)
	check(t, err)
	f.finished(id, "film.mkv", "film")
}

func TestMoveSurvivesRestart(t *testing.T) {
	for name, autoResume := range map[string]bool{"interrupted": false, "auto-resume": true} {
		t.Run(name, func(t *testing.T) {
			f, b := ready(t)
			f.settings(map[string]any{"retryCount": 0})
			id, unblock := f.failMove(b, "film.mkv", "film")
			f.fake.setReady(false)
			f.restart()
			if v := f.get(id); v.Status != "failed" || !v.FileComplete {
				t.Fatalf("%+v", v)
			}
			// This is the state that a crash during the move leaves behind.
			v := f.get(id)
			v.Status, v.StatusMessage, v.AutoResume = "downloading", dcc.Moving, autoResume
			f.Close()
			check(t, f.db.SaveTransfer(v))
			check(t, f.files.SaveQueue([]models.Transfer{v}))
			check(t, f.db.Close())
			unblock()
			f.open()
			f.finished(id, "film.mkv", "film")
		})
	}
}

func TestPausedMoveStaysPaused(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"retryCount": 5})
	f.setRetryDelay(1e12)
	id := f.add(5).ID
	b.offer("SEND", "film.mkv", 4)
	peer := b.accept()
	f.reach(id, "downloading")
	unblock := f.blockMove()
	peer.Write([]byte("film"))
	f.until("retry", func() bool { return f.get(id).Retries == 1 })
	f.calls()
	// An offer must not go to a transfer that has its file already.
	b.offer("SEND", "other.bin", 3)
	if v := f.get(id); v.Filename != "film.mkv" || v.Status != "queued" {
		t.Fatalf("%+v", v)
	}
	_, err := f.Pause(id)
	check(t, err)
	unblock()
	f.restart()
	f.Tick()
	if v := f.get(id); v.Status != "paused" || !v.FileComplete {
		t.Fatalf("%+v", v)
	}
	_, err = f.Resume(id)
	check(t, err)
	f.finished(id, "film.mkv", "film")
}

func TestChangedFileIsDownloadedAgain(t *testing.T) {
	for name, change := range map[string]func(path string) error{
		"truncated": func(path string) error { return os.Truncate(path, 0) },
		"missing":   os.Remove,
	} {
		t.Run(name, func(t *testing.T) {
			f, b := ready(t)
			f.settings(map[string]any{"retryCount": 0})
			id, unblock := f.failMove(b, "film.mkv", "film")
			unblock()
			check(t, change(filepath.Join(f.conf.IncompleteDir, "film.mkv")))
			_, err := f.Retry(id)
			check(t, err)
			f.awaitCall("Bot: xdcc send #5")
			f.calls()
			b.send("film.mkv", []byte("FILM"))
			f.finished(id, "film.mkv", "FILM")
		})
	}
}

// Another download of the same name replaces the file, so the first transfer
// must not move that one.
func TestOverwrittenFileIsNotMoved(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"retryCount": 0})
	id, unblock := f.failMove(b, "film.mkv", "film")
	unblock()
	other := f.add(6).ID
	b.offer("SEND", "film.mkv", 4)
	b.accept()
	f.reach(other, "downloading")
	if v := f.get(id); v.FileComplete {
		t.Fatalf("%+v", v)
	}
}

func TestMoveOfDirectOffer(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"retryCount": 0, "autoAcceptPolicy": "all"})
	b.offer("SEND", "film.mkv", 4)
	peer := b.accept()
	id := f.Transfers()[0].ID
	f.reach(id, "downloading")
	unblock := f.blockMove()
	peer.Write([]byte("film"))
	f.reach(id, "failed")
	unblock()
	f.calls()
	_, err := f.Retry(id)
	check(t, err)
	f.finished(id, "film.mkv", "film")
}

// Turning extraction on before the retry sends the file there instead.
func TestMoveRetryExtracts(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"retryCount": 0})
	id, unblock := f.failMove(b, "x.tar", string(tarball(t, "a.txt", "b.txt")))
	f.settings(map[string]any{"autoExtract": true, "deleteArchiveAfterExtract": true})
	unblock()
	_, err := f.Retry(id)
	check(t, err)
	v := f.reach(id, "completed")
	if v.FileComplete || v.IncompletePath != nil || f.downloads() != "x x/a.txt x/b.txt" {
		t.Fatalf("%+v %s", v, f.downloads())
	}
}

func TestStartupRemovesUnfinishedCopies(t *testing.T) {
	f := setup(t)
	stale := filepath.Join(f.conf.DownloadDir, ".webircchat-tmp-OLD-1")
	check(t, os.MkdirAll(filepath.Join(stale, "sub"), 0755))
	f.restart()
	f.until("cleanup", func() bool {
		_, err := os.Stat(stale)
		return errors.Is(err, os.ErrNotExist)
	})
}
