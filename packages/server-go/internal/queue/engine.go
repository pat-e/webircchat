package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"webircchat/internal/alerts"
	"webircchat/internal/dcc"
	"webircchat/internal/extractor"
	"webircchat/internal/fsutil"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

// live is the state of a transfer that does not survive a restart.
type live struct {
	activeOffer *dcc.Offer
	promptID    string             // pending offer reserved for this transfer
	offer       *dcc.Offer         // accepted, waiting for a free slot
	receive     context.CancelFunc // set until the download has fully stopped
	extract     context.CancelFunc
	retryAt     time.Time
	ssl         bool // the user asked for SSEND
	plain       bool // SSEND did not work, so use SEND
}

func (q *Queue) state(id string) *live {
	l := q.live[id]
	if l == nil {
		l = &live{}
		q.live[id] = l
	}
	return l
}

func busy(t models.Transfer) bool {
	return t.Status == "requesting" || t.Status == "waiting_bot" || t.Status == "downloading"
}

func (q *Queue) waitingForBot(t models.Transfer) bool {
	if t.Status != "requesting" && t.Status != "waiting_bot" {
		return false
	}
	l := q.state(t.ID)
	return l.receive == nil && l.promptID == ""
}

func from(t models.Transfer, networkID, bot string) bool {
	return t.NetworkID == networkID && strings.EqualFold(t.Bot, bot)
}

func (q *Queue) usesSSL(id string) bool {
	l := q.state(id)
	return !l.plain && (l.ssl || q.db.Settings().PreferSSLDcc)
}

// set updates a transfer from engine code, which has no caller to report to.
func (q *Queue) set(i int, change func(*models.Transfer)) {
	if err := q.update(i, change); err != nil {
		slog.Error("Cannot save transfer", "id", q.items[i].ID, "error", err)
	}
}

func (q *Queue) run() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-q.ctx.Done():
			return
		case <-ticker.C:
			q.Tick()
		}
	}
}

// Tick expires offers and requests, and starts whatever the limits allow.
func (q *Queue) Tick() {
	q.mu.Lock()
	defer q.unlock()
	q.tick()
}

func (q *Queue) tick() {
	if q.ctx.Err() != nil {
		return
	}
	s := q.db.Settings()
	q.reject(func(o models.PendingDccOffer) bool {
		if o.ExpiresAt > now() {
			return false
		}
		if i := q.promptIndex(o.ID); i >= 0 {
			q.state(q.items[i].ID).promptID = ""
			q.fail(i, "Offer expired", false)
		}
		return true
	})
	active := 0
	bots := map[string]int{}
	bot := func(t models.Transfer) string { return botKey(t.NetworkID, t.Bot) }
	for i, t := range q.items {
		if t.Status == "requesting" && q.waitingForBot(t) &&
			now()-t.UpdatedAt > int64(s.RequestTimeoutSec)*1000 {
			if q.usesSSL(t.ID) && t.PackNumber > 0 {
				if q.Debug.Enabled() {
					q.Debug.Log("QUEUE", t.NetworkID, "silent SSEND fallback %s #%d", t.Bot, t.PackNumber)
				}
				q.state(t.ID).plain = true
				q.set(i, func(t *models.Transfer) {
					t.Status, t.StatusMessage, t.PlainFallback = "requesting", "No reply to SSEND — falling back to unencrypted DCC", true
				})
				q.request(i)
			} else {
				q.fail(i, "Request timed out", true)
			}
		}
		if t = q.items[i]; busy(t) {
			active++
			bots[bot(t)]++
		}
	}
	q.settle()
	for i := range q.items {
		if active >= s.MaxConcurrentDownloads {
			return
		}
		t := q.items[i]
		if t.Status != "queued" || !t.FileComplete && bots[bot(t)] >= s.MaxPerBot {
			continue
		}
		l := q.state(t.ID)
		if l.receive != nil || l.promptID != "" || time.Now().Before(l.retryAt) || !t.FileComplete && !q.irc.Ready(t.NetworkID, t.Channel) {
			continue
		}
		l.retryAt = time.Time{}
		if t.FileComplete {
			q.set(i, func(t *models.Transfer) {
				t.Status, t.StatusMessage, t.Error, t.QueuePosition = "downloading", dcc.Moving, nil, nil
			})
			q.start(i, nil)
			active++
			continue
		}
		if l.offer == nil && t.PackNumber == 0 {
			q.fail(i, "Offer expired", false)
			continue
		}
		q.set(i, func(t *models.Transfer) {
			t.Status, t.StatusMessage, t.Error, t.QueuePosition = "requesting", "Requesting", nil, nil
		})
		if l.offer != nil {
			q.start(i, l.offer)
		} else {
			q.request(i)
		}
		if busy(q.items[i]) {
			active++
			bots[bot(t)]++
		}
	}
}

