package server

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
	"github.com/piyasak/androidservice/services/control-plane/internal/auth"
	"golang.org/x/time/rate"
)

// Stream messages on the bus are prefixed: 't' = JSON text, 'b' = binary frame ([2-byte hdr len][hdr JSON][image]).

var usedSessions sync.Map // session id -> expiry, single-use stream tickets on this replica

func (s *Server) acceptOpts() *websocket.AcceptOptions {
	o := &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled}
	for _, origin := range s.cfg.CORSOrigins {
		if u := hostOf(origin); u != "" {
			o.OriginPatterns = append(o.OriginPatterns, u)
		}
	}
	o.OriginPatterns = append(o.OriginPatterns, s.cfg.WSOriginHosts...)
	return o
}

func hostOf(origin string) string {
	for _, p := range []string{"https://", "http://"} {
		if len(origin) > len(p) && origin[:len(p)] == p {
			return origin[len(p):]
		}
	}
	return ""
}

// linkWS is the worker's outbound, authenticated data-plane connection.
func (s *Server) linkWS(w http.ResponseWriter, r *http.Request) {
	wc, err := s.workerAuth(r)
	if err != nil {
		writeErr(w, r, err)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled, InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(4 << 20)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer conn.CloseNow() //nolint:errcheck
	var mu sync.Mutex
	allowed := map[string]bool{}
	out := make(chan []byte, 64)
	unsub, err := s.bus.Subscribe("df.worker."+wc.ID+".link", func(b []byte) {
		var m contracts.LinkMessage
		if json.Unmarshal(b, &m) != nil {
			return
		}
		mu.Lock()
		switch m.Type {
		case "stream.start":
			allowed[m.SessionID] = true
		case "stream.stop":
			delete(allowed, m.SessionID)
		}
		mu.Unlock()
		select {
		case out <- b:
		default: // drop if the worker is slow; inputs are not queued unboundedly
		}
	})
	if err != nil {
		return
	}
	defer unsub()
	slog.Info("worker link connected", "worker_id", wc.ID)
	go func() {
		ping := time.NewTicker(20 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case b := <-out:
				wctx, c2 := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Write(wctx, websocket.MessageText, b)
				c2()
				if err != nil {
					cancel()
					return
				}
			case <-ping.C:
				pctx, c2 := context.WithTimeout(ctx, 10*time.Second)
				err := conn.Ping(pctx)
				c2()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			slog.Info("worker link closed", "worker_id", wc.ID)
			return
		}
		var sid string
		switch typ {
		case websocket.MessageText:
			var m contracts.LinkMessage
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			sid = m.SessionID
			data = append([]byte{'t'}, data...)
		case websocket.MessageBinary:
			if len(data) < 2 {
				continue
			}
			hl := int(binary.BigEndian.Uint16(data[:2]))
			if hl == 0 || len(data) < 2+hl {
				continue
			}
			var h contracts.FrameHeader
			if json.Unmarshal(data[2:2+hl], &h) != nil {
				continue
			}
			sid = h.SessionID
			data = append([]byte{'b'}, data...)
		}
		mu.Lock()
		ok := allowed[sid]
		mu.Unlock()
		if !ok {
			continue // a worker can only publish to sessions the gateway opened on it
		}
		_ = s.bus.Publish("df.stream."+sid+".out", data)
	}
}

type browserMsg struct {
	Type   string               `json:"type"` // input, fps
	Event  *adapters.InputEvent `json:"event,omitempty"`
	Record bool                 `json:"record,omitempty"`
	FPS    int                  `json:"fps,omitempty"`
}

// streamWS is the browser side of a live session.
func (s *Server) streamWS(w http.ResponseWriter, r *http.Request) {
	t, err := auth.VerifyTicket(s.cfg.TicketSecret, r.URL.Query().Get("ticket"), "stream")
	if err != nil {
		writeErr(w, r, errf(401, "invalid_ticket", "%v", err))
		return
	}
	if _, loaded := usedSessions.LoadOrStore(t.Session, t.Exp); loaded {
		writeErr(w, r, errf(401, "invalid_ticket", "ticket already used"))
		return
	}
	// Re-check authorization at connect time: device still in tenant, on the same worker, and running.
	var state, worker string
	err = s.db.Tenant(r.Context(), t.TenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(r.Context(), `SELECT d.state, coalesce(d.worker_id::text,'') FROM devices d JOIN memberships m ON m.tenant_id=d.tenant_id AND m.user_id=$3
			WHERE d.id=$1 AND d.tenant_id=$2 AND d.deleted_at IS NULL`, t.DeviceID, t.TenantID, t.UserID).Scan(&state, &worker)
	})
	if err != nil || worker != t.WorkerID {
		writeErr(w, r, forbidden("session no longer authorized"))
		return
	}
	conn, err := websocket.Accept(w, r, s.acceptOpts())
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 10)
	defer conn.CloseNow() //nolint:errcheck
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	s.metrics.streams.Inc()
	defer s.metrics.streams.Dec()
	fps, _ := strconv.Atoi(r.URL.Query().Get("fps"))
	if fps <= 0 || fps > 8 {
		fps = 4
	}
	got := make(chan struct{}, 1)
	frames := make(chan []byte, 8)
	unsub, err := s.bus.Subscribe("df.stream."+t.Session+".out", func(b []byte) {
		select {
		case got <- struct{}{}:
		default:
		}
		select {
		case frames <- b:
		default: // drop frames for slow browsers; always prefer latest
		}
	})
	if err != nil {
		return
	}
	defer unsub()
	link := func(m contracts.LinkMessage) {
		m.SessionID, m.DeviceID = t.Session, t.DeviceID
		b, _ := json.Marshal(m)
		_ = s.bus.Publish("df.worker."+t.WorkerID+".link", b)
	}
	link(contracts.LinkMessage{Type: "stream.start", FPS: fps})
	defer link(contracts.LinkMessage{Type: "stream.stop"})
	hello, _ := json.Marshal(map[string]any{"type": "session", "session_id": t.Session, "scope": t.Scope, "transport": "jpeg-websocket", "fps": fps})
	_ = conn.Write(ctx, websocket.MessageText, hello)
	go func() {
		timeout := time.NewTimer(8 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-got:
				timeout.Stop()
			case <-timeout.C:
				m, _ := json.Marshal(map[string]any{"type": "stream.error", "error": "no frames from worker (worker link not connected or device unavailable)"})
				_ = conn.Write(ctx, websocket.MessageText, m)
			case b := <-frames:
				if len(b) < 2 {
					continue
				}
				typ := websocket.MessageText
				if b[0] == 'b' {
					typ = websocket.MessageBinary
					s.metrics.frames.Inc()
				}
				wctx, c2 := context.WithTimeout(ctx, 5*time.Second)
				err := conn.Write(wctx, typ, b[1:])
				c2()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	// Control input is bounded per connection: humans do not need more, and it caps the load a
	// single session can put on a worker and device.
	inputs := rate.NewLimiter(rate.Limit(20), 40)
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m browserMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "input":
			if t.Scope != "control" {
				e, _ := json.Marshal(map[string]any{"type": "input.error", "error": "view-only session"})
				_ = conn.Write(ctx, websocket.MessageText, e)
				continue
			}
			if !inputs.Allow() {
				e, _ := json.Marshal(map[string]any{"type": "input.error", "error": "rate limited"})
				_ = conn.Write(ctx, websocket.MessageText, e)
				continue
			}
			if m.Event == nil || m.Event.Validate() != nil {
				e, _ := json.Marshal(map[string]any{"type": "input.error", "error": "invalid input event"})
				_ = conn.Write(ctx, websocket.MessageText, e)
				continue
			}
			link(contracts.LinkMessage{Type: "input", Event: m.Event, Record: m.Record})
		case "fps":
			if m.FPS >= 1 && m.FPS <= 8 {
				link(contracts.LinkMessage{Type: "stream.start", FPS: m.FPS})
			}
		}
	}
}

// eventsWS streams tenant events (device/run/alert updates) to the UI.
func (s *Server) eventsWS(w http.ResponseWriter, r *http.Request) {
	t, err := auth.VerifyTicket(s.cfg.TicketSecret, r.URL.Query().Get("ticket"), "events")
	if err != nil {
		writeErr(w, r, errf(401, "invalid_ticket", "%v", err))
		return
	}
	conn, err := websocket.Accept(w, r, s.acceptOpts())
	if err != nil {
		return
	}
	defer conn.CloseNow() //nolint:errcheck
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Hour)
	defer cancel()
	ch := make(chan []byte, 64)
	unsub, err := s.bus.Subscribe("df.events."+t.TenantID, func(b []byte) {
		select {
		case ch <- b:
		default:
		}
	})
	if err != nil {
		return
	}
	defer unsub()
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-ch:
			if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
				return
			}
		case <-ping.C:
			if err := conn.Ping(ctx); err != nil {
				return
			}
		}
	}
}

func init() {
	go func() {
		for range time.Tick(time.Minute) {
			now := time.Now().Unix()
			usedSessions.Range(func(k, v any) bool {
				if v.(int64) < now {
					usedSessions.Delete(k)
				}
				return true
			})
		}
	}()
}
