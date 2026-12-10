// Package bus provides the event bus: NATS (JetStream for jobs) or an in-memory implementation.
package bus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Bus is the messaging abstraction used by the control plane.
type Bus interface {
	// Publish is fire-and-forget (events, stream frames, link messages).
	Publish(subject string, data []byte) error
	// PublishDurable stores the message in JetStream with de-duplication by msgID (jobs from the outbox).
	PublishDurable(ctx context.Context, subject, msgID string, data []byte) error
	// Subscribe registers a handler; the returned func unsubscribes.
	Subscribe(subject string, fn func([]byte)) (func(), error)
	// SubscribeDurable receives only messages stored by PublishDurable (de-duplicated), new ones only.
	SubscribeDurable(ctx context.Context, subject string, fn func([]byte)) (func(), error)
	Healthy() bool
	Close()
}

// Memory is a single-process bus for tests and single-node development.
type Memory struct {
	mu   sync.RWMutex
	subs map[int]memSub
	next int
	// Durable keeps the last durable messages for inspection in tests.
	Durable []string
	seen    map[string]bool
}

type memSub struct {
	subject string
	fn      func([]byte)
}

// NewMemory creates an in-memory bus.
func NewMemory() *Memory { return &Memory{subs: map[int]memSub{}, seen: map[string]bool{}} }

func match(pattern, subject string) bool {
	if pattern == subject {
		return true
	}
	pp, sp := strings.Split(pattern, "."), strings.Split(subject, ".")
	for i, p := range pp {
		if p == ">" {
			return len(sp) > i
		}
		if i >= len(sp) || (p != "*" && p != sp[i]) {
			return false
		}
	}
	return len(pp) == len(sp)
}

func (m *Memory) Publish(subject string, data []byte) error {
	m.mu.RLock()
	var fns []func([]byte)
	for _, s := range m.subs {
		if match(s.subject, subject) {
			fns = append(fns, s.fn)
		}
	}
	m.mu.RUnlock()
	for _, fn := range fns {
		cp := append([]byte(nil), data...)
		fn(cp)
	}
	return nil
}

func (m *Memory) PublishDurable(ctx context.Context, subject, msgID string, data []byte) error {
	m.mu.Lock()
	dup := m.seen[msgID]
	m.seen[msgID] = true
	if !dup {
		m.Durable = append(m.Durable, subject)
	}
	m.mu.Unlock()
	if dup {
		return nil
	}
	return m.Publish(subject, data)
}

func (m *Memory) Subscribe(subject string, fn func([]byte)) (func(), error) {
	m.mu.Lock()
	id := m.next
	m.next++
	m.subs[id] = memSub{subject, fn}
	m.mu.Unlock()
	return func() { m.mu.Lock(); delete(m.subs, id); m.mu.Unlock() }, nil
}

// SubscribeDurable on the memory bus behaves like Subscribe (PublishDurable already de-duplicates).
func (m *Memory) SubscribeDurable(ctx context.Context, subject string, fn func([]byte)) (func(), error) {
	return m.Subscribe(subject, fn)
}

func (m *Memory) Healthy() bool { return true }
func (m *Memory) Close()        {}

// NATS is the production bus.
type NATS struct {
	nc       *nats.Conn
	js       jetstream.JetStream
	embedded *server.Server
}

// JobsStream is the JetStream stream holding job wake-ups.
const JobsStream = "DF_JOBS"

// ConnectNATS connects to url, or starts an embedded server when url == "embedded".
func ConnectNATS(ctx context.Context, url, dataDir string) (*NATS, error) {
	n := &NATS{}
	opts := []nats.Option{nats.Name("droidfleet-control-plane"), nats.MaxReconnects(-1), nats.ReconnectWait(time.Second)}
	if url == "embedded" {
		ns, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dataDir, NoSigs: true, MaxPayload: 4 << 20})
		if err != nil {
			return nil, fmt.Errorf("embedded nats: %w", err)
		}
		go ns.Start()
		if !ns.ReadyForConnections(10 * time.Second) {
			return nil, errors.New("embedded nats not ready")
		}
		n.embedded = ns
		opts = append(opts, nats.InProcessServer(ns))
		url = ns.ClientURL()
	}
	nc, err := nats.Connect(url, opts...)
	if err != nil {
		return nil, fmt.Errorf("connect nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, err
	}
	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name: JobsStream, Subjects: []string{"df.jobs.>"}, Storage: jetstream.FileStorage,
		MaxAge: 24 * time.Hour, Duplicates: 10 * time.Minute, Retention: jetstream.LimitsPolicy,
	})
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("create stream: %w", err)
	}
	n.nc, n.js = nc, js
	return n, nil
}

func (n *NATS) Publish(subject string, data []byte) error { return n.nc.Publish(subject, data) }

func (n *NATS) PublishDurable(ctx context.Context, subject, msgID string, data []byte) error {
	_, err := n.js.Publish(ctx, subject, data, jetstream.WithMsgID(msgID))
	return err
}

func (n *NATS) Subscribe(subject string, fn func([]byte)) (func(), error) {
	s, err := n.nc.Subscribe(subject, func(m *nats.Msg) { fn(m.Data) })
	if err != nil {
		return nil, err
	}
	return func() { _ = s.Unsubscribe() }, nil
}

// SubscribeDurable uses an ordered JetStream consumer starting at new messages.
func (n *NATS) SubscribeDurable(ctx context.Context, subject string, fn func([]byte)) (func(), error) {
	c, err := n.js.OrderedConsumer(ctx, JobsStream, jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{subject}, DeliverPolicy: jetstream.DeliverNewPolicy,
	})
	if err != nil {
		return nil, err
	}
	cc, err := c.Consume(func(m jetstream.Msg) { fn(m.Data()) })
	if err != nil {
		return nil, err
	}
	return cc.Stop, nil
}

func (n *NATS) Healthy() bool { return n.nc.IsConnected() }

// StreamInfo returns message count of the jobs stream (for tests/diagnostics).
func (n *NATS) StreamMsgs(ctx context.Context) (uint64, error) {
	s, err := n.js.Stream(ctx, JobsStream)
	if err != nil {
		return 0, err
	}
	info, err := s.Info(ctx)
	if err != nil {
		return 0, err
	}
	return info.State.Msgs, nil
}

func (n *NATS) Close() {
	n.nc.Drain() //nolint:errcheck
	if n.embedded != nil {
		n.embedded.Shutdown()
	}
}
