package irc

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/irc-go/ircmsg"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/debuglog"
	"webircchat/internal/models"
	"webircchat/internal/yamlstore"
)

// Hooks run on the connection worker. DCC receives the full CTCP payload
// without framing. Consumers should enqueue work and return promptly.
type Hooks struct {
	Transfers func() []models.Transfer
	Tick      func()
	DCC       func(networkID, nick, payload string)
	Notice    func(networkID, nick, text string)
}

type engine struct {
	*Store
	hooks Hooks
	// Packs outlive a bot for grace, and a channel that the user left for leave.
	// Reconnect delays double from retry up to retryMax.
	retry, retryMax, grace, leave time.Duration
	mu                            sync.Mutex
	workers                       map[string]*worker
}

type worker struct {
	cancel context.CancelFunc
	done   chan struct{}
	out    chan string // fresh for each socket so commands never cross reconnects
}

// Start attaches the live transport after queue restoration, before serving HTTP.
func (s *Store) Start(files *yamlstore.Store, hooks Hooks) error {
	session, err := files.LoadSession(s.db.Networks)
	if err != nil {
		return err
	}
	networks, err := s.db.Networks()
	if err != nil {
		return err
	}
	e := &engine{Store: s, hooks: hooks, retry: 5 * time.Second, retryMax: 2 * time.Minute, grace: 10 * time.Minute, leave: time.Minute, workers: map[string]*worker{}}
	s.session, s.ui, s.transport = session, files.UI, e
	if err := s.findLeft(); err != nil {
		return err
	}
	for _, n := range networks {
		connected, known, _ := session.Get(n.ID)
		// An explicit disconnect (including a ban) overrides startup defaults.
		if !known {
			connected = n.AutoConnect || len(e.queued(n.ID)) > 0
		}
		if connected {
			if err := s.Connect(n.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) queued(id string) []string {
	var channels []string
	if e.hooks.Transfers != nil {
		for _, t := range e.hooks.Transfers() {
			if t.NetworkID == id && t.Status == "queued" {
				channels = append(channels, t.Channel)
			}
		}
	}
	return channels
}

func (e *engine) Connect(n models.Network) error {
	e.Disconnect(n.ID)
	ctx, cancel := context.WithCancel(context.Background())
	w := &worker{cancel: cancel, done: make(chan struct{})}
	e.mu.Lock()
	e.workers[n.ID] = w
	e.mu.Unlock()
	go func() {
		defer close(w.done)
		defer cancel()
		e.run(ctx, w, n)
	}()
	return nil
}

func (e *engine) Disconnect(id string) {
	e.mu.Lock()
	w := e.workers[id]
	delete(e.workers, id)
	e.mu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
}

func (e *engine) Write(id, line string) error {
	if !config.Line(line) {
		return errors.New("invalid IRC line")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	w := e.workers[id]
	if w == nil || w.out == nil {
		return errDisconnected
	}
	select {
	case w.out <- line:
		return nil
	default:
		return errors.New("IRC send queue full")
	}
}

var banOrFlood = regexp.MustCompile(`(?i)\b(?:[kgqz]-?lined?|akill(?:ed)?|banned|throttl(?:e[ds]?|ing)|reconnecting too fast|connecting too fast|too many connections|excess flood|flood(?:ing)?|blacklisted|session limit exceeded|kill(?:ed)? by)\b`)

type pauseError string

func (p pauseError) Error() string { return string(p) }

func (e *engine) run(ctx context.Context, w *worker, n models.Network) {
	var recent []time.Time // drops of established connections
	delay := e.retry
	for ctx.Err() == nil {
		c := &connection{
			engine: e, Network: n, nick: n.Nick,
			prefixModes: "qaohv", symbols: "~&@%+", alwaysArg: "beIk", setArg: "l",
			names: map[string][]models.User{}, prune: map[departure]time.Time{},
		}
		if c.Debug.Enabled() {
			c.Debug.Log("IRC", n.ID, "connecting to %s:%d", n.Host, n.Port)
		}
		err := c.serve(ctx, w)
		if c.Debug.Enabled() {
			c.trace("IRC", "disconnected: "+err.Error())
		}
		e.mu.Lock()
		w.out = nil
		e.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		now := time.Now()
		recent = slices.DeleteFunc(recent, func(t time.Time) bool { return now.Sub(t) >= 2*time.Minute })
		// A failed dial, DNS lookup or TLS handshake leaves no socket. Outages
		// only back off, so a router reboot never pauses auto-reconnect.
		established := c.socket != nil
		if established {
			recent = append(recent, now)
		}
		details := alerts.Details{
			Key: "conn:" + n.ID, Category: "connection", NetworkID: n.ID, NetworkName: n.Name,
			Title: "Connection failed", Message: "Connection closed: " + err.Error(),
		}
		var pause pauseError
		if !errors.As(err, &pause) && established && len(recent) >= 4 {
			pause = "Repeated disconnect/reconnect loop detected (4 disconnects in 2 minutes)"
		}
		if pause != "" {
			details.Title = "Auto-reconnect paused (flood / ban)"
			details.Message = string(pause) + " — Auto-reconnect paused. Reconnect manually when ready."
			e.session.Update(n.ID, false, "", false)
			if err := e.session.Flush(); err != nil {
				slog.Warn("Cannot save session.yml", "error", err)
			}
			c.log(models.Status, "error", "", details.Message)
			e.alerts.Raise(details, 0)
			e.SetStatus(n.ID, Disconnected)
			return
		}
		warnAfter := 4 * time.Second
		var cert *tls.CertificateVerificationError
		if errors.As(err, &cert) {
			details.Title = "TLS certificate error"
			details.Message = "TLS error: " + err.Error() + ". Only accept self-signed certificates if you trust this server."
			warnAfter = 0
		}
		e.SetStatus(n.ID, Reconnecting)
		c.log(models.Status, "error", "", details.Message)
		e.alerts.Raise(details, warnAfter)
		if established && len(recent) == 1 {
			delay = e.retry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, e.retryMax)
		current, err := e.db.Network(n.ID)
		if err != nil {
			e.SetStatus(n.ID, Disconnected)
			return
		}
		n = current
	}
}

// Only serve mutates protocol state and writes to the socket. A single
// cancellable reader hands it complete lines, with bounded backpressure.
type connection struct {
	*engine
	models.Network
	socket                                      net.Conn
	nick                                        string
	registered, identified, awaiting, submitted bool
	fallbacks                                   int
	saslUser, saslPass, capState                string
	saslAvailable                               bool
	capDeadline, joinAt, connectedAt            time.Time
	joins                                       []string
	prefixModes, symbols, alwaysArg, setArg     string
	names                                       map[string][]models.User
	prune                                       map[departure]time.Time
	listing                                     bool
	channels                                    []listItem
}

func (c *connection) log(target, kind, nick, text string) {
	if err := c.Log(c.ID, target, kind, nick, text); err != nil {
		slog.Error("Cannot log IRC message", "error", err)
	}
}

func (c *connection) trace(category, line string) {
	secrets := append(c.db.NickServSecrets(c.ID), c.Password, c.SASLPassword, c.saslPass)
	if c.Debug.Enabled() {
		c.Debug.Log(category, c.ID, "%s", debuglog.ScrubIRC(line, secrets))
	}
}

// Exclude mixed recipient lists and channel status targets such as @#ops.
func (c *connection) tracePM(category string, m ircmsg.Message) {
	if len(m.Params) < 2 || strings.ContainsAny(m.Params[0], "#&") {
		return
	}
	prefix := ""
	if m.Source != "" {
		prefix = ":" + m.Nick() + " "
	}
	c.trace(category, prefix+m.Command+" "+m.Params[0]+" :"+strings.Join(m.Params[1:], " "))
}

func (c *connection) send(line string) error {
	if !config.Line(line) {
		return errors.New("invalid IRC line")
	}
	if err := c.socket.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if c.Debug.Enabled() {
		if m, err := ircmsg.ParseLine(line); err == nil && (m.Command == "PRIVMSG" || m.Command == "NOTICE") {
			c.tracePM("IRC->OUT", m)
		}
	}
	_, err := io.WriteString(c.socket, line+"\r\n")
	return err
}

func (c *connection) serve(ctx context.Context, w *worker) error {
	tcp := &net.Dialer{Timeout: 15 * time.Second}
	dial := tcp.DialContext
	if c.TLS {
		dial = (&tls.Dialer{NetDialer: tcp, Config: &tls.Config{ServerName: c.Host, InsecureSkipVerify: !c.RejectUnauthorized}}).DialContext
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return err
	}
	c.socket = conn
	if c.Debug.Enabled() {
		c.Debug.Log("IRC", c.ID, "connected to %s:%d", c.Host, c.Port)
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	defer conn.Close()
	if err := c.register(); err != nil {
		return err
	}

	out := make(chan string, 256)
	e := c.engine
	e.mu.Lock()
	w.out = out
	e.mu.Unlock()

	lines := make(chan string, 32)
	done := make(chan struct{})
	readerDone := make(chan struct{})
	var readErr error
	go func() {
		defer close(readerDone)
		defer close(lines)
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-done:
				return
			}
		}
		readErr = scanner.Err()
	}()
	defer func() { close(done); conn.Close(); <-readerDone }()

	started := time.Now()
	last := started
	var ping time.Time
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case line, ok := <-lines:
			if !ok {
				if readErr != nil {
					return readErr
				}
				return io.EOF
			}
			m, err := ircmsg.ParseLine(strings.ToValidUTF8(line, "�"))
			if err != nil {
				continue
			}
			last = time.Now()
			if m.Command == "PONG" {
				ping = time.Time{}
			}
			if err = c.handle(m); err != nil {
				return err
			}
		case line := <-out:
			c.outgoing(line)
			if err := c.send(line); err != nil {
				return err
			}
		case now := <-ticker.C:
			if !c.registered && now.Sub(started) > 60*time.Second {
				return errors.New("IRC registration timed out")
			}
			if !ping.IsZero() && now.Sub(ping) > 30*time.Second {
				return errors.New("IRC PONG timed out")
			}
			if ping.IsZero() && now.Sub(last) > 90*time.Second {
				ping = now
				if err := c.send(fmt.Sprintf("PING :%d", now.Unix())); err != nil {
					return err
				}
			}
			if c.capState != "" && now.After(c.capDeadline) {
				if err := c.endCAP(); err != nil {
					return err
				}
			}
			if !c.joinAt.IsZero() && now.After(c.joinAt) {
				c.flushJoins()
			}
			c.pruneDeparted(now)
			c.pruneLeft(now)
		}
	}
	return ctx.Err()
}
