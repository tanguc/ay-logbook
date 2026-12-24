// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package ipc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/tanguc/ay-logbook/internal/config"
	"github.com/tanguc/ay-logbook/internal/queue"
)

// the disk worker never holds the callback mutex across a filesystem call
// pending files survive producer restarts and are removed only after a durable writer reply
// a healthy writer takes batches straight from memory; the spill is written only when it is not
func NewDurableClient(socket string, maxBytes int, spill config.QueueSettings) *Client {
	c := newClient(maxBytes)
	c.durable = true
	c.spillFailed.Store(true)
	go c.runDurable(socket, spill, queue.CheckVolume)
	return c
}

func (c *Client) runDurable(socket string, q config.QueueSettings, check func(config.QueueSettings) error, writers ...func(*os.Root, config.QueueSettings, string, []frame) error) {
	defer close(c.done)
	write := persist
	if len(writers) > 0 {
		write = writers[0]
	}
	// configured paths must already exist on the expected internal volume
	if !q.Internal || check(q) != nil {
		c.spillFailed.Store(true)
		<-c.ctx.Done()
		return
	}
	root, err := os.OpenRoot(q.Path)
	if err != nil {
		c.spillFailed.Store(true)
		<-c.ctx.Done()
		return
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !privateOwned(info, true) {
		c.spillFailed.Store(true)
		<-c.ctx.Done()
		return
	}
	lock, err := root.OpenFile("producer.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		c.spillFailed.Store(true)
		<-c.ctx.Done()
		return
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		c.spillFailed.Store(true)
		<-c.ctx.Done()
		return
	}
	c.spillFailed.Store(false)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		c.replay(c.ctx, root, socket)
	}()
	defer func() { <-readerDone }()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	filter := archiveFilter{}
	var filtered []frame
	var originalCount, originalSize int
	for {
		c.mu.Lock()
		var frames []frame
		size := 0
		for _, f := range c.frames {
			if len(frames) > 0 && size+len(f.b) > 4<<20 {
				break
			}
			frames = append(frames, f)
			size += len(f.b)
		}
		c.mu.Unlock()
		if len(frames) > 0 {
			// retries reuse the transformed batch; stream state must not consume the same bytes twice
			if filtered == nil {
				filtered, err = filter.frames(frames)
				originalCount, originalSize = len(frames), size
			} else {
				err = nil
			}
			if err == nil {
				err = c.deliver(root, q, socket, filtered, write)
			}
			// a failed write (disk full, slow disk) is retried every tick with the
			// frames kept in memory; only an unusable spill dir blocks admission
			c.spillRetrying.Store(err != nil)
			if err == nil {
				c.mu.Lock()
				c.bytes -= originalSize
				for i := 0; i < originalCount; i++ {
					c.frames[i] = frame{}
				}
				c.frames = c.frames[originalCount:]
				c.mu.Unlock()
				filtered = nil
			}
		}
		if c.ctx.Err() != nil {
			c.mu.Lock()
			remaining := len(c.frames)
			c.mu.Unlock()
			if err != nil || remaining == 0 {
				return
			}
			continue
		}
		select {
		case <-c.ctx.Done():
			// one final persistence attempt, never wait for the writer to return
		case <-c.wake:
		case <-tick.C:
		}
	}
}

func privateOwned(info os.FileInfo, directory bool) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0077 == 0 &&
		(directory && info.IsDir() || !directory && info.Mode().IsRegular() && st.Nlink == 1)
}

func pending(root *os.Root) ([]string, uint64, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, 0, err
	}
	var names []string
	var used uint64
	for _, e := range entries {
		info, err := root.Lstat(e.Name())
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !privateOwned(info, false) {
			return nil, 0, errors.New("spill contains an unsafe entry")
		}
		used += uint64(info.Size())
		if strings.HasSuffix(e.Name(), ".pending") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, used, nil
}

