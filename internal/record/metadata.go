// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package record

import (
	"net/http"
	"time"
)

// these fields are selected explicitly; never persist a native usage record wholesale
// the native record also carries the live client API key
type Metadata struct {
	Path          string `json:"http_path,omitempty"`
	ToFormat      string `json:"target_format,omitempty"`
	SelectedModel string `json:"selected_model,omitempty"`
	AuthRef       string `json:"auth_ref,omitempty"`
	AuthType      string `json:"auth_type,omitempty"`
	// sha-256 hex of the client api key that sent the request; the key itself never
	// leaves the plugin callback. readers map it to a label, see usage.Labels
	ClientRef       string      `json:"client_ref,omitempty"`
	Provider        string      `json:"provider,omitempty"`
	BaseURL         string      `json:"base_url,omitempty"`
	SessionID       string      `json:"session_id,omitempty"`
	ParentSessionID string      `json:"parent_session_id,omitempty"`
	AttemptID       string      `json:"attempt_id,omitempty"`
	StartedAt       *time.Time  `json:"started_at,omitempty"`
	CompletedAt     *time.Time  `json:"completed_at,omitempty"`
	LatencyMS       *float64    `json:"latency_ms,omitempty"`
	TTFTMS          *float64    `json:"ttft_ms,omitempty"`
	Failed          *bool       `json:"failed,omitempty"`
	Tokens          *Tokens     `json:"tokens,omitempty"`
	CostStatus      string      `json:"cost_status,omitempty"`
	RetryCoverage   string      `json:"retry_coverage,omitempty"`
	Unavailable     []string    `json:"unavailable,omitempty"`
	ResponseHeaders http.Header `json:"response_headers,omitempty"`
}

type Tokens struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	Reasoning     int64 `json:"reasoning"`
	Cached        int64 `json:"cached"`
	CacheRead     int64 `json:"cache_read"`
	CacheCreation int64 `json:"cache_creation"`
	Total         int64 `json:"total"`
}

type PayloadFilter struct {
	Mode          string `json:"mode"`
	Removed       int    `json:"signature_fields_removed,omitempty"`
	OriginalBytes int    `json:"original_bytes"`
	StoredBytes   int    `json:"stored_bytes"`
	Buffered      bool   `json:"buffered,omitempty"`
	Error         string `json:"error,omitempty"`
}
