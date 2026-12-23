package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

// Large enough for one operation on the longest smart paste or a burst of
// message batches.
const clientQueue = 4096

// shutdownWait limits how long Close waits for all clients together.
const shutdownWait = 200 * time.Millisecond

const shutdownReason = "Server shutting down"

type client struct {
	conn  *websocket.Conn
	queue chan []byte
	bye   chan struct{} // closed when the server shuts down
	done  chan struct{} // closed when the connection handler returns
}

// Hub broadcasts server events to WebSocket clients.
type Hub struct {
	// Set before serving. Runs under mu, so it must not call back into the hub.
	OnAllDisconnected func()
	disconnectGrace   time.Duration
	disconnectTimer   *time.Timer

	mu      sync.Mutex
	clients map[*client]bool
	closed  bool
	// While a full snapshot is being built, later events wait in held so the
	// snapshot cannot overwrite them in the client.
	holding bool
	held    [][]byte
}

func NewHub() *Hub {
	return &Hub{clients: map[*client]bool{}, disconnectGrace: 15 * time.Second}
}

func (h *Hub) cancelDisconnect() {
	if h.disconnectTimer != nil {
		h.disconnectTimer.Stop()
		h.disconnectTimer = nil
	}
}

func (h *Hub) remove(c *client) {
	if h.clients[c] {
		delete(h.clients, c)
		close(c.queue)
		c.conn.Close()
		if len(h.clients) == 0 && h.OnAllDisconnected != nil {
			var timer *time.Timer
			timer = time.AfterFunc(h.disconnectGrace, func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				// A reconnect may have cancelled this timer while it waited for mu.
				if h.disconnectTimer == timer {
					h.disconnectTimer = nil
					h.OnAllDisconnected()
				}
			})
			h.disconnectTimer = timer
		}
	}
}

// Close tells every client that the server is stopping and disconnects it.
// Clients that do not finish the closing handshake in time are cut off.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.cancelDisconnect()
	leaving := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		delete(h.clients, c)
		close(c.bye)
		leaving = append(leaving, c)
	}
	h.mu.Unlock()
	timeout := time.After(shutdownWait)
	for i, c := range leaving {
		select {
		case <-c.done:
		case <-timeout:
			for _, c := range leaving[i:] {
				c.conn.Close()
			}
			return
		}
	}
}

// writeLoop is the connection's only data writer. On shutdown it skips the
// queued events, which a reconnecting client reloads anyway.
func (c *client) writeLoop(initial []byte) {
	write := func(data []byte, limit time.Duration) bool {
		c.conn.SetWriteDeadline(time.Now().Add(limit))
		return c.conn.WriteMessage(websocket.TextMessage, data) == nil
	}
	ok := write(initial, 10*time.Second)
	for ok {
		select {
		case <-c.bye:
			deadline := time.Now().Add(shutdownWait)
			if write(encode("server_shutdown", map[string]string{"reason": shutdownReason}), shutdownWait) &&
				c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, shutdownReason), deadline) == nil {
				// The reader closes the connection once the client answers.
				// Closing it here could discard the notice in transit.
				return
			}
			ok = false
		case data, open := <-c.queue:
			ok = open && write(data, 10*time.Second)
		}
	}
	c.conn.Close()
}

func encode(kind string, data any) []byte {
	payload, err := json.Marshal(models.ServerEvent{Type: kind, Data: data})
	if err != nil {
		slog.Error("Cannot encode event", "type", kind, "error", err)
	}
	return payload
}

// Push implements models.Push.
func (h *Hub) Push(kind string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) == 0 {
		return
	}
	payload := encode(kind, data)
	if payload == nil {
		return
	}
	if h.holding {
		h.held = append(h.held, payload)
		return
	}
	h.broadcast(payload)
}

func (h *Hub) broadcast(payload []byte) {
	for c := range h.clients {
		h.send(c, payload)
	}
}

// send never waits. A client that falls behind is dropped and reconnects.
func (h *Hub) send(c *client, payload []byte) {
	select {
	case c.queue <- payload:
	default:
		h.remove(c)
	}
}

func (s *Server) Close() { s.hub.Close() }

// pushState broadcasts a full snapshot. The caller holds s.change.
func (s *Server) pushState() {
	h := s.hub
	h.mu.Lock()
	if len(h.clients) == 0 {
		h.mu.Unlock()
		return
	}
	h.holding = true
	h.mu.Unlock()
	state, err := s.state()
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		slog.Error("Cannot build state", "error", err)
	} else if payload := encode("init_state", state); payload != nil {
		h.broadcast(payload)
	}
	for _, payload := range h.held {
		h.broadcast(payload)
	}
	h.holding, h.held = false, nil
}

// subscribe registers the client before taking its snapshot, so no event is
// lost in between. Write the returned snapshot before the queue.
func (s *Server) subscribe(c *client) ([]byte, error) {
	s.change.Lock()
	defer s.change.Unlock()
	h := s.hub
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil, errors.New("server is closing")
	}
	h.cancelDisconnect()
	h.clients[c] = true
	h.mu.Unlock()
	state, err := s.state()
	return encode("init_state", state), err
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{EnableCompression: true}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{conn: conn, queue: make(chan []byte, clientQueue), bye: make(chan struct{}), done: make(chan struct{})}
	defer close(c.done)
	defer func() { s.hub.mu.Lock(); s.hub.remove(c); s.hub.mu.Unlock() }()
	defer conn.Close()
	initial, err := s.subscribe(c)
	if err != nil {
		return
	}
	go c.writeLoop(initial)
	conn.SetReadLimit(1 << 20)
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if err = s.action(data); err != nil {
			s.hub.mu.Lock()
			if s.hub.clients[c] {
				s.hub.send(c, encode("error", err.Error()))
			}
			s.hub.mu.Unlock()
		}
	}
}

// action runs one client message. Errors go back to the sender only.
func (s *Server) action(data []byte) error {
	var p config.Patch
	if json.Unmarshal(data, &p) != nil || p == nil {
		return errors.New("expected a JSON object")
	}
	var a struct {
		Type      string `json:"type"`
		NetworkID string `json:"networkId"`
		Target    string `json:"target"`
		Text      string `json:"text"`
	}
	if err := p.Apply(&a, false); err != nil {
		return err
	}
	if !config.Atom(a.NetworkID) || !config.Atom(a.Target) || !config.Line(a.Text) {
		return errors.New("invalid action")
	}
	switch a.Type {
	case "send":
		if _, ok := p["text"]; !ok {
			return errors.New("missing text")
		}
		return s.irc.Send(a.NetworkID, a.Target, a.Text)
	case "mark_read":
		return s.irc.MarkRead(a.NetworkID, a.Target)
	}
	return errors.New("unknown action type")
}
