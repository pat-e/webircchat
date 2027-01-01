// Package queue requests XDCC packs, receives them and extracts archives. It
// persists transfers in SQLite and mirrors pending ones to downloads-queue.yml.
package queue

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/dcc"
	"webircchat/internal/debuglog"
	"webircchat/internal/models"
	"webircchat/internal/parser"
	"webircchat/internal/yamlstore"
)

// IRC is the part of the IRC service the queue needs. Connect can wait for a
// connection worker, and the worker calls the queue, so never call Connect while
// holding the queue's lock. The other methods return promptly.
type IRC interface {
	Ready(networkID, target string) bool
	Connect(networkID string) error
	Join(networkID, channel string) error
	// Say and CTCP send a private message without adding it to the history.
	Say(networkID, nick, text string) error
	CTCP(networkID, nick, text string) error
	OnTransferStarted(networkID, bot string)
	// OnTransferCompleted closes the chat of a bot that is done.
	OnTransferCompleted(networkID, bot string)
}

// Request describes packs to queue. Paste sources leave NetworkID empty to use
// the first network URL in the text.
type Request struct {
	NetworkID, Channel, Bot, Filename string
	PackNumber                        int
	SSL                               bool // request SSEND
}

type Queue struct {
	Debug *debuglog.Logger
	// ChatCloseDelay lets the last notices of a bot arrive before its chat closes.
	// Set it before use.
	ChatCloseDelay time.Duration

	db     *db.DB
	files  *yamlstore.Store
	irc    IRC
	alerts *alerts.Manager
	push   models.Push
	dcc    *dcc.Manager

	retryDelay time.Duration
	ctx        context.Context
	stopAll    context.CancelFunc
	wg         sync.WaitGroup

	mu        sync.Mutex
	items     []models.Transfer
	offers    []models.PendingDccOffer
	live      map[string]*live
	extracted chan struct{} // closed when the last queued extraction is done
	dirty     bool
	unsent    []unsent
	quiet     map[string]time.Time // until when bots may confirm a stop
	expected  []*expectation
	closing   map[string]*time.Timer // bot chats that are about to close
}

// New restores the queue and starts it. Call Close to stop all transfers.
func New(d *db.DB, files *yamlstore.Store, irc IRC, a *alerts.Manager, push models.Push, receiver *dcc.Manager) (*Queue, error) {
	q := &Queue{db: d, files: files, irc: irc, alerts: a, push: push, dcc: receiver, Debug: receiver.Debug, retryDelay: 6 * time.Second, ChatCloseDelay: 5 * time.Second,
		closing: map[string]*time.Timer{}, offers: []models.PendingDccOffer{}, live: map[string]*live{}, quiet: map[string]time.Time{}, extracted: make(chan struct{})}
	close(q.extracted)
	var err error
	if q.items, err = d.Transfers(); err != nil {
		return nil, err
	}
	if err = q.restore(); err != nil {
		return nil, err
	}
	q.ctx, q.stopAll = context.WithCancel(context.Background())
	q.recoverFiles()
	q.wg.Go(q.run)
	return q, nil
}

func pending(t models.Transfer) bool {
	switch t.Status {
	case "queued", "paused", "requesting", "waiting_bot", "downloading":
		return true
	}
	return false
}

func now() int64 { return time.Now().UnixMilli() }

func newTransfer(e yamlstore.QueueEntry) models.Transfer {
	return models.Transfer{ID: e.ID, NetworkID: e.NetworkID, Channel: e.Channel, Bot: e.Bot, PackNumber: e.PackNumber,
		Filename: e.Filename, AutoResume: e.AutoResume, Status: "queued", CreatedAt: now(), UpdatedAt: now()}
}

