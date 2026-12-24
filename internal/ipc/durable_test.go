// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tanguc/ay-logbook/internal/config"
)

func durableClient(t *testing.T, socket, dir string) *Client {
	t.Helper()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := newClient(1 << 20)
	c.durable = true
	c.spillFailed.Store(true)
	q := config.QueueSettings{Path: dir, Internal: true, MaxGiB: 5}
	go c.runDurable(socket, q, func(config.QueueSettings) error { return nil })
	wait(t, func() bool { return !c.Blocked() })
	return c
}

func pendingCount(t *testing.T, dir string) int {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.pending"))
	if err != nil {
		t.Fatal(err)
	}
	return len(matches)
}

func TestDurableSpillSurvivesClientRestartAndRetainsUntilWriterACK(t *testing.T) {
	path, dir := socket(t), t.TempDir()
	c := durableClient(t, path, dir)
	for _, kind := range []string{"request", "output", "completion"} {
		if !c.Submit(Message{Kind: kind, ID: "r", Body: []byte(kind), Headers: http.Header{"Authorization": {"keep-out"}, "X-Test": {"keep"}}}) {
			t.Fatal("submit rejected")
		}
	}
	c.Close()
	if pendingCount(t, dir) == 0 {
		t.Fatal("absent writer lost spill")
	}
	var reject atomic.Bool
	reject.Store(true)
	var received atomic.Int64
	startServer(t, path, func(m Message) bool {
		if reject.Load() {
			return false
		}
		for _, entry := range m.Batch {
			if entry.Headers.Get("Authorization") != "" || string(entry.Body) != entry.Kind {
				t.Error("payload changed or auth leaked")
			}
			received.Add(1)
		}
		return true
	}, func() bool { return reject.Load() }, io.Discard)
	c = durableClient(t, path, dir)
	defer c.Close()
	if pendingCount(t, dir) == 0 {
		t.Fatal("rejected writer reply removed spill")
	}
	reject.Store(false)
	wait(t, func() bool { return pendingCount(t, dir) == 0 })
	if received.Load() != 3 {
		t.Fatalf("got %d messages", received.Load())
	}
}

