package api

import (
	"log"
	"sync/atomic"
	"time"

	"github.com/gofiber/contrib/websocket"
)

const (
	// hubChanSize: sized for 8 PMUs × 30 Hz × ~68 s before first drop
	hubChanSize = 16384
	// clientChanSize: per-client buffer for slow browsers
	clientChanSize = 1024
	// internal registration channel buffer
	regChanSize = 8
)

// WSHub manages all active WebSocket connections.
// The clients map is owned exclusively by Run(), so no mutex is needed.
type WSHub struct {
	broadcast  chan []byte
	register   chan regMsg
	unregister chan *websocket.Conn
	drops      atomic.Uint64
}

type regMsg struct {
	conn *websocket.Conn
	send chan []byte
}

func NewWSHub() *WSHub {
	return &WSHub{
		broadcast:  make(chan []byte, hubChanSize),
		register:   make(chan regMsg, regChanSize),
		unregister: make(chan *websocket.Conn, regChanSize),
	}
}

// Register adds the connection and starts a dedicated write goroutine for it.
func (h *WSHub) Register(c *websocket.Conn) {
	send := make(chan []byte, clientChanSize)
	h.register <- regMsg{conn: c, send: send}
	go writePump(c, send)
}

// Unregister removes the connection and closes its send channel.
func (h *WSHub) Unregister(c *websocket.Conn) {
	h.unregister <- c
}

// Broadcast enqueues a message for all connected clients.
// Drops the frame (with periodic logging) if the hub channel is full.
func (h *WSHub) Broadcast(msg []byte) {
	select {
	case h.broadcast <- msg:
	default:
		n := h.drops.Add(1)
		if n == 1 || n%500 == 0 {
			log.Printf("[ws] hub channel full — %d frames dropped total (increase hubChanSize?)", n)
		}
	}
}

// Run is the single goroutine that owns the clients map.
// It fans out broadcasts and handles register/unregister via channels — no locks needed.
func (h *WSHub) Run() {
	clients := make(map[*websocket.Conn]chan []byte)
	for {
		select {
		case msg := <-h.broadcast:
			for _, send := range clients {
				select {
				case send <- msg:
				default:
					// client send buffer full — skip this frame for this client only
				}
			}
		case reg := <-h.register:
			clients[reg.conn] = reg.send
		case conn := <-h.unregister:
			if ch, ok := clients[conn]; ok {
				delete(clients, conn)
				close(ch)
			}
		}
	}
}

// writePump drains the per-client send channel and writes to the WebSocket.
// It also sends periodic pings so reverse proxies (nginx) never close the
// connection as idle. Exits when the channel is closed by Unregister.
//
// IMPORTANT: defer c.Close() ensures that when writePump exits for any reason
// (write error, send-channel closed), the underlying TCP connection is closed
// immediately. This sends a WebSocket close frame through nginx to the browser,
// which fires ws.onclose and triggers a reconnect. Without this, the browser
// remains "connected" but receives no data — the visible gap.
func writePump(c *websocket.Conn, send <-chan []byte) {
	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	defer c.Close()
	for {
		select {
		case msg, ok := <-send:
			if !ok {
				return
			}
			// 10-second write deadline prevents writePump from hanging forever
			// on a slow/dead client whose OS TCP send buffer is full.
			c.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ping.C:
			if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
				return
			}
		}
	}
}