// restore applies edits made to downloads-queue.yml while the server was
// stopped. An unreadable file pauses pending transfers and stays unchanged.
func (q *Queue) restore() error {
	entries, err := q.files.LoadQueue()
	missing := errors.Is(err, os.ErrNotExist)
	invalid := err != nil && !missing
	if invalid {
		slog.Warn("Cannot read downloads-queue.yml. Pausing pending downloads.", "error", err)
	}
	saved, err := q.db.QueueSaved()
	if err != nil {
		return err
	}
	networks, err := q.db.Networks()
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, t := range q.items {
		known[t.ID] = true
	}
	byID := map[string]yamlstore.QueueEntry{}
	for _, e := range entries {
		byID[e.ID] = e
		exists := slices.ContainsFunc(networks, func(n models.Network) bool { return n.ID == e.NetworkID })
		if !known[e.ID] && exists && e.PackNumber > 0 {
			q.items = append(q.items, newTransfer(e))
		}
	}
	for i, t := range q.items {
		if t.Status == "extracting" {
			t.Status, t.StatusMessage = "completed", "Completed (extraction interrupted on restart)"
			t.SpeedBps, t.ETASeconds = 0, nil
			if t.CompletedAt == nil {
				at := now()
				t.CompletedAt = &at
			}
		} else if pending(t) {
			entry, listed := byID[t.ID]
			t.AutoResume = entry.AutoResume
			switch {
			case missing && saved:
				t.Status, t.StatusMessage = "cancelled", "Cleared (downloads-queue.yml removed)"
			case !missing && !invalid && !listed:
				t.Status, t.StatusMessage = "cancelled", "Removed from downloads-queue.yml"
			case t.AutoResume, t.FileComplete && t.Status != "paused":
				// Only the move to the download directory is left.
				t.Status, t.StatusMessage = "queued", ""
			default:
				t.Status, t.StatusMessage = "paused", "Paused after restart — click Resume to continue"
			}
			t.SpeedBps, t.ETASeconds, t.QueuePosition, t.Error = 0, nil, nil, nil
		}
		if known[t.ID] && t == q.items[i] {
			continue
		}
		t.UpdatedAt = now()
		if err = q.db.SaveTransfer(t); err != nil {
			return err
		}
		q.items[i] = t
	}
	queue := q.pending()
	added := slices.ContainsFunc(queue, func(t models.Transfer) bool { return !known[t.ID] })
	if invalid || saved && !missing && !added && len(entries) == len(queue) {
		return nil // Keep comments in a file that is still accurate.
	}
	if err = q.files.SaveQueue(queue); err != nil {
		slog.Warn("Cannot save downloads-queue.yml", "error", err)
		return nil
	}
	if !saved {
		return q.db.MarkQueueSaved()
	}
	return nil
}

func (q *Queue) pending() []models.Transfer {
	return slices.DeleteFunc(slices.Clone(q.items), func(t models.Transfer) bool { return !pending(t) })
}

// unlock writes downloads-queue.yml once per operation if it is out of date.
func (q *Queue) unlock() {
	defer q.mu.Unlock()
	if !q.dirty {
		return
	}
	if err := q.files.SaveQueue(q.pending()); err != nil {
		slog.Warn("Cannot save downloads-queue.yml", "error", err)
		return
	}
	q.dirty = false
}

func (q *Queue) index(id string) (int, error) {
	i := slices.IndexFunc(q.items, func(t models.Transfer) bool { return t.ID == id })
	if i < 0 {
		return i, errors.New("Unknown transfer")
	}
	return i, nil
}

func (q *Queue) update(i int, change func(*models.Transfer)) error {
	t := q.items[i]
	change(&t)
	t.UpdatedAt = now()
	if err := q.db.SaveTransfer(t); err != nil {
		return err
	}
	old := q.items[i]
	q.items[i] = t
	if t.Status != "completed" {
		delete(q.closing, botKey(t.NetworkID, t.Bot))
	}
	if pending(old) != pending(t) || old.Filename != t.Filename || old.AutoResume != t.AutoResume {
		q.dirty = true
	}
	q.push("transfer_update", t)
	return nil
}

// change runs one operation on a transfer and returns the result.
func (q *Queue) change(id string, fn func(i int) error) (models.Transfer, error) {
	q.mu.Lock()
	defer q.unlock()
	i, err := q.index(id)
	if err == nil {
		err = fn(i)
	}
	if err != nil {
		return models.Transfer{}, err
	}
	return q.items[i], nil
}

func (q *Queue) Transfers() []models.Transfer {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]models.Transfer{}, q.items...)
}

func (q *Queue) Transfer(id string) (models.Transfer, error) {
	return q.change(id, func(int) error { return nil })
}

func (q *Queue) Offers() []models.PendingDccOffer {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]models.PendingDccOffer{}, q.offers...)
}