func (q *Queue) request(i int) {
	t := q.items[i]
	q.requestedAgain(t)
	verb := "send"
	if q.usesSSL(t.ID) {
		verb = "ssend"
	}
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", t.NetworkID, "%s: xdcc %s #%d", t.Bot, verb, t.PackNumber)
	}
	if err := q.irc.Say(t.NetworkID, t.Bot, fmt.Sprintf("xdcc %s #%d", verb, t.PackNumber)); err != nil {
		q.fail(i, err.Error(), true)
	}
}

// fail queues the transfer again while retries are left, or else gives up and
// raises an alert.
func (q *Queue) fail(i int, reason string, retry bool) {
	t := q.items[i]
	again := retry && (t.PackNumber > 0 || t.FileComplete) && t.Retries < q.db.Settings().RetryCount
	message := reason
	l := q.state(t.ID)
	l.retryAt = time.Time{}
	if again && q.retryDelay > 0 {
		l.retryAt = time.Now().Add(q.retryDelay)
		message = fmt.Sprintf("%s — retrying in %ds", reason, int((q.retryDelay+time.Second-1)/time.Second))
	}
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", t.NetworkID, "failed %s #%d retry=%t: %s", t.Bot, t.PackNumber, again, message)
	}
	if !again {
		name := t.Filename
		if name == "" {
			name = t.Bot
			if t.PackNumber > 0 {
				name = fmt.Sprintf("%s #%d", t.Bot, t.PackNumber)
			}
		}
		q.raise(t, "xdcc:"+t.ID, "Download failed", name+": "+reason)
	}
	q.set(i, func(t *models.Transfer) {
		t.Status = "failed"
		if again {
			t.Status = "queued"
			t.Retries++
		}
		t.Error, t.StatusMessage = &reason, message
		t.SpeedBps, t.ETASeconds = 0, nil
	})
}

func (q *Queue) raise(t models.Transfer, key, title, message string) {
	n, err := q.db.Network(t.NetworkID)
	if err != nil {
		slog.Error("Cannot load network", "error", err)
	}
	q.alerts.Raise(alerts.Details{Key: key, Category: "download", NetworkID: t.NetworkID, NetworkName: n.Name,
		Target: t.Bot, Title: title, Message: message}, 0)
}

var (
	noPack      = regexp.MustCompile(`(?i)invalid pack|no such pack|pack .*not found`)
	noSSL       = regexp.MustCompile(`(?i)unknown|invalid command|not supported|unsupported|try.*xdcc send|usage.*xdcc`)
	noCommand   = regexp.MustCompile(`(?i)unknown|invalid command|not supported|unsupported`)
	botAbort    = regexp.MustCompile(`(?i)closing connection|dcc timeout|transfer (?:timed out|aborted|failed|cancelled)|connection timed out`)
	botQueue    = regexp.MustCompile(`(?i)queue|slots? full|all slots|already (?:requested|waiting|queued)|sending (?:you|pack)|being prepared|preparing\b|please wait|position\D{0,15}\d+`)
	botStaging  = regexp.MustCompile(`(?i)\b(?:preparing|being prepared|sending)\b`)
	botPosition = regexp.MustCompile(`(?i)position\D{0,15}(\d+)`)
)