func syncDir(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func persist(root *os.Root, q config.QueueSettings, producer string, frames []frame) error {
	_, used, err := pending(root)
	if err != nil {
		return err
	}
	var size uint64
	for _, f := range frames {
		size += uint64(len(f.b) + 1)
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	var fs syscall.Statfs_t
	err = syscall.Fstatfs(int(dir.Fd()), &fs)
	dir.Close()
	if err != nil {
		return err
	}
	if used+size > q.MaxGiB<<30 || fs.Bavail*uint64(fs.Bsize) < (q.MinFreeGiB<<30)+size {
		return queue.ErrCapacity
	}
	name := fmt.Sprintf("%s-%020d.pending", producer, frames[0].seq)
	tmp := fmt.Sprintf("%s.%d.tmp", name, time.Now().UnixNano())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	// failed temporary files are retained, never replayed as complete captures
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, frame := range frames {
		if _, err := w.Write(frame.b); err != nil {
			return err
		}
		if err := w.WriteByte('\n'); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		return err
	}
	if err := syncDir(root); err != nil {
		return err
	}
	return nil
}

// a file the writer refuses while it accepts the files behind it must not hold
// up the rest of the spill. It is retried every pass and set aside as .rejected
// after maxRefusals such passes; it stays on disk and counts toward the cap
var maxRefusals = 50

const maxConsecutiveRefusals = 8

var errSpillFile = errors.New("unusable spill file")

func (c *Client) replay(ctx context.Context, root *os.Root, socket string) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	refusals := map[string]int{}
	for ctx.Err() == nil {
		names, _, err := pending(root)
		if err == nil {
			var refused []string
			for _, name := range names {
				err := c.replayFile(ctx, root, name, socket)
				if err == nil {
					// the writer is healthy, so earlier refusals in this pass are about those files
					for _, r := range refused {
						refusals[r]++
						if refusals[r] >= maxRefusals && root.Rename(r, r+".rejected") == nil {
							delete(refusals, r)
							_ = syncDir(root)
						}
					}
					refused = nil
					continue
				}
				// an unreachable writer, or a run of refusals, means the writer is
				// unavailable rather than these files being bad
				if !errors.Is(err, errReply) && !errors.Is(err, errSpillFile) || len(refused) >= maxConsecutiveRefusals {
					break
				}
				refused = append(refused, name)
			}
			for r := range refusals {
				if !slices.Contains(names, r) {
					delete(refusals, r)
				}
			}
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func (c *Client) replayFile(ctx context.Context, root *os.Root, name, socket string) error {
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !privateOwned(info, false) || info.Size() > MaxFrame+1 {
		return fmt.Errorf("%w: unsafe", errSpillFile)
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFrame+2))
	if err != nil || len(b) == 0 || b[len(b)-1] != '\n' {
		return fmt.Errorf("%w: incomplete", errSpillFile)
	}
	messages, err := decode(bytes.Split(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\n'}))
	if err != nil {
		return err
	}
	if err := c.sendBatch(ctx, socket, messages, 30*time.Second); err != nil {
		return err
	}
	if err := root.Remove(name); err != nil {
		return err
	}
	return syncDir(root)
}

// a direct send gives up quickly: a slow writer costs a spill file, not a stalled capture loop
const directTimeout = 5 * time.Second

// delivers a batch straight to the writer and spills it only when that fails.
// Older spill files must go first, so while any wait the batch joins them
func (c *Client) deliver(root *os.Root, q config.QueueSettings, socket string, frames []frame, write func(*os.Root, config.QueueSettings, string, []frame) error) error {
	if names, _, err := pending(root); err == nil && len(names) == 0 {
		lines := make([][]byte, len(frames))
		for i, f := range frames {
			lines[i] = f.b
		}
		// a writer that stored the batch but whose reply was lost leaves a duplicate in
		// the spill; readers drop repeated (producer, sequence) identities
		if messages, err := decode(lines); err == nil && c.sendBatch(c.ctx, socket, messages, directTimeout) == nil {
			return nil
		}
	}
	return write(root, q, c.producer, frames)
}

func decode(lines [][]byte) ([]Message, error) {
	var messages []Message
	for _, line := range lines {
		var m Message
		if json.Unmarshal(line, &m) != nil || !m.Durable || m.Version != Version || len(m.Producer) != 32 || m.Sequence == 0 {
			return nil, fmt.Errorf("%w: invalid message", errSpillFile)
		}
		messages = append(messages, m)
	}
	if len(messages) == 0 {
		return nil, fmt.Errorf("%w: empty", errSpillFile)
	}
	return messages, nil
}

// returns nil only once the writer reports the batch durably stored
func (c *Client) sendBatch(ctx context.Context, socket string, messages []Message, timeout time.Duration) error {
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	// batch persistence makes a reply durable without one disk sync per stream chunk
	batch := Message{Version: Version, Producer: messages[0].Producer, Sequence: messages[len(messages)-1].Sequence, Kind: "batch", Durable: true, Batch: messages}
	payload, err := json.Marshal(batch)
	if err != nil || len(payload) > MaxFrame {
		return fmt.Errorf("%w: exceeds IPC limit", errSpillFile)
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := Write(conn, payload); err != nil {
		return err
	}
	var reply Reply
	if err := Read(conn, &reply); err != nil {
		return err
	}
	if reply.Version != Version || reply.Sequence != batch.Sequence || reply.Epoch == "" || !reply.Durable || !reply.Accepted {
		return errReply
	}
	c.health.Store(&health{blocked: reply.Blocked, at: time.Now()})
	return nil
}
