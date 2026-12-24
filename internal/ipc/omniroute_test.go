// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package ipc

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOmniRouteNodeInterop(t *testing.T) {
	fixture := os.Getenv("ARCHIVE_NODE_INTEROP")
	if fixture == "" {
		t.Skip("build and set ARCHIVE_NODE_INTEROP for the Node producer gate")
	}
	node := os.Getenv("ARCHIVE_NODE")
	if node == "" {
		t.Fatal("ARCHIVE_NODE is required for the interop gate")
	}
	dir, err := os.MkdirTemp("/tmp", "ar-node-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var messages []Message
	path := filepath.Join(dir, "writer.sock")
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, path, func(m Message) bool {
			mu.Lock()
			defer mu.Unlock()
			messages = append(messages, m)
			return true
		}, func() bool { return false }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Lstat(path); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cmd := exec.CommandContext(ctx, node, fixture, path)
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "TMPDIR=" + dir}
	output, err := cmd.CombinedOutput()
	cancel()
	if serverErr := <-done; serverErr != nil {
		t.Fatal(serverErr)
	}
	if err != nil || !strings.Contains(string(output), "interop_ok") {
		t.Fatalf("Node producer did not finish: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(messages) != 3 {
		t.Fatalf("received %d producer frames", len(messages))
	}
	for i, m := range messages {
		if m.Version != Version || m.Sequence != uint64(i+1) || len(m.Producer) != 32 || m.ID != "interop" {
			t.Fatal("producer identity or sequence mismatch")
		}
		if m.Producer != messages[0].Producer {
			t.Fatal("producer changed during capture")
		}
	}
	if messages[0].Kind != "request" || !bytes.Equal(messages[0].Body, []byte("{}")) || len(messages[0].Headers["Authorization"]) != 0 || messages[0].Headers.Get("X-Test") != "kept" {
		t.Fatal("request framing or auth-header exclusion mismatch")
	}
	if messages[1].Kind != "output" || !bytes.Equal(messages[1].Body, []byte{0, 255, 195, 169, 10}) {
		t.Fatal("binary output changed across Node/Go framing")
	}
	if messages[2].Kind != "completion" || messages[2].Outcome != "succeeded" {
		t.Fatal("completion framing mismatch")
	}
}