// isNoPack reports whether a bot cannot send a pack that was requested.
func isNoPack(text string) bool {
	_, missing := parser.ParseMissingPack(text)
	return missing || noPack.MatchString(text)
}

// HandleNotice reads a bot's private answer to a request.
func (q *Queue) HandleNotice(networkID, bot, text string) {
	q.mu.Lock()
	defer q.unlock()
	if q.ctx.Err() != nil {
		return
	}
	if q.aboutStopped(networkID, bot, text) {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "ignored stop confirmation from %s", bot)
		}
		return
	}
	number, missing := parser.ParseMissingPack(text)
	i, waiting := -1, 0
	for j, t := range q.items {
		if !from(t, networkID, bot) || !q.waitingForBot(t) {
			continue
		}
		waiting++
		// Prefer the pack that the bot names over the first one.
		if i < 0 || number > 0 && t.PackNumber == number && q.items[i].PackNumber != number {
			i = j
		}
	}
	if i < 0 {
		return
	}
	id, requesting := q.items[i].ID, q.items[i].Status == "requesting"
	switch {
	case isNoPack(text):
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "noPack from %s id=%s", bot, id)
		}
		// Do not guess which of several packs is gone.
		if pack := q.items[i].PackNumber; missing && pack > 0 && (number == pack || number == 0 && waiting == 1) {
			q.db.RemovePack(networkID, bot, pack)
		}
		q.fail(i, text, false)
	case requesting && q.usesSSL(id) && noSSL.MatchString(text):
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "noSSL from %s id=%s", bot, id)
		}
		q.state(id).plain = true
		q.set(i, func(t *models.Transfer) {
			t.StatusMessage = "Bot does not support SSEND — falling back to unencrypted DCC"
			t.PlainFallback = true
		})
		q.request(i)
	case requesting && noCommand.MatchString(text):
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "noCommand from %s id=%s", bot, id)
		}
		q.fail(i, text, false)
	case botAbort.MatchString(text):
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "botAbort from %s id=%s", bot, id)
		}
		q.fail(i, text, true)
	case botQueue.MatchString(text):
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "botQueue from %s id=%s", bot, id)
		}
		position := q.items[i].QueuePosition
		if botStaging.MatchString(text) {
			position = nil
		} else if m := botPosition.FindStringSubmatch(text); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				position = &n
			}
		}
		q.set(i, func(t *models.Transfer) { t.Status, t.QueuePosition, t.StatusMessage = "waiting_bot", position, text })
	}
}

func sameOffer(a, b dcc.Offer) bool {
	return a.NetworkID == b.NetworkID && strings.EqualFold(a.Bot, b.Bot) && a.Filename == b.Filename &&
		a.IP == b.IP && a.Port == b.Port && a.Token == b.Token && a.SSL == b.SSL &&
		(a.TotalBytes == b.TotalBytes || a.TotalBytes != nil && b.TotalBytes != nil && *a.TotalBytes == *b.TotalBytes)
}

