package queue

import (
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"webircchat/internal/dcc"
	"webircchat/internal/models"
)

// farewellTime is how long a bot may take to confirm that it stopped.
const farewellTime = 30 * time.Second

// farewell matches a bot's confirmation. It names no pack, so it must not be
// mistaken for the failure of the next request to the same bot.
var farewell = regexp.MustCompile(`(?i)cancell?ed|removed`)

// unsent is a stop command held back because "xdcc cancel" and "xdcc remove"
// name no pack and can also end the bot's other transfers.
type unsent struct {
	transfer models.Transfer
	command  string
	ignored  bool // The bot offered the file anyway and got no answer.
}

func botKey(networkID, bot string) string { return networkID + " " + strings.ToLower(bot) }

// shared reports whether the bot works on a transfer other than the given one.
func (q *Queue) shared(t models.Transfer) bool {
	return slices.ContainsFunc(q.items, func(other models.Transfer) bool {
		if other.ID == t.ID || !from(other, t.NetworkID, t.Bot) {
			return false
		}
		l := q.state(other.ID)
		return busy(other) || l.offer != nil || l.promptID != ""
	})
}

func (q *Queue) tellBot(t models.Transfer, command string) {
	q.quiet[botKey(t.NetworkID, t.Bot)] = time.Now().Add(farewellTime)
	if !q.irc.Ready(t.NetworkID, "") {
		return
	}
	if err := q.irc.Say(t.NetworkID, t.Bot, command); err != nil {
		slog.Warn("Cannot tell the bot to stop", "bot", t.Bot, "error", err)
	}
}

// settle sends the held back commands once a bot has nothing else to do.
func (q *Queue) settle() {
	maps.DeleteFunc(q.quiet, func(_ string, until time.Time) bool { return time.Now().After(until) })
	sent := map[string]bool{}
	q.unsent = slices.DeleteFunc(q.unsent, func(u unsent) bool {
		if q.shared(u.transfer) {
			return false
		}
		if key := botKey(u.transfer.NetworkID, u.transfer.Bot) + " " + u.command; !sent[key] {
			sent[key] = true
			q.tellBot(u.transfer, u.command)
		}
		return true
	})
}

// requestedAgain drops the held back command for a pack that is wanted again.
func (q *Queue) requestedAgain(t models.Transfer) {
	q.unsent = slices.DeleteFunc(q.unsent, func(u unsent) bool {
		return from(u.transfer, t.NetworkID, t.Bot) && u.transfer.PackNumber == t.PackNumber
	})
}

// stoppedOffer recognizes a file that the user stopped but the bot still sends,
// because it was not told. Other downloads from the bot must not receive it.
func (q *Queue) stoppedOffer(o dcc.Offer) bool {
	i := slices.IndexFunc(q.unsent, func(u unsent) bool {
		return from(u.transfer, o.NetworkID, o.Bot) && sameName(u.transfer.Filename, o.Filename) &&
			!slices.ContainsFunc(q.items, func(t models.Transfer) bool {
				return from(t, o.NetworkID, o.Bot) && (busy(t) || t.Status == "queued") &&
					(t.PackNumber == u.transfer.PackNumber || sameName(t.Filename, o.Filename))
			})
	})
	if i >= 0 {
		q.unsent[i].ignored = true
	}
	return i >= 0
}

// Bots often announce spaces and send underscores.
func sameName(a, b string) bool {
	return a != "" && strings.EqualFold(strings.ReplaceAll(a, " ", "_"), strings.ReplaceAll(b, " ", "_"))
}

// aboutStopped reports whether a notice concerns a transfer that was ended here.
func (q *Queue) aboutStopped(networkID, bot, text string) bool {
	aborted := botAbort.MatchString(text)
	if noPack.MatchString(text) || !aborted && !farewell.MatchString(text) {
		return false
	}
	if time.Now().Before(q.quiet[botKey(networkID, bot)]) {
		return true
	}
	if !aborted {
		return false
	}
	i := slices.IndexFunc(q.unsent, func(u unsent) bool { return u.ignored && from(u.transfer, networkID, bot) })
	if i < 0 {
		return false
	}
	q.unsent = slices.Delete(q.unsent, i, i+1) // The bot gave up on it.
	return true
}
