// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package sender

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	archive "github.com/tanguc/ay-logbook"
	"github.com/tanguc/ay-logbook/internal/queue"
)

var (
	ErrCorrupt   = errors.New("archive segment failed integrity verification")
	ErrProtocol  = errors.New("archive receiver returned an incompatible acknowledgement")
	ErrTransport = errors.New("archive receiver transport failed")
	ErrTimeout   = errors.New("archive receiver deadline exceeded")
	ErrQueue     = errors.New("archive queue unavailable or generation changed")
	ErrState     = errors.New("archive sender retry state unavailable")
	ErrBusy      = errors.New("archive sender drain already active")
)

const receiverCommand = "/usr/local/bin/llm-archive-receive"

func validHex(s string, size int) bool {
	if len(s) != size || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func validSegment(s queue.Segment) bool {
	return validHex(s.ID, 32) && validHex(s.SHA256, 64) && s.Bytes >= 0 && s.Generation != ""
}

func header(s queue.Segment) ([]byte, error) {
	if !validSegment(s) {
		return nil, ErrCorrupt
	}
	b, err := json.Marshal(struct {
		Version int    `json:"version"`
		ID      string `json:"id"`
		Bytes   int64  `json:"bytes"`
		SHA256  string `json:"sha256"`
		Format  string `json:"format"`
	}{1, s.ID, s.Bytes, s.SHA256, archive.Format})
	return append(b, '\n'), err
}

func parseACK(data []byte, s queue.Segment) (queue.Receipt, error) {
	var receipt queue.Receipt
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return receipt, ErrProtocol
	}
	fields := make(map[string]json.RawMessage, 6)
	for d.More() {
		t, err = d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return receipt, ErrProtocol
		}
		switch key {
		case "version", "stored", "id", "bytes", "sha256", "relative_path":
		default:
			return receipt, ErrProtocol
		}
		if _, exists := fields[key]; exists {
			return receipt, ErrProtocol
		}
		var value json.RawMessage
		if d.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return receipt, ErrProtocol
		}
		fields[key] = value
	}
	if t, err = d.Token(); err != nil || t != json.Delim('}') || len(fields) != 6 {
		return receipt, ErrProtocol
	}
	if _, err = d.Token(); err != io.EOF {
		return receipt, ErrProtocol
	}
	b, err := json.Marshal(fields)
	if err != nil || json.Unmarshal(b, &receipt) != nil {
		return receipt, ErrProtocol
	}
	if receipt.Version != 1 || !receipt.Stored || receipt.ID != s.ID || receipt.Bytes != s.Bytes || receipt.SHA256 != s.SHA256 || !validRelativePath(receipt.RelativePath, s.ID) {
		return queue.Receipt{}, ErrProtocol
	}
	return receipt, nil
}

func validRelativePath(p, senderID string) bool {
	if len(p) != 92 || path.IsAbs(p) || path.Clean(p) != p || !validHex(senderID, 32) {
		return false
	}
	parts := strings.Split(p, "/")
	if len(parts) != 5 || parts[0] != "records" || len(parts[1]) != 4 || len(parts[2]) != 2 || len(parts[3]) != 2 {
		return false
	}
	date := strings.Join(parts[1:4], "/")
	parsed, err := time.Parse("2006/01/02", date)
	if err != nil || parsed.Year() < 1 || parsed.Format("2006/01/02") != date {
		return false
	}
	// the date belongs to the receiver's UTC clock, not the sender's capture time
	name := parts[4]
	prefix := senderID + "-"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".archive") {
		return false
	}
	return validHex(strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".archive"), 32)
}