// HandleDCC matches a DCC offer to a transfer before applying the acceptance policy.
func (q *Queue) HandleDCC(networkID, bot, text string) {
	o, accept, err := dcc.ParseDcc(networkID, bot, text)
	if err != nil {
		slog.Warn("Ignoring DCC message", "network", networkID, "bot", bot, "error", err)
		return
	}
	if accept {
		q.dcc.Accept(o)
		return
	}
	q.mu.Lock()
	defer q.unlock()
	if q.ctx.Err() != nil {
		return
	}
	for _, t := range q.items {
		l := q.state(t.ID)
		if (l.receive != nil && l.activeOffer != nil && sameOffer(*l.activeOffer, o)) || (l.offer != nil && sameOffer(*l.offer, o)) {
			if q.Debug.Enabled() {
				q.Debug.Log("QUEUE", networkID, "ignored duplicate DCC offer from %s id=%s", bot, t.ID)
			}
			return
		}
	}
	if q.stoppedOffer(o) {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "ignored offer of stopped file %s from %s", o.Filename, bot)
		}
		return
	}
	match := -1
	for i, t := range q.items {
		if !from(t, networkID, bot) || !busy(t) && t.Status != "queued" || t.FileComplete {
			continue
		}
		if l := q.state(t.ID); l.receive != nil || l.offer != nil || l.promptID != "" {
			continue
		}
		if busy(t) {
			match = i
			break
		}
		if match < 0 {
			match = i
		}
	}
	s := q.db.Settings()
	if match >= 0 && s.AutoAcceptPolicy != "prompt" {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "matched DCC offer from %s #%d", bot, q.items[match].PackNumber)
		}
		q.acceptMatched(match, o)
		return
	}
	if s.AutoAcceptPolicy == "all" || s.AutoAcceptPolicy == "requested_only" && q.takeExpected(o) {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", networkID, "auto-accepted DCC offer from %s", bot)
		}
		if _, err = q.addOffered(o); err != nil {
			slog.Error("Cannot queue DCC offer", "error", err)
		}
		q.tick()
		return
	}
	o.ID = uuid.NewString()
	o.ExpiresAt = now() + int64(s.RequestTimeoutSec)*1000
	if match >= 0 {
		q.state(q.items[match].ID).promptID = o.ID
		q.set(match, func(t *models.Transfer) {
			t.StatusMessage = "Awaiting DCC approval"
			t.QueuePosition = nil
		})
	}
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", networkID, "prompted for DCC offer from %s", bot)
	}
	q.addOffer(o)
}

// A requested transfer already occupies a slot. An early offer for a queued
// transfer must wait for one, without sending a second request.
func (q *Queue) acceptMatched(i int, o dcc.Offer) {
	l := q.state(q.items[i].ID)
	if l.promptID != "" {
		l.promptID = ""
		q.set(i, func(t *models.Transfer) { t.StatusMessage = "Offer accepted" })
	}
	if busy(q.items[i]) {
		q.start(i, &o)
		return
	}
	l.offer, l.retryAt = &o, time.Time{}
	q.tick()
}

// start receives a file in the background. Without an offer it only moves the
// file that is already complete.
func (q *Queue) start(i int, o *dcc.Offer) {
	t := q.items[i]
	l := q.state(t.ID)
	ctx, cancel := context.WithCancel(q.ctx)
	l.offer, l.receive = nil, cancel
	l.activeOffer = o
	if o != nil {
		q.irc.OnTransferStarted(t.NetworkID, t.Bot)
	}
	settings := q.db.Settings()
	q.wg.Go(func() {
		defer cancel()
		q.receive(ctx, t, l, o, settings)
	})
}

