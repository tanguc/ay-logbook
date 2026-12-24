// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package record

import (
	"errors"
	"time"
)

// metadata is bounded independently of payload fragmentation; redaction belongs to the caller
func (e Event) ValidateMetadata() error {
	for _, value := range []string{e.NativeRequestID, e.Type, e.Phase, e.Protocol, e.Model, e.Outcome} {
		if len(value) > 256 {
			return errors.New("archive metadata too long")
		}
		for _, c := range value {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '/' || c == ':' || c == '@' || c == '+') {
				return errors.New("unsafe archive metadata")
			}
		}
	}
	if e.Type == "" || e.ChunkIndex < 0 || e.Status < 0 || e.Status > 599 {
		return errors.New("invalid archive event")
	}
	return nil
}

type Event struct {
	SchemaVersion   int            `json:"schema_version"`
	CaptureID       string         `json:"capture_id"`
	ProducerID      string         `json:"producer_id"`
	NativeRequestID string         `json:"native_request_id,omitempty"`
	Sequence        uint64         `json:"event_seq"`
	ObservedAt      time.Time      `json:"observed_at"`
	Type            string         `json:"event_type"`
	Phase           string         `json:"hook_stage,omitempty"`
	Protocol        string         `json:"protocol,omitempty"`
	Model           string         `json:"model,omitempty"`
	Outcome         string         `json:"outcome,omitempty"`
	Payload         []byte         `json:"payload_b64,omitempty"`
	ChunkIndex      int            `json:"chunk_index,omitempty"`
	Status          int            `json:"status,omitempty"`
	FragmentIndex   int            `json:"fragment_index,omitempty"`
	FragmentCount   int            `json:"fragment_count,omitempty"`
	TraceID         string         `json:"trace_id,omitempty"`
	Metadata        *Metadata      `json:"metadata,omitempty"`
	Filter          *PayloadFilter `json:"payload_filter,omitempty"`
}