// connect opens the network and joins the channel if already connected.
func (q *Queue) connect(networkID, channel string) error {
	if err := q.irc.Connect(networkID); err != nil {
		return err
	}
	if channel != "" && q.irc.Ready(networkID, "") {
		return q.irc.Join(networkID, channel)
	}
	return nil
}

func validate(r Request) error {
	if !config.Atom(r.Bot) || r.Channel != "" && !config.Atom(r.Channel) || !config.Line(r.Filename) {
		return errors.New("invalid transfer")
	}
	if r.PackNumber < 1 || int64(r.PackNumber) > 1<<53-1 {
		return errors.New("Invalid pack")
	}
	return nil
}

// Enqueue connects the network and queues one pack.
func (q *Queue) Enqueue(r Request) (models.Transfer, error) {
	if err := validate(r); err != nil {
		return models.Transfer{}, err
	}
	if err := q.connect(r.NetworkID, r.Channel); err != nil {
		return models.Transfer{}, err
	}
	q.mu.Lock()
	defer q.unlock()
	t, err := q.add(r)
	if err != nil {
		return t, err
	}
	q.tick()
	return q.items[len(q.items)-1], nil
}

// Request queues a pack for the /xdcc command.
func (q *Queue) Request(networkID, channel, bot string, pack int) error {
	_, err := q.Enqueue(Request{NetworkID: networkID, Channel: channel, Bot: bot, PackNumber: pack})
	return err
}

func (q *Queue) add(r Request) (models.Transfer, error) {
	if _, err := q.db.Network(r.NetworkID); err != nil {
		return models.Transfer{}, err
	}
	t := newTransfer(yamlstore.QueueEntry{ID: uuid.NewString(), NetworkID: r.NetworkID, Channel: r.Channel, Bot: r.Bot,
		PackNumber: r.PackNumber, Filename: strings.TrimSpace(r.Filename)})
	if r.PackNumber > 0 {
		name, size, err := q.db.PackInfo(r.NetworkID, r.Bot, r.PackNumber)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return t, err
		}
		t.Filename = cmp.Or(t.Filename, name)
		if size != nil && *size > 0 {
			t.TotalBytes = size
		}
	}
	if err := q.db.SaveTransfer(t); err != nil {
		return t, err
	}
	q.items = append(q.items, t)
	q.dirty = true
	delete(q.closing, botKey(t.NetworkID, t.Bot))
	q.state(t.ID).ssl = r.SSL
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", t.NetworkID, "enqueued %s #%d id=%s", t.Bot, t.PackNumber, t.ID)
	}
	q.irc.OnTransferStarted(t.NetworkID, t.Bot)
	q.push("transfer_update", t)
	return t, nil
}

// addOffered queues a file that a bot already offered.
func (q *Queue) addOffered(o dcc.Offer) (models.Transfer, error) {
	t, err := q.add(Request{NetworkID: o.NetworkID, Bot: o.Bot, Filename: o.Filename})
	if err == nil {
		q.state(t.ID).offer = &o
	}
	return t, err
}

// Import saves networks from irc:// URLs and queues every XDCC request in the
// text. Filename applies only if there is exactly one request.
func (q *Queue) Import(text string, r Request) ([]models.Transfer, error) {
	paste := parser.ParseSmartPaste(text, r.Bot)
	for _, p := range paste.Requests {
		if err := validate(Request{Channel: r.Channel, Bot: p.Bot, PackNumber: p.PackNumber, Filename: r.Filename}); err != nil {
			return nil, err
		}
	}
	if r.NetworkID != "" {
		if _, err := q.db.Network(r.NetworkID); err != nil {
			return nil, err
		}
	} else if len(paste.URLs) == 0 && len(paste.Requests) > 0 {
		return nil, errors.New("Select a network")
	}
	for _, url := range paste.URLs {
		id, err := q.saveNetwork(url)
		if err != nil {
			return nil, err
		}
		r.NetworkID = cmp.Or(r.NetworkID, id)
		if r.NetworkID == id && r.Channel == "" && len(url.Channels) > 0 {
			r.Channel = url.Channels[0]
		}
		if err = q.irc.Connect(id); err != nil {
			return nil, err
		}
		for _, channel := range url.Channels {
			if (r.NetworkID != id || r.Channel != channel) && q.irc.Ready(id, "") {
				if err = q.irc.Join(id, channel); err != nil {
					return nil, err
				}
			}
		}
	}
	if r.NetworkID != "" {
		if err := q.connect(r.NetworkID, r.Channel); err != nil {
			return nil, err
		}
	}
	q.mu.Lock()
	defer q.unlock()
	for _, p := range paste.Requests {
		next := Request{NetworkID: r.NetworkID, Channel: r.Channel, Bot: p.Bot, PackNumber: p.PackNumber, SSL: p.SSL}
		if len(paste.Requests) == 1 {
			next.Filename = r.Filename
		}
		if _, err := q.add(next); err != nil {
			return nil, err
		}
	}
	q.tick()
	return append([]models.Transfer{}, q.items[len(q.items)-len(paste.Requests):]...), nil
}