func (q *Queue) receive(ctx context.Context, t models.Transfer, l *live, o *dcc.Offer, settings models.Settings) {
	// Volumes of a RAR set have to end up in one folder before extraction. Other
	// archives stay hidden from download folder watchers until then.
	name := t.Filename
	if o != nil {
		name = o.Filename
	}
	keep := settings.AutoExtract && extractor.Supported(name) && !q.multiVolume(name)
	request := dcc.Request{
		Settings: settings, Keep: keep,
		Send: func(line string) error { return q.irc.CTCP(t.NetworkID, t.Bot, line) },
		Progress: func(change func(*models.Transfer)) {
			q.mu.Lock()
			defer q.unlock()
			// Pause and cancel hold the lock too, so late progress cannot undo them.
			if i, err := q.index(t.ID); err == nil && ctx.Err() == nil {
				q.set(i, func(t *models.Transfer) {
					change(t)
					t.QueuePosition = nil
				})
				q.overwrites(i)
			}
		},
	}
	var result dcc.Result
	var err error
	if o != nil {
		request.Offer = *o
		result, err = q.dcc.Receive(ctx, request)
	} else {
		result, err = q.dcc.Finish(ctx, request, *t.IncompletePath, *t.TotalBytes)
	}
	archive := ""
	if keep {
		archive = result.Path
	} else if set, _ := extractor.RarSet(result.Path); err == nil && set != "" {
		archive, _, _ = extractor.Volumes(q.dcc.DownloadDir, set)
	}

	q.mu.Lock()
	defer q.unlock()
	l.receive = nil
	l.activeOffer = nil
	i, missing := q.index(t.ID)
	if missing != nil {
		return
	}
	if err != nil {
		switch {
		case ctx.Err() != nil:
		case errors.Is(err, dcc.ErrFileChanged):
			slog.Warn("Downloading a file again", "file", t.Filename, "reason", err)
			q.set(i, func(t *models.Transfer) {
				t.FileComplete, t.Status, t.StatusMessage, t.ReceivedBytes = false, "queued", "", 0
			})
		default:
			// The bot is done if only the move failed.
			if t.PackNumber > 0 && !q.items[i].FileComplete && !q.shared(t) {
				q.tellBot(t, "xdcc cancel")
			}
			q.fail(i, err.Error(), true)
		}
		q.tick()
		return
	}
	done := func(t *models.Transfer) {
		t.LocalPath, t.IncompletePath, t.FileComplete = &result.Path, nil, false
		t.ReceivedBytes, t.TotalBytes = result.Bytes, &result.Bytes
		t.SpeedBps, t.ETASeconds, t.QueuePosition, t.Error = 0, nil, nil, nil
	}
	// Settings may have changed while the file arrived. A kept archive still
	// goes through the extraction step, which moves it if extraction is off.
	if archive != "" && (keep || q.db.Settings().AutoExtract && !q.awaitsVolumes(t.ID, archive)) {
		q.set(i, func(t *models.Transfer) {
			done(t)
			if keep {
				t.IncompletePath = &result.Path
			}
			t.Status, t.StatusMessage = "extracting", "Queued for extraction…"
		})
		q.extract(i, archive, keep)
	} else {
		q.complete(i, "Completed", done)
	}
	q.tick()
}

// overwrites makes other transfers forget their complete file if the given one
// is downloading to the same path.
func (q *Queue) overwrites(i int) {
	path := q.items[i].IncompletePath
	if path == nil || q.items[i].FileComplete {
		return
	}
	for j, t := range q.items {
		if j != i && t.FileComplete && t.IncompletePath != nil && *t.IncompletePath == *path {
			q.set(j, func(t *models.Transfer) { t.FileComplete = false })
		}
	}
}

// complete finishes a transfer and soon closes the bot's chat after its last one.
func (q *Queue) complete(i int, message string, change func(*models.Transfer)) {
	q.set(i, func(t *models.Transfer) {
		change(t)
		at, eta := now(), 0.0
		t.Status, t.StatusMessage, t.CompletedAt = "completed", message, &at
		t.SpeedBps, t.ETASeconds = 0, &eta
	})
	t := q.items[i]
	if q.Debug.Enabled() {
		q.Debug.Log("QUEUE", t.NetworkID, "completed %s #%d bytes=%d", t.Bot, t.PackNumber, t.ReceivedBytes)
	}
	if err := q.alerts.ResolveByKey("xdcc:"+t.ID, "Completed"); err != nil {
		slog.Error("Cannot resolve alert", "error", err)
	}
	if q.mayCloseChat(t.NetworkID, t.Bot) {
		q.closeChat(t.NetworkID, t.Bot)
	}
}

