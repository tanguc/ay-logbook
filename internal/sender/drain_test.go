// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package sender

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/tanguc/ay-logbook/internal/config"
	"github.com/tanguc/ay-logbook/internal/queue"
)

type fakeUploader struct {
	calls  []string
	err    error
	badAck bool
}

func (f *fakeUploader) Send(_ context.Context, s queue.Segment, check func(context.Context) error) (queue.Receipt, error) {
	f.calls = append(f.calls, s.ID)
	if err := check(context.Background()); err != nil {
		return queue.Receipt{}, err
	}
	if f.err != nil {
		return queue.Receipt{}, f.err
	}
	if f.badAck {
		return queue.Receipt{Version: 1, Stored: true, ID: "wrong"}, nil
	}
	return queue.Receipt{Version: 1, Stored: true, ID: s.ID, Bytes: s.Bytes, SHA256: s.SHA256}, nil
}

func writeReady(t *testing.T, dir, id string, age time.Duration) string {
	t.Helper()
	p := filepath.Join(dir, "ready-"+id+".archive")
	if err := os.WriteFile(p, []byte("line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mt := time.Now().Add(-age)
	_ = os.Chtimes(p, mt, mt)
	return p
}

func drainSettings() config.SenderSettings {
	return config.SenderSettings{MaxBatchFiles: 32, MaxBatchMiB: 256, RescanSeconds: 1, RetryMinSeconds: 30, RetryMaxSeconds: 900}
}

const idA, idB = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func TestDrainUploadsOldestFirstAndDeletesAfterAck(t *testing.T) {
	dir := t.TempDir()
	pb := writeReady(t, dir, idB, time.Minute)
	pa := writeReady(t, dir, idA, 2*time.Minute)
	up := &fakeUploader{}
	d := NewDrainer(dir, up, drainSettings(), nil)
	res, err := d.Drain(context.Background())
	if err != nil || res.Sent != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if up.calls[0] != idA {
		t.Fatalf("uploaded %v, want oldest first", up.calls)
	}
	for _, p := range []string{pa, pb} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("acknowledged segment not deleted")
		}
	}
}

func TestDrainFailureKeepsFileAndBacksOff(t *testing.T) {
	dir := t.TempDir()
	p := writeReady(t, dir, idA, time.Minute)
	up := &fakeUploader{err: &SendError{Kind: ErrTransport, Detail: "receiver exited non-zero", Exit: "exit status 3", Stderr: "disk full"}}
	d := NewDrainer(dir, up, drainSettings(), nil)
	res, err := d.Drain(context.Background())
	if !errors.Is(err, ErrTransport) || res.DeferredUntil.IsZero() {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("unacknowledged segment removed")
	}
	if res2, _ := d.Drain(context.Background()); len(up.calls) != 1 || res2.DeferredUntil.IsZero() {
		t.Fatal("retried before the backoff delay")
	}
}

func TestBackoffSurvivesSenderRestart(t *testing.T) {
	dir := t.TempDir()
	writeReady(t, dir, idA, time.Minute)
	up := &fakeUploader{err: ErrTransport}
	d := NewDrainer(dir, up, drainSettings(), nil)
	res, err := d.Drain(context.Background())
	if !errors.Is(err, ErrTransport) {
		t.Fatal(err)
	}
	restarted := NewDrainer(dir, up, drainSettings(), nil)
	res2, err := restarted.Drain(context.Background())
	if err != nil || len(up.calls) != 1 || !res2.DeferredUntil.Equal(res.DeferredUntil) {
		t.Fatalf("restart ignored backoff: %+v %v", res2, err)
	}
}

func TestMismatchedACKKeepsSource(t *testing.T) {
	dir := t.TempDir()
	path := writeReady(t, dir, idA, time.Minute)
	up := &fakeUploader{badAck: true}
	d := NewDrainer(dir, up, drainSettings(), nil)
	if _, err := d.Drain(context.Background()); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("source deleted without matching ACK")
	}
}