func TestDurableReplayRetainsMalformedSpill(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.WriteFile(filepath.Join(dir, "bad.pending"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	c := &Client{}
	if err := c.replayFile(context.Background(), root, "bad.pending", socket(t)); err == nil {
		t.Fatal("incomplete spill replayed")
	}
	if pendingCount(t, dir) != 1 {
		t.Fatal("corrupt spill was pruned")
	}
}

func TestDurableSpillRejectsWrongVolumeAndSecondProducer(t *testing.T) {
	c := newClient(4096)
	c.durable = true
	c.spillFailed.Store(true)
	go c.runDurable(socket(t), config.QueueSettings{Internal: true}, func(config.QueueSettings) error { return errors.New("wrong disk") })
	if !c.Blocked() {
		t.Fatal("wrong volume admitted")
	}
	c.Close()
	dir, path := t.TempDir(), socket(t)
	first := durableClient(t, path, dir)
	defer first.Close()
	second := newClient(4096)
	second.durable = true
	second.spillFailed.Store(true)
	go second.runDurable(path, config.QueueSettings{Path: dir, Internal: true}, func(config.QueueSettings) error { return nil })
	defer second.Close()
	if !second.Blocked() {
		t.Fatal("second spool owner admitted")
	}
}

func TestDurableReplayRejectsMemoryOnlyACK(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	m := Message{Version: Version, Producer: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Sequence: 1, Kind: "request", ID: "r", Durable: true, ObservedAt: time.Now()}
	b, _ := json.Marshal(m)
	if err := persist(root, config.QueueSettings{MaxGiB: 1}, m.Producer, []frame{{seq: 1, b: b}}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var batch Message
		if Read(conn, &batch) != nil {
			return
		}
		ack, _ := json.Marshal(Reply{Version: Version, Sequence: batch.Sequence, Epoch: "old-writer", Accepted: true})
		_ = Write(conn, ack)
	}()
	names, _, err := pending(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&Client{}).replayFile(context.Background(), root, names[0], path); err == nil {
		t.Fatal("memory ACK discarded durable spill")
	}
	if pendingCount(t, dir) != 1 {
		t.Fatal("spill lost before durable ACK")
	}
}

func TestSpillStoresMoreThanMemoryBudgetWhileWriterAbsent(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	c := durableClient(t, path, dir)
	defer c.Close()
	for i := 0; i < 16; i++ {
		if !c.Submit(Message{Kind: "output", ID: "r", Body: make([]byte, 128<<10)}) {
			t.Fatal("capture dropped")
		}
		wait(t, func() bool { n, _ := c.Pending(); return n == 0 })
	}
	if c.Dropped() != 0 || pendingCount(t, dir) == 0 {
		t.Fatal("writer outage did not spill to disk")
	}
}

func TestSpillCapacityRejectsWrite(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := persist(root, config.QueueSettings{MaxGiB: 0}, "producer", []frame{{seq: 1, b: []byte("keep")}}); err == nil {
		t.Fatal("zero capacity accepted")
	}
}

// a full disk must not latch the client closed: captures wait in memory and
// flush once a write succeeds again
func TestDurableSpillWriteFailureKeepsAdmittingAndRecovers(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var full atomic.Bool
	full.Store(true)
	var written atomic.Int64
	writer := func(_ *os.Root, _ config.QueueSettings, _ string, frames []frame) error {
		if full.Load() {
			return errors.New("archive queue capacity exhausted")
		}
		written.Add(int64(len(frames)))
		return nil
	}
	c := newClient(1 << 20)
	c.durable = true
	c.spillFailed.Store(true)
	go c.runDurable(path, config.QueueSettings{Path: dir, Internal: true, MaxGiB: 5}, func(config.QueueSettings) error { return nil }, writer)
	defer c.Close()
	wait(t, func() bool { return !c.Blocked() })
	if !c.Submit(Message{Kind: "request", ID: "r1", Body: []byte("x")}) {
		t.Fatal("submit refused while the disk is full")
	}
	wait(t, func() bool { return c.spillRetrying.Load() })
	if c.Blocked() {
		t.Fatal("a failing write latched admission closed")
	}
	if !c.Submit(Message{Kind: "output", ID: "r1", Body: []byte("y")}) {
		t.Fatal("second submit refused while retrying")
	}
	full.Store(false)
	wait(t, func() bool { n, _ := c.Pending(); return n == 0 && written.Load() >= 2 })
	if c.spillRetrying.Load() || c.Blocked() {
		t.Fatal("client did not recover after space came back")
	}
}

func spillFile(t *testing.T, root *os.Root, producer string, seq uint64) {
	t.Helper()
	m := Message{Version: Version, Producer: producer, Sequence: seq, Kind: "output", ID: "r", Durable: true, ObservedAt: time.Now()}
	b, _ := json.Marshal(m)
	if err := persist(root, config.QueueSettings{MaxGiB: 1}, producer, []frame{{seq: seq, b: b}}); err != nil {
		t.Fatal(err)
	}
}

// a later batch can reach the writer before an earlier one; refusing the earlier
// batch for good would stall the in-order replay behind it
func TestWriterAcceptsLateDurableBatch(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	producer := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	var stored []uint64
	startServer(t, path, func(m Message) bool { stored = append(stored, m.Sequence); return true }, func() bool { return false }, io.Discard)
	spillFile(t, root, producer, 9)
	names, _, _ := pending(root)
	if err := (&Client{}).replayFile(context.Background(), root, names[0], path); err != nil {
		t.Fatal(err)
	}
	spillFile(t, root, producer, 8)
	names, _, _ = pending(root)
	if err := (&Client{}).replayFile(context.Background(), root, names[0], path); err != nil {
		t.Fatalf("late batch refused: %v", err)
	}
	if pendingCount(t, dir) != 0 || len(stored) != 2 || stored[1] != 8 {
		t.Fatalf("stored %v, %d pending", stored, pendingCount(t, dir))
	}
}

func TestReplaySkipsRefusedFileAndSetsItAside(t *testing.T) {
	old := maxRefusals
	maxRefusals = 2
	t.Cleanup(func() { maxRefusals = old })
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// sorts first and can never be sent
	if err := os.WriteFile(filepath.Join(dir, "0-bad.pending"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	producer := "cccccccccccccccccccccccccccccccc"
	spillFile(t, root, producer, 1)
	var received atomic.Int64
	startServer(t, path, func(m Message) bool { received.Add(1); return true }, func() bool { return false }, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); (&Client{}).replay(ctx, root, path) }()
	wait(t, func() bool { return received.Load() == 1 })
	// a later file keeps the writer proven healthy across passes
	spillFile(t, root, producer, 2)
	wait(t, func() bool { _, err := os.Stat(filepath.Join(dir, "0-bad.pending.rejected")); return err == nil })
	cancel()
	<-done
	if pendingCount(t, dir) != 0 || received.Load() != 2 {
		t.Fatalf("%d pending, %d received", pendingCount(t, dir), received.Load())
	}
}

func TestReplayStopsWhenWriterRefusesEverything(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	producer := "dddddddddddddddddddddddddddddddd"
	for seq := uint64(1); seq <= 20; seq++ {
		spillFile(t, root, producer, seq)
	}
	var attempts atomic.Int64
	startServer(t, path, func(m Message) bool { attempts.Add(1); return false }, func() bool { return true }, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); (&Client{}).replay(ctx, root, path) }()
	wait(t, func() bool { return attempts.Load() >= int64(maxConsecutiveRefusals+1) })
	cancel()
	<-done
	matches, _ := filepath.Glob(filepath.Join(dir, "*.rejected"))
	if pendingCount(t, dir) != 20 || len(matches) != 0 {
		t.Fatalf("refusing writer lost or set aside spill: %d pending, %d rejected", pendingCount(t, dir), len(matches))
	}
}

// a healthy writer takes captures from memory, so the spill disk sees no writes
func TestDurableHealthyWriterLeavesNoSpill(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	var received atomic.Int64
	startServer(t, path, func(m Message) bool { received.Add(int64(len(m.Batch))); return true }, func() bool { return false }, io.Discard)
	var spilled atomic.Int64
	writer := func(root *os.Root, q config.QueueSettings, producer string, frames []frame) error {
		spilled.Add(int64(len(frames)))
		return persist(root, q, producer, frames)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := newClient(1 << 20)
	c.durable = true
	c.spillFailed.Store(true)
	go c.runDurable(path, config.QueueSettings{Path: dir, Internal: true, MaxGiB: 5}, func(config.QueueSettings) error { return nil }, writer)
	defer c.Close()
	wait(t, func() bool { return !c.Blocked() })
	for _, kind := range []string{"request", "output", "completion"} {
		if !c.Submit(Message{Kind: kind, ID: "r", Body: []byte(kind)}) {
			t.Fatal("submit rejected")
		}
	}
	wait(t, func() bool { return received.Load() == 3 })
	if spilled.Load() != 0 || pendingCount(t, dir) != 0 {
		t.Fatalf("healthy writer still spilled %d frames", spilled.Load())
	}
}

// while older spill files wait, new captures queue behind them instead of overtaking
func TestDurableNewBatchWaitsBehindOlderSpill(t *testing.T) {
	dir, path := t.TempDir(), socket(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	spillFile(t, root, "cccccccccccccccccccccccccccccccc", 1)
	c := newClient(1 << 20)
	c.ctx, c.cancel = context.WithCancel(context.Background())
	defer c.cancel()
	var direct atomic.Bool
	startServer(t, path, func(m Message) bool { direct.Store(true); return true }, func() bool { return false }, io.Discard)
	m := Message{Version: Version, Producer: c.producer, Sequence: 1, Kind: "output", ID: "r", Durable: true, ObservedAt: time.Now()}
	b, _ := json.Marshal(m)
	if err := c.deliver(root, config.QueueSettings{MaxGiB: 1}, path, []frame{{seq: 1, b: b}}, persist); err != nil {
		t.Fatal(err)
	}
	if direct.Load() || pendingCount(t, dir) != 2 {
		t.Fatalf("batch overtook the spill (direct %v, %d pending)", direct.Load(), pendingCount(t, dir))
	}
}