// mayCloseChat reports whether the user wants chats to close and the bot has no
// unfinished transfer or open offer.
func (q *Queue) mayCloseChat(networkID, bot string) bool {
	return q.db.Settings().AutoCloseBotChats &&
		!slices.ContainsFunc(q.items, func(t models.Transfer) bool {
			return from(t, networkID, bot) && (pending(t) || t.Status == "extracting")
		}) &&
		!slices.ContainsFunc(q.offers, func(o models.PendingDccOffer) bool {
			return o.NetworkID == networkID && strings.EqualFold(o.Bot, bot)
		})
}

// closeChat closes the bot's chat after ChatCloseDelay. Another completed
// transfer restarts the delay. One that starts or fails keeps the chat open.
func (q *Queue) closeChat(networkID, bot string) {
	key := botKey(networkID, bot)
	timer := time.NewTimer(q.ChatCloseDelay)
	q.closing[key] = timer
	q.wg.Go(func() {
		defer timer.Stop()
		select {
		case <-q.ctx.Done():
			return
		case <-timer.C:
		}
		q.mu.Lock()
		defer q.unlock()
		if q.closing[key] != timer {
			return
		}
		delete(q.closing, key)
		if q.ctx.Err() == nil && q.mayCloseChat(networkID, bot) {
			q.irc.OnTransferCompleted(networkID, bot)
		}
	})
}

// multiVolume reports whether the file belongs to a RAR set with more volumes.
// "x.rar" can also be a whole archive, so look for its other volumes.
func (q *Queue) multiVolume(name string) bool {
	set, first := extractor.RarSet(name)
	if set == "" {
		return false
	}
	if !first || strings.HasSuffix(set, ".part") {
		return true
	}
	if _, all, _ := extractor.Volumes(q.dcc.DownloadDir, set); slices.ContainsFunc(all, func(path string) bool {
		_, first := extractor.RarSet(path)
		return !first
	}) {
		return true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.ContainsFunc(q.items, func(t models.Transfer) bool {
		s, first := extractor.RarSet(t.Filename)
		return s == set && !first && pending(t)
	})
}

// awaitsVolumes reports whether another download will add to the RAR set. The
// last one to finish starts the extraction.
func (q *Queue) awaitsVolumes(id, archive string) bool {
	set, _ := extractor.RarSet(archive)
	return slices.ContainsFunc(q.items, func(t models.Transfer) bool {
		s, _ := extractor.RarSet(t.Filename)
		return t.ID != id && s == set && pending(t)
	})
}

// extract unpacks an archive in the background, one at a time in order. kept
// means that the archive is still in the incomplete directory.
func (q *Queue) extract(i int, archive string, kept bool) {
	t := q.items[i]
	l := q.state(t.ID)
	ctx, cancel := context.WithCancel(q.ctx)
	l.extract = cancel
	previous, finished := q.extracted, make(chan struct{})
	q.extracted = finished
	q.wg.Go(func() {
		defer close(finished)
		defer cancel()
		<-previous
		q.unpack(ctx, t, archive, kept)
	})
}

func (q *Queue) unpack(ctx context.Context, t models.Transfer, archive string, kept bool) {
	settings := q.db.Settings()
	var result extractor.Result
	err := ctx.Err()
	if err == nil && settings.AutoExtract {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", t.NetworkID, "extraction started id=%s", t.ID)
		}
		var passwords []string
		if passwords, err = q.files.ExtractPasswords(); err != nil {
			slog.Warn("Cannot read extract-passwords.txt", "error", err)
		}
		result, err = extractor.Extract(ctx, archive, q.dcc.DownloadDir, extractor.Options{
			StagingDir: q.dcc.IncompleteDir, Passwords: passwords, DeleteSource: settings.DeleteArchiveAfterExtract,
			Progress: func(message string) {
				q.mu.Lock()
				defer q.unlock()
				if i, err := q.index(t.ID); err == nil && ctx.Err() == nil {
					q.set(i, func(t *models.Transfer) { t.StatusMessage = message })
				}
			},
		})
	}
	if err != nil {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", t.NetworkID, "extraction error id=%s: %v", t.ID, err)
		}
	} else if result.Path != "" {
		if q.Debug.Enabled() {
			q.Debug.Log("QUEUE", t.NetworkID, "extraction complete id=%s", t.ID)
		}
	}
	if q.ctx.Err() != nil && result.Path == "" {
		return // Restoring the queue moves the archive on the next start.
	}
	path := *t.LocalPath
	if result.SourceDeleted {
		path = result.Path
	} else if kept {
		q.mu.Lock()
		if i, err := q.index(t.ID); err == nil {
			q.set(i, func(t *models.Transfer) { t.StatusMessage = dcc.Moving })
		}
		q.unlock()
		// This also saves the archive of a transfer that was just removed.
		moved, moveErr := dcc.FinishFile(q.ctx, archive, q.dcc.DownloadDir, filepath.Base(archive))
		if moveErr != nil {
			slog.Error("Cannot move archive to downloads", "error", moveErr)
		} else {
			path = moved
		}
	}

	q.mu.Lock()
	defer q.unlock()
	q.state(t.ID).extract = nil
	i, missing := q.index(t.ID)
	if missing != nil {
		delete(q.live, t.ID)
		return
	}
	message := "Completed"
	switch {
	case result.Path != "":
		message += " · Extracted to " + filepath.Base(result.Path)
		if result.SourceDeleted {
			message += " (source deleted)"
		}
	case errors.Is(err, extractor.ErrMissingVolume):
		message += " · Waiting for the other RAR volumes"
	case err != nil && ctx.Err() == nil:
		message = fmt.Sprintf("Completed (extraction failed: %s)", err)
		q.raise(t, "extract:"+t.ID, "Archive extraction failed", filepath.Base(archive)+": "+err.Error())
	}
	q.complete(i, message, func(t *models.Transfer) {
		t.LocalPath = &path
		if !kept || path != archive {
			t.IncompletePath = nil
		}
	})
	if set, _ := extractor.RarSet(archive); result.Path != "" && set != "" {
		q.volumesExtracted(t.ID, set, message, result)
	}
}

