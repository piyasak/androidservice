package agent

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/piyasak/androidservice/adapters"
	"github.com/piyasak/androidservice/packages/contracts"
)

const maxStreams = 16

// link is the worker's outbound data-plane websocket (live view, remote input, recorder, cancellation).
type link struct {
	a         *Agent
	mu        sync.Mutex
	conn      *websocket.Conn
	wmu       sync.Mutex
	streams   map[string]*streamSess
	pwFocus   map[string]bool // device -> last tapped element was a password field
	Connected chan struct{}
	once      sync.Once
}

type streamSess struct {
	cancel context.CancelFunc
	fps    chan int
}

func newLink(a *Agent) *link {
	return &link{a: a, streams: map[string]*streamSess{}, pwFocus: map[string]bool{}, Connected: make(chan struct{})}
}

func (l *link) url() string {
	u := strings.TrimRight(l.a.c.Base, "/") + "/api/v1/worker/link"
	if strings.HasPrefix(u, "https://") {
		return "wss://" + strings.TrimPrefix(u, "https://")
	}
	return "ws://" + strings.TrimPrefix(u, "http://")
}

func (l *link) run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		h := http.Header{}
		h.Set("Authorization", "Worker "+l.a.c.Credential)
		dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		conn, _, err := websocket.Dial(dctx, l.url(), &websocket.DialOptions{HTTPHeader: h, HTTPClient: l.a.c.HTTP})
		cancel()
		if err != nil {
			slog.Warn("link dial failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		conn.SetReadLimit(1 << 20)
		l.mu.Lock()
		l.conn = conn
		l.mu.Unlock()
		l.once.Do(func() { close(l.Connected) })
		slog.Info("link connected")
		l.readLoop(ctx, conn)
		l.mu.Lock()
		l.conn = nil
		for id, s := range l.streams {
			s.cancel()
			delete(l.streams, id)
		}
		l.mu.Unlock()
		conn.CloseNow() //nolint:errcheck
	}
}

func (l *link) send(ctx context.Context, typ websocket.MessageType, b []byte) error {
	l.mu.Lock()
	conn := l.conn
	l.mu.Unlock()
	if conn == nil {
		return context.Canceled
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(wctx, typ, b)
}

func (l *link) sendJSON(ctx context.Context, m contracts.LinkMessage) {
	b, _ := json.Marshal(m)
	_ = l.send(ctx, websocket.MessageText, b)
}

func (l *link) readLoop(ctx context.Context, conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m contracts.LinkMessage
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "stream.start":
			l.startStream(ctx, m)
		case "stream.stop":
			l.mu.Lock()
			if s := l.streams[m.SessionID]; s != nil {
				s.cancel()
				delete(l.streams, m.SessionID)
			}
			l.mu.Unlock()
		case "input":
			go l.input(ctx, m)
		case "cancel":
			l.a.cancelRun(m.SessionID)
		}
	}
}

// deviceRuntime finds the runtime that owns a device.
func (l *link) deviceRuntime(ctx context.Context, dev string) (adapters.Runtime, adapters.Observed, error) {
	for name, rt := range l.a.runtimes {
		if c := l.a.caps[name]; !c.Supported {
			continue
		}
		if o, err := rt.Inspect(ctx, dev); err == nil {
			return rt, o, nil
		}
	}
	return nil, adapters.Observed{}, adapters.Errf(adapters.CodeNotFound, "stream", "device not on this worker")
}