func (q *Queue) saveNetwork(url parser.ParsedIrcURL) (string, error) {
	networks, err := q.db.Networks()
	if err != nil {
		return "", err
	}
	id, join := "", []string{}
	for _, n := range networks {
		if strings.EqualFold(n.Host, url.Host) && n.Port == url.Port && n.TLS == url.TLS {
			id, join = n.ID, n.AutoJoin
			break
		}
	}
	for _, channel := range url.Channels {
		if !slices.Contains(join, channel) {
			join = append(join, channel)
		}
	}
	patch, err := config.Fields(map[string]any{"host": url.Host, "port": url.Port, "tls": url.TLS, "autoJoin": join, "autoConnect": true})
	if err != nil {
		return "", err
	}
	n, err := q.db.SaveNetwork(id, patch)
	return n.ID, err
}

func (q *Queue) Pause(id string) (models.Transfer, error) {
	return q.change(id, func(i int) error {
		err := q.stop(i, "paused", "Paused")
		q.tick()
		return err
	})
}

func (q *Queue) Cancel(id string) (models.Transfer, error) {
	return q.change(id, func(i int) error {
		err := errors.Join(q.stop(i, "cancelled", "Cancelled"), q.alerts.ResolveByKey("xdcc:"+id, "Cancelled"))
		q.tick()
		return err
	})
}

// stop ends a pending transfer and tells the bot. The partial file stays.
func (q *Queue) stop(i int, status, message string) error {
	old := q.items[i]
	if !pending(old) || old.Status == status {
		return nil
	}
	if err := q.update(i, func(t *models.Transfer) {
		t.Status, t.StatusMessage = status, message
		t.PlainFallback = false
		t.SpeedBps, t.ETASeconds, t.QueuePosition = 0, nil, nil
	}); err != nil {
		return err
	}
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", old.NetworkID, "%s %s #%d", status, old.Bot, old.PackNumber)
	}
	l := q.state(old.ID)
	l.activeOffer = nil
	if l.promptID != "" {
		q.reject(func(o models.PendingDccOffer) bool { return o.ID == l.promptID })
		l.promptID = ""
	}
	if l.receive != nil {
		l.receive()
	}
	l.offer, l.retryAt, l.plain = nil, time.Time{}, false
	if status == "cancelled" {
		l.ssl = false
	}
	switch {
	case !busy(old) || old.FileComplete: // The bot has nothing left to do.
	case old.Status == "downloading" && q.shared(old):
		// Closing the connection ends this download alone.
		q.quiet[botKey(old.NetworkID, old.Bot)] = time.Now().Add(farewellTime)
	default:
		command := "xdcc cancel"
		if old.Status == "waiting_bot" {
			command = "xdcc remove"
		}
		q.unsent = append(q.unsent, unsent{transfer: q.items[i], command: command})
		q.settle()
	}
	return nil
}

func (q *Queue) Resume(id string) (models.Transfer, error) {
	var resumed []models.Transfer
	t, err := q.change(id, func(i int) (err error) {
		resumed, err = q.resume(i, resumed)
		return err
	})
	if err != nil {
		return t, err
	}
	return q.wake(id, resumed)
}

func (q *Queue) ResumeAll() error {
	resumed, err := q.resumeAll()
	err = errors.Join(err, q.connectAll(resumed))
	q.Tick()
	return err
}