// volumesExtracted updates the transfers of the other volumes, which finished
// earlier and may point to files that are gone.
func (q *Queue) volumesExtracted(id, set, message string, result extractor.Result) {
	for i, t := range q.items {
		if s, _ := extractor.RarSet(t.Filename); t.ID == id || s != set || t.Status != "completed" {
			continue
		}
		q.set(i, func(t *models.Transfer) {
			t.StatusMessage = message
			if result.SourceDeleted {
				t.LocalPath = &result.Path
			}
		})
	}
}

// recoverFiles cleans up after a crash or restart during extraction: it deletes
// unfinished output and moves archives that were waiting to be extracted.
func (q *Queue) recoverFiles() {
	// Not in q.wg, because an unreachable share must not hold up the shutdown.
	go fsutil.RemoveStale(q.dcc.DownloadDir)
	for _, dir := range extractor.Leftovers(q.dcc.IncompleteDir) {
		q.wg.Go(func() {
			if err := fsutil.RemoveAll(dir); err != nil {
				slog.Warn("Cannot remove unfinished extraction", "error", err)
			}
		})
	}
	for _, t := range q.items {
		if t.Status != "completed" || t.IncompletePath == nil {
			continue
		}
		q.wg.Go(func() {
			path, err := dcc.FinishFile(q.ctx, *t.IncompletePath, q.dcc.DownloadDir, filepath.Base(*t.IncompletePath))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				slog.Warn("Cannot move archive to downloads", "error", err)
				return
			}
			q.mu.Lock()
			defer q.unlock()
			if i, missing := q.index(t.ID); missing == nil {
				q.set(i, func(t *models.Transfer) {
					t.IncompletePath = nil
					if err == nil {
						t.LocalPath = &path
					}
				})
			}
		})
	}
}