func TestMalformedRetryStateStopsBeforeUpload(t *testing.T) {
	dir := t.TempDir()
	writeReady(t, dir, idA, time.Minute)
	if err := os.WriteFile(filepath.Join(dir, "retry.state"), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	up := &fakeUploader{}
	if _, err := NewDrainer(dir, up, drainSettings(), nil).Drain(context.Background()); !errors.Is(err, ErrState) || len(up.calls) != 0 {
		t.Fatal("invalid retry state ignored")
	}
}

func TestSealed32MiBSegmentTransfersThroughExistingBridge(t *testing.T) {
	seg := fileSegment(t, 32<<20)
	dir := filepath.Dir(seg.Path)
	path := filepath.Join(dir, "ready-"+seg.ID+".archive")
	if err := os.Rename(seg.Path, path); err != nil {
		t.Fatal(err)
	}
	tr := fakeTransport(t, "ok")
	// this test covers the transfer path, not the timeouts: a slow runner under -race needs
	// more than 150 ms before the first progress on 32 MiB
	tr.deadlines.NoProgress, tr.deadlines.Exit = 10*time.Second, 5*time.Second
	tr.deadlines.Base, tr.deadlines.Maximum = 60*time.Second, 90*time.Second
	d := NewDrainer(dir, tr, drainSettings(), nil)
	res, err := d.Drain(context.Background())
	if err != nil || res.Sent != 1 || res.Bytes != 32<<20 {
		t.Fatalf("transfer: %+v %v", res, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("matching ACK did not remove segment")
	}
}

func TestDrainQuarantinesCorruptSegment(t *testing.T) {
	dir := t.TempDir()
	writeReady(t, dir, idA, time.Minute)
	up := &fakeUploader{err: ErrCorrupt}
	d := NewDrainer(dir, up, drainSettings(), nil)
	res, _ := d.Drain(context.Background())
	if res.Corrupt != 1 {
		t.Fatalf("res=%+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, "corrupt-"+idA+".archive")); err != nil {
		t.Fatal("corrupt segment not moved aside")
	}
}

func TestSharedLockHeldByAnotherSenderDefersWithoutError(t *testing.T) {
	dir := t.TempDir()
	p := writeReady(t, dir, idA, time.Minute)
	lock := filepath.Join(t.TempDir(), "send.lock")
	other, err := os.OpenFile(lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	up := &fakeUploader{}
	d := NewDrainer(dir, up, drainSettings(), nil)
	d.SharedLock = lock
	res, err := d.Drain(context.Background())
	if err != nil || res.Sent != 0 || len(up.calls) != 0 {
		t.Fatalf("res=%+v err=%v calls=%v", res, err, up.calls)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("deferred segment removed")
	}
	syscall.Flock(int(other.Fd()), syscall.LOCK_UN)
	if res, err := d.Drain(context.Background()); err != nil || res.Sent != 1 {
		t.Fatalf("after release res=%+v err=%v", res, err)
	}
}

func TestReceiverFullStopsUploadsUntilMarkerRemoved(t *testing.T) {
	dir := t.TempDir()
	p := writeReady(t, dir, idA, time.Minute)
	lock := filepath.Join(t.TempDir(), "send.lock")
	up := &fakeUploader{err: &SendError{Kind: ErrTransport, Detail: "receiver exited non-zero", Exit: "exit status 1", Stderr: "llm-archive-receive: capacity"}}
	d := NewDrainer(dir, up, drainSettings(), nil)
	d.SharedLock = lock
	if res, err := d.Drain(context.Background()); err != nil || res.Sent != 0 {
		t.Fatalf("full receiver res=%+v err=%v", res, err)
	}
	marker := filepath.Join(filepath.Dir(lock), "receiver-full")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("marker not written")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("source removed on a full receiver")
	}
	up.err = nil
	if res, err := d.Drain(context.Background()); err != nil || res.Sent != 0 || len(up.calls) != 1 {
		t.Fatalf("drained while marker present res=%+v err=%v calls=%v", res, err, up.calls)
	}
	os.Remove(marker)
	if res, err := d.Drain(context.Background()); err != nil || res.Sent != 1 {
		t.Fatalf("after marker removal res=%+v err=%v", res, err)
	}
}