func (l *link) startStream(ctx context.Context, m contracts.LinkMessage) {
	l.mu.Lock()
	if s := l.streams[m.SessionID]; s != nil {
		select {
		case s.fps <- m.FPS:
		default:
		}
		l.mu.Unlock()
		return
	}
	if len(l.streams) >= maxStreams {
		l.mu.Unlock()
		l.sendJSON(ctx, contracts.LinkMessage{Type: "stream.error", SessionID: m.SessionID, Error: "worker stream limit reached"})
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 31*time.Minute)
	s := &streamSess{cancel: cancel, fps: make(chan int, 1)}
	l.streams[m.SessionID] = s
	l.mu.Unlock()
	go func() {
		defer cancel()
		rt, o, err := l.deviceRuntime(sctx, m.DeviceID)
		if err != nil {
			l.sendJSON(ctx, contracts.LinkMessage{Type: "stream.error", SessionID: m.SessionID, Error: err.Error()})
			return
		}
		l.sendJSON(ctx, contracts.LinkMessage{Type: "stream.started", SessionID: m.SessionID, DeviceID: o.ID})
		fps := m.FPS
		if fps <= 0 || fps > 8 {
			fps = 4
		}
		var seq int64
		t := time.NewTicker(time.Second / time.Duration(fps))
		defer t.Stop()
		for {
			f, err := rt.Screenshot(sctx, m.DeviceID)
			if err != nil {
				if sctx.Err() != nil {
					return
				}
				l.sendJSON(ctx, contracts.LinkMessage{Type: "stream.error", SessionID: m.SessionID, Error: err.Error()})
				return
			}
			seq++
			hdr, _ := json.Marshal(contracts.FrameHeader{SessionID: m.SessionID, Seq: seq, TS: time.Now().UnixMilli(), Width: f.Width, Height: f.Height, CT: f.ContentType})
			buf := make([]byte, 2+len(hdr)+len(f.Data))
			binary.BigEndian.PutUint16(buf, uint16(len(hdr)))
			copy(buf[2:], hdr)
			copy(buf[2+len(hdr):], f.Data)
			if err := l.send(sctx, websocket.MessageBinary, buf); err != nil {
				return
			}
			select {
			case <-sctx.Done():
				return
			case nf := <-s.fps:
				if nf >= 1 && nf <= 8 {
					t.Reset(time.Second / time.Duration(nf))
				}
			case <-t.C:
			}
		}
	}()
}

// input applies a remote-control event. While recording, the step is derived from the accessibility
// tree and text typed into password fields is redacted here, at the source.
func (l *link) input(ctx context.Context, m contracts.LinkMessage) {
	ack := contracts.LinkMessage{Type: "input.ack", SessionID: m.SessionID}
	if m.Event == nil || m.Event.Validate() != nil {
		ack.Error = "invalid input"
		l.sendJSON(ctx, ack)
		return
	}
	ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rt, _, err := l.deviceRuntime(ictx, m.DeviceID)
	if err != nil {
		ack.Error = err.Error()
		l.sendJSON(ctx, ack)
		return
	}
	ev := *m.Event
	var rec *contracts.RecordedStep
	switch ev.Type {
	case "tap":
		var hit *adapters.UINode
		if tree, err := rt.UITree(ictx, m.DeviceID); err == nil {
			for _, n := range tree.Flatten() {
				n := n
				if n.Contains(ev.X, ev.Y) && (n.Clickable || n.ResourceID != "") && n.Class != "android.widget.FrameLayout" {
					hit = &n
				}
			}
		}
		l.mu.Lock()
		l.pwFocus[m.DeviceID] = hit != nil && hit.Password
		l.mu.Unlock()
		if m.Record {
			sel := map[string]any{"by": "coords", "x": ev.X, "y": ev.Y}
			switch {
			case hit != nil && hit.ResourceID != "":
				sel = map[string]any{"by": "id", "value": hit.ResourceID}
			case hit != nil && hit.Text != "" && !hit.Password:
				sel = map[string]any{"by": "text", "value": hit.Text}
			case hit != nil && hit.ContentDesc != "":
				sel = map[string]any{"by": "desc", "value": hit.ContentDesc}
			}
			rec = &contracts.RecordedStep{Type: "tap", Params: map[string]any{"selector": sel}}
		}
	case "text":
		if m.Record {
			l.mu.Lock()
			pw := l.pwFocus[m.DeviceID]
			l.mu.Unlock()
			if pw {
				rec = &contracts.RecordedStep{Type: "type_secret", Params: map[string]any{}, Redacted: true}
			} else {
				rec = &contracts.RecordedStep{Type: "type_text", Params: map[string]any{"text": ev.Text}}
			}
		}
	case "key":
		if m.Record {
			rec = &contracts.RecordedStep{Type: "key", Params: map[string]any{"key": ev.Key}}
		}
	case "swipe":
		if m.Record {
			rec = &contracts.RecordedStep{Type: "swipe", Params: map[string]any{"x1": ev.X, "y1": ev.Y, "x2": ev.X2, "y2": ev.Y2, "duration_ms": ev.DurationMS}}
		}
	}
	if err := rt.Input(ictx, m.DeviceID, ev); err != nil {
		ack.Error = err.Error()
	} else {
		ack.Recorded = rec
	}
	l.sendJSON(ctx, ack)
}
