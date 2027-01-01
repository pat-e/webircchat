package queue

import (
	"slices"
	"strings"
	"time"

	"webircchat/internal/dcc"
)

const (
	// Bots can take a while to answer, whatever the request timeout is.
	minExpectation  = 90 * time.Second
	maxExpectations = 200
)

// expectation is a file that the user asked for with a channel command such as
// "!get". The bot's offer belongs to no transfer until it arrives.
type expectation struct {
	networkID, bot, filename string
	until                    time.Time
}

// ExpectChannelRequest lets the "requested_only" policy accept one offer of the
// file, from any bot because the channel decides who sends it. Without a filename
// it accepts one offer from the bot. Call cancel if the request was not sent.
func (q *Queue) ExpectChannelRequest(networkID, bot, filename string) (cancel func()) {
	filename = strings.TrimSpace(filename)
	// Offers carry a sanitized name.
	if name, err := dcc.SanitizeFilename(filename); err == nil {
		filename = name
	}
	if filename == "" && bot == "" {
		return func() {}
	}
	ttl := max(time.Duration(q.db.Settings().RequestTimeoutSec)*time.Second, minExpectation)
	e := &expectation{networkID, bot, filename, time.Now().Add(ttl)}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.dropExpired()
	if len(q.expected) >= maxExpectations {
		q.expected = slices.Delete(q.expected, 0, 1)
	}
	q.expected = append(q.expected, e)
	return func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		q.expected = slices.DeleteFunc(q.expected, func(other *expectation) bool { return other == e })
	}
}

func (q *Queue) dropExpired() {
	q.expected = slices.DeleteFunc(q.expected, func(e *expectation) bool { return !time.Now().Before(e.until) })
}

// takeExpected reports whether an offer was requested in a channel, and uses up
// that request.
func (q *Queue) takeExpected(o dcc.Offer) bool {
	q.dropExpired()
	i := slices.IndexFunc(q.expected, func(e *expectation) bool {
		if e.networkID != o.NetworkID {
			return false
		}
		if e.filename == "" {
			return strings.EqualFold(e.bot, o.Bot)
		}
		return sameName(e.filename, o.Filename)
	})
	if i < 0 {
		return false
	}
	q.expected = slices.Delete(q.expected, i, i+1)
	return true
}
