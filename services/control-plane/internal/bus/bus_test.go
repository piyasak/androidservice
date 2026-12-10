package bus

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	cases := map[[2]string]bool{
		{"df.events.t1", "df.events.t1"}: true, {"df.events.*", "df.events.t1"}: true,
		{"df.>", "df.jobs.w1"}: true, {"df.events.t1", "df.events.t2"}: false, {"df.*", "df.a.b"}: false,
	}
	for k, want := range cases {
		if match(k[0], k[1]) != want {
			t.Errorf("match(%q,%q) != %v", k[0], k[1], want)
		}
	}
}

func testBus(t *testing.T, b Bus) {
	var got atomic.Int32
	unsub, err := b.SubscribeDurable(context.Background(), "df.jobs.w1", func([]byte) { got.Add(1) })
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	ctx := context.Background()
	for i := 0; i < 3; i++ { // same msg id three times: de-duplicated
		if err := b.PublishDurable(ctx, "df.jobs.w1", "m-1", []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	_ = b.PublishDurable(ctx, "df.jobs.w1", "m-2", []byte("y"))
	deadline := time.Now().Add(2 * time.Second)
	for got.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if got.Load() != 2 {
		t.Fatalf("expected 2 deliveries after de-duplication, got %d", got.Load())
	}
}

func TestMemoryBus(t *testing.T) { testBus(t, NewMemory()) }

func TestEmbeddedNATSJetStreamDedup(t *testing.T) {
	n, err := ConnectNATS(context.Background(), "embedded", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	testBus(t, n)
	msgs, err := n.StreamMsgs(context.Background())
	if err != nil || msgs != 2 {
		t.Fatalf("jetstream should hold 2 de-duplicated messages, got %d %v", msgs, err)
	}
}