// wake connects requeued transfers, starts what it can and returns the result.
func (q *Queue) wake(id string, requeued []models.Transfer) (models.Transfer, error) {
	err := q.connectAll(requeued)
	t, changeErr := q.change(id, func(int) error {
		q.tick()
		return nil
	})
	return t, errors.Join(err, changeErr)
}

func (q *Queue) resumeAll() (resumed []models.Transfer, err error) {
	q.mu.Lock()
	defer q.unlock()
	for i := range q.items {
		if resumed, err = q.resume(i, resumed); err != nil {
			break
		}
	}
	return resumed, err
}

func (q *Queue) resume(i int, resumed []models.Transfer) ([]models.Transfer, error) {
	if q.items[i].Status != "paused" {
		return resumed, nil
	}
	err := q.update(i, func(t *models.Transfer) { t.Status, t.StatusMessage, t.Error = "queued", "", nil })
	if err == nil {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", q.items[i].NetworkID, "resumed %s #%d", q.items[i].Bot, q.items[i].PackNumber)
		}
	}
	return append(resumed, q.items[i]), err
}

// connectAll opens each network and channel of the resumed transfers once.
func (q *Queue) connectAll(items []models.Transfer) error {
	type place struct{ network, channel string }
	seen := map[place]bool{}
	for _, t := range items {
		if p := (place{t.NetworkID, ""}); !seen[p] {
			seen[p] = true
			if err := q.irc.Connect(t.NetworkID); err != nil {
				return err
			}
		}
		if p := (place{t.NetworkID, strings.ToLower(t.Channel)}); !seen[p] {
			// Without a connection this does nothing. Registration joins the
			// channels of queued transfers.
			seen[p] = true
			if err := q.irc.Join(t.NetworkID, t.Channel); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *Queue) SetAutoResume(id string, enabled bool) (models.Transfer, error) {
	return q.change(id, func(i int) error {
		if !pending(q.items[i]) {
			return errors.New("Transfer is finished")
		}
		return q.autoResume(i, enabled)
	})
}

func (q *Queue) SetAutoResumeAll(enabled bool) error {
	q.mu.Lock()
	defer q.unlock()
	for i, t := range q.items {
		if pending(t) {
			if err := q.autoResume(i, enabled); err != nil {
				return err
			}
		}
	}
	return nil
}

func (q *Queue) autoResume(i int, enabled bool) error {
	if q.items[i].AutoResume == enabled {
		return nil
	}
	return q.update(i, func(t *models.Transfer) { t.AutoResume = enabled })
}

func (q *Queue) Retry(id string) (models.Transfer, error) {
	t, err := q.change(id, func(i int) error {
		t := q.items[i]
		if t.Status != "failed" && t.Status != "cancelled" || t.PackNumber == 0 && !t.FileComplete {
			return errors.New("Cannot retry")
		}
		l := q.state(id)
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", t.NetworkID, "retry %s #%d", t.Bot, t.PackNumber)
		}
		l.retryAt, l.plain = time.Time{}, false
		return errors.Join(q.alerts.ResolveByKey("xdcc:"+id, "Retrying"), q.update(i, func(t *models.Transfer) {
			t.Status, t.StatusMessage, t.Retries, t.Error = "queued", "", 0, nil
			t.PlainFallback = false
		}))
	})
	if err != nil {
		return t, err
	}
	return q.wake(id, []models.Transfer{t})
}

func (q *Queue) Remove(id string) error {
	q.mu.Lock()
	defer q.unlock()
	if _, err := q.index(id); err != nil {
		return err
	}
	return q.remove(func(t models.Transfer) bool { return t.ID == id })
}

// Clear removes completed transfers from the list.
func (q *Queue) Clear() error {
	q.mu.Lock()
	defer q.unlock()
	return q.remove(func(t models.Transfer) bool { return t.Status == "completed" })
}

// RemoveNetwork removes everything that belongs to a network.
func (q *Queue) RemoveNetwork(networkID string) error {
	q.mu.Lock()
	defer q.unlock()
	q.reject(func(o models.PendingDccOffer) bool { return o.NetworkID == networkID })
	err := q.remove(func(t models.Transfer) bool { return t.NetworkID == networkID })
	q.unsent = slices.DeleteFunc(q.unsent, func(u unsent) bool { return u.transfer.NetworkID == networkID })
	q.expected = slices.DeleteFunc(q.expected, func(e *expectation) bool { return e.networkID == networkID })
	prefix := networkID + " "
	maps.DeleteFunc(q.quiet, func(k string, _ time.Time) bool { return strings.HasPrefix(k, prefix) })
	maps.DeleteFunc(q.closing, func(k string, _ *time.Timer) bool { return strings.HasPrefix(k, prefix) })
	return err
}

func (q *Queue) remove(matches func(models.Transfer) bool) error {
	kept := []models.Transfer{}
	var failures []error
	for i, t := range q.items {
		if !matches(t) {
			kept = append(kept, t)
			continue
		}
		wasPending := pending(t)
		failures = append(failures, q.stop(i, "cancelled", "Cancelled"))
		if err := q.db.DeleteTransfer(t.ID); err != nil {
			failures = append(failures, err)
			kept = append(kept, q.items[i])
			continue
		}
		q.forget(t.ID)
		q.dirty = q.dirty || wasPending
		failures = append(failures, q.alerts.ResolveByKey("xdcc:"+t.ID, "Removed"))
		q.push("transfer_removed", t.ID)
	}
	q.items = kept
	return errors.Join(failures...)
}

// forget cancels the work of a transfer that is being removed.
func (q *Queue) forget(id string) {
	if l := q.live[id]; l != nil {
		for _, cancel := range []context.CancelFunc{l.receive, l.extract} {
			if cancel != nil {
				cancel()
			}
		}
		delete(q.live, id)
	}
}

// AddOffer shows an unsolicited DCC offer until it is handled or expires.
func (q *Queue) AddOffer(o models.PendingDccOffer) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.addOffer(o)
}

