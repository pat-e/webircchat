package httpapi

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"webircchat/internal/models"
)

type client struct {
	conn  *websocket.Conn
	queue chan []byte
}

type hub struct {
	mu      sync.Mutex
	clients map[*client]bool
	closed  bool
}

func (h *hub) remove(c *client) {
	if h.clients[c] {
		delete(h.clients, c)
		close(c.queue)
		c.conn.Close()
	}
}

func (s *Server) Close() {
	h := &s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for c := range h.clients {
		h.remove(c)
	}
}

func (h *hub) push(kind string, data any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.clients) == 0 {
		return
	}
	payload, err := json.Marshal(models.ServerEvent{Type: kind, Data: data})
	if err != nil {
		return
	}
	for c := range h.clients {
		// A stalled browser must never block state updates for other clients.
		select {
		case c.queue <- payload:
		default:
			h.remove(c)
		}
	}
}

func (s *Server) subscribe(c *client) bool {
	s.change.Lock()
	defer s.change.Unlock()
	state, err := s.state()
	if err != nil {
		return false
	}
	payload, err := json.Marshal(models.ServerEvent{Type: "init_state", Data: state})
	if err != nil {
		return false
	}
	h := &s.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	c.queue <- payload
	h.clients[c] = true
	return true
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	var upgrader websocket.Upgrader
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &client{conn: conn, queue: make(chan []byte, 32)}
	if !s.subscribe(c) {
		conn.Close()
		return
	}
	defer func() { s.hub.mu.Lock(); s.hub.remove(c); s.hub.mu.Unlock() }()
	go func() {
		defer conn.Close()
		for data := range c.queue {
			conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if conn.WriteMessage(websocket.TextMessage, data) != nil {
				return
			}
		}
	}()
	conn.SetReadLimit(1 << 20)
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		s.hub.mu.Lock()
		if s.hub.clients[c] {
			select {
			case c.queue <- []byte(`{"type":"error","data":"IRC actions are unavailable"}`):
			default:
				s.hub.remove(c)
			}
		}
		s.hub.mu.Unlock()
	}
}
