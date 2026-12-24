// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package writer

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tanguc/ay-logbook/internal/config"
	"github.com/tanguc/ay-logbook/internal/ipc"
	"github.com/tanguc/ay-logbook/internal/queue"
	"github.com/tanguc/ay-logbook/internal/tee"
	"github.com/tanguc/ay-logbook/internal/usage"
)

type store interface {
	tee.Sink
	Close() error
}

type slot struct {
	q     config.QueueSettings
	name  string
	store store
	after time.Time
}

type Writer struct {
	mu      sync.Mutex
	slots   []slot
	targets atomic.Pointer[[]tee.Target]
	tee     *tee.Tee
	log     *slog.Logger
	opener  func(config.QueueSettings) (store, error)
	// optional: a usage ledger failure never refuses or defers an archive batch
	usage *usage.Ledger
	// names the client of each usage line; nil leaves it out
	clients usage.Labels
	// durable batches and messages stored since the last minute summary
	storedBatches, storedMessages atomic.Uint64
}

func New(cfg config.Settings, log *slog.Logger) *Writer {
	w := &Writer{log: log, slots: []slot{{q: cfg.Queue, name: "primary"}}, opener: func(q config.QueueSettings) (store, error) { return queue.OpenSpool(q) }}
	if cfg.Fallback != nil {
		w.slots = append(w.slots, slot{q: *cfg.Fallback, name: "fallback"})
	}
	if cfg.UsageLedger != "" {
		ledger, err := usage.Open(cfg.UsageLedger, "usage")
		if err != nil {
			log.Warn("usage ledger unavailable", "error", err.Error())
		} else {
			w.usage = ledger
		}
	}
	if cfg.ClientLabels != "" {
		labels, err := usage.LoadLabels(cfg.ClientLabels)
		if err != nil {
			log.Warn("client labels unavailable, usage lines go without a client", "error", err.Error())
		} else {
			w.clients = labels
		}
	}
	w.refresh()
	opts := tee.DefaultOptions()
	opts.Logger = log
	opts.Targets = w.current
	opts.OnSinkError = w.failed
	w.tee = tee.New(opts)
	return w
}

func (w *Writer) current() []tee.Target {
	if p := w.targets.Load(); p != nil {
		return *p
	}
	return nil
}

func (w *Writer) Blocked() bool { return len(w.current()) == 0 }

func (w *Writer) publish() {
	var targets []tee.Target
	for _, s := range w.slots {
		if s.store != nil {
			targets = append(targets, tee.Target{Name: s.name, Sink: s.store})
		}
	}
	w.targets.Store(&targets)
}

func (w *Writer) refresh() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.slots {
		s := &w.slots[i]
		if s.store != nil || time.Now().Before(s.after) {
			continue
		}
		start := time.Now()
		f, err := w.opener(s.q)
		if err != nil {
			s.after = time.Now().Add(30 * time.Second)
			w.log.Warn("queue open failed", "queue", s.name, "error", err.Error(), "retry_at", s.after)
			continue
		}
		s.store = f
		w.log.Info("queue opened", "queue", s.name, "open_ms", time.Since(start).Milliseconds())
	}
	w.publish()
}

func (w *Writer) failed(s tee.Sink, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.slots {
		q := &w.slots[i]
		if q.store == nil || tee.Sink(q.store) != s {
			continue
		}
		_ = q.store.Close()
		q.store = nil
		q.after = time.Now().Add(30 * time.Second)
		w.log.Error("queue retired", "queue", q.name, "error", err.Error(), "retry_at", q.after)
	}
	w.publish()
}

func (w *Writer) Handle(m ipc.Message) bool {
	if m.Durable {
		return w.durable(m)
	}
	if m.Gap {
		w.tee.MarkIncomplete(m.Producer)
	}
	key := m.Producer + "/" + m.ID
	switch m.Kind {
	case "request":
		err := w.tee.Begin(tee.Request{ID: key, NativeID: m.ID, Producer: m.Producer, Protocol: m.Protocol, Model: m.Model, Stream: m.Stream, Headers: m.Headers, Body: m.Body})
		if err != nil && !errors.Is(err, tee.ErrDuplicate) {
			w.log.Warn("request copy rejected", "request", m.ID, "producer", m.Producer, "error", err.Error())
			return false
		}
		return true
	case "output":
		return w.tee.Output(key, m.Body, m.Status)
	case "completion":
		return w.tee.Complete(key, m.Outcome, m.Status)
	default:
		w.log.Warn("unknown capture message", "kind", m.Kind)
		return false
	}
}

func (w *Writer) Run(ctx context.Context, socket string) error {
	manager, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		seconds := 0
		for {
			select {
			case <-manager.Done():
				return
			case <-tick.C:
				if seconds++; seconds%60 == 0 {
					w.logStored()
				}
				w.refresh()
				for _, t := range w.current() {
					if err := t.Sink.Sync(); err != nil {
						w.failed(t.Sink, err)
					}
				}
			}
		}
	}()
	err := ipc.Serve(ctx, socket, w.Handle, w.Blocked, w.log)
	stop()
	<-done
	w.Close()
	return err
}

func (w *Writer) Close() {
	w.tee.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.slots {
		if s := w.slots[i].store; s != nil {
			_ = s.Close()
			w.slots[i].store = nil
		}
	}
	w.publish()
	if w.usage != nil {
		_ = w.usage.Close()
	}
}

// one line a minute replaces a line per stored batch (about 1 GB in two weeks);
// the batch rate is the writer's health signal in durable mode
func (w *Writer) logStored() {
	w.log.Info("durable stats", "batches", w.storedBatches.Swap(0), "messages", w.storedMessages.Swap(0))
}