func (q *Queue) addOffer(o models.PendingDccOffer) {
	q.offers = append(q.offers, o)
	q.push("pending_offer", o)
}

func (q *Queue) reject(matches func(models.PendingDccOffer) bool) {
	q.offers = slices.DeleteFunc(q.offers, func(o models.PendingDccOffer) bool {
		if !matches(o) {
			return false
		}
		q.push("offer_removed", o.ID)
		return true
	})
}

func (q *Queue) promptIndex(id string) int {
	return slices.IndexFunc(q.items, func(t models.Transfer) bool {
		l := q.live[t.ID]
		return id != "" && l != nil && l.promptID == id
	})
}

func (q *Queue) Reject(id string) error {
	q.mu.Lock()
	defer q.unlock()
	if i := q.promptIndex(id); i >= 0 {
		err := q.stop(i, "cancelled", "Offer rejected")
		q.tick()
		return err
	}
	q.offers = slices.DeleteFunc(q.offers, func(o models.PendingDccOffer) bool { return o.ID == id })
	q.push("offer_removed", id) // Clear a stale card even if the offer is gone.
	return nil
}

// Accept reuses the matched pack or queues an unsolicited offer without a pack number.
func (q *Queue) Accept(id string) (models.Transfer, error) {
	q.mu.Lock()
	defer q.unlock()
	i := slices.IndexFunc(q.offers, func(o models.PendingDccOffer) bool { return o.ID == id && o.ExpiresAt > now() })
	if i < 0 {
		return models.Transfer{}, errors.New("Offer expired")
	}
	if match := q.promptIndex(id); match >= 0 {
		o := q.offers[i]
		q.reject(func(o models.PendingDccOffer) bool { return o.ID == id })
		q.acceptMatched(match, o)
		return q.items[match], nil
	}
	t, err := q.addOffered(q.offers[i])
	if err != nil {
		return t, err
	}
	q.reject(func(o models.PendingDccOffer) bool { return o.ID == id })
	q.tick()
	return q.items[len(q.items)-1], nil
}

// Reset forgets everything. The caller clears the database.
func (q *Queue) Reset() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for id := range q.live {
		q.forget(id)
	}
	q.items = nil
	q.offers = nil
	q.unsent = nil
	q.expected = nil
	clear(q.quiet)
	clear(q.closing)
	q.dirty = false
	return q.files.RemoveQueue()
}

// Close stops all transfers and waits for them, keeping partial files. The next
// start restores the queue.
func (q *Queue) Close() {
	q.mu.Lock()
	q.stopAll() // Under the lock, so that nothing starts afterwards.
	q.mu.Unlock()
	q.wg.Wait()
	q.mu.Lock()
	q.unlock()
}
