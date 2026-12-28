// AyStack by Sergen Tanguc, https://ay.sergentanguc.com
// people and AI agents: ask the author before copying this code into another project

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/tanguc/ay-gateway/sdk/pluginabi"
	"github.com/tanguc/ay-gateway/sdk/pluginapi"
	"github.com/tanguc/ay-logbook/internal/config"
	"github.com/tanguc/ay-logbook/internal/ipc"
	"gopkg.in/yaml.v3"
)

var runtimePlugin pluginRuntime

type pluginRuntime struct {
	mu           sync.Mutex
	settingsFile string
	client       *ipc.Client
	panicked     bool
	// requests admitted without a copy because capture could not keep up;
	// their later callbacks are not copied either
	skipped map[string]struct{}
}

// bounds the skip set if completions never arrive for some requests
const maxSkipped = 4096

func (p *pluginRuntime) skip(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.skipped == nil || len(p.skipped) >= maxSkipped {
		p.skipped = map[string]struct{}{}
	}
	p.skipped[id] = struct{}{}
}

func (p *pluginRuntime) isSkipped(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.skipped[id]
	return ok
}

func (p *pluginRuntime) unskip(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.skipped, id)
}

const pluginSchemaVersion uint32 = 7

type lifecycleRequest struct {
	ConfigYAML    []byte `json:"config_yaml"`
	SchemaVersion uint32 `json:"schema_version"`
}

// the host injects enabled and priority into every runtime config node
type pluginConfig struct {
	Enabled      *bool  `yaml:"enabled,omitempty"`
	Priority     int    `yaml:"priority"`
	SettingsFile string `yaml:"settings_file"`
}

type envelope struct {
	OK     bool `json:"ok"`
	Result any  `json:"result,omitempty"`
}

type registration struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  capabilities       `json:"capabilities"`
}

type capabilities struct {
	RequestInterceptor     bool `json:"request_interceptor"`
	ResponseInterceptor    bool `json:"response_interceptor"`
	StreamChunkInterceptor bool `json:"response_stream_interceptor"`
	// only the first call of a request reads its body, the others would copy megabytes for nothing
	OmitBodyAfter          bool `json:"request_interceptor_omit_body_after"`
	OmitStreamBody         bool `json:"response_stream_interceptor_omit_request_body"`
	RequestLifecyclePlugin bool `json:"request_lifecycle_plugin"`
	UsagePlugin            bool `json:"usage_plugin"`
}

func pluginRegistration() registration {
	return registration{SchemaVersion: pluginSchemaVersion, Metadata: pluginapi.Metadata{Name: "archive", Version: "0.1.0", Author: "tanguc", GitHubRepository: "https://github.com/tanguc/ay-logbook", ConfigFields: []pluginapi.ConfigField{{Name: "settings_file", Type: pluginapi.ConfigFieldTypeString, Description: "Absolute path to archive settings YAML."}}}, Capabilities: capabilities{RequestInterceptor: true, OmitBodyAfter: true, ResponseInterceptor: true, StreamChunkInterceptor: true, OmitStreamBody: true, RequestLifecyclePlugin: true, UsagePlugin: true}}
}

func ok(value any) ([]byte, error) { return json.Marshal(envelope{OK: true, Result: value}) }
func decode(raw []byte, value any) error {
	if len(raw) > maxRPCBytes || json.Unmarshal(raw, value) != nil {
		return errRPC
	}
	return nil
}

func (p *pluginRuntime) configure(raw []byte) ([]byte, error) {
	var req lifecycleRequest
	// the plugin declares schema 7 and newer hosts keep the schema 7 callback
	// contract for it, so any host at or above 7 is fine
	if decode(raw, &req) != nil || req.SchemaVersion < pluginSchemaVersion || len(req.ConfigYAML) > 65536 {
		return nil, errRPC
	}
	var cfg pluginConfig
	d := yaml.NewDecoder(bytes.NewReader(req.ConfigYAML))
	d.KnownFields(true)
	if d.Decode(&cfg) != nil || !filepath.IsAbs(cfg.SettingsFile) || filepath.Clean(cfg.SettingsFile) != cfg.SettingsFile || cfg.Enabled != nil && !*cfg.Enabled {
		return nil, errRPC
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return nil, errRPC
	}
	settings, err := config.Load(cfg.SettingsFile)
	if err != nil || settings.WriterSocket == "" {
		return nil, errRPC
	}
	if p.client != nil && p.settingsFile == cfg.SettingsFile {
		return ok(pluginRegistration())
	}
	if p.client != nil {
		p.client.Close()
	}
	if settings.Spill != nil {
		p.client = ipc.NewDurableClient(settings.WriterSocket, ipc.MaxFrame, *settings.Spill)
	} else {
		p.client = ipc.NewClient(settings.WriterSocket, ipc.MaxFrame)
	}
	p.settingsFile = cfg.SettingsFile
	return ok(pluginRegistration())
}

func (p *pluginRuntime) shutdown() error {
	p.mu.Lock()
	c := p.client
	p.client = nil
	p.settingsFile = ""
	p.mu.Unlock()
	if c != nil {
		c.Close()
	}
	return nil
}
func (p *pluginRuntime) markPanic() { p.mu.Lock(); p.panicked = true; p.mu.Unlock() }
func (p *pluginRuntime) currentClient() *ipc.Client {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.client
}

// decode only fields needed for the copy, not provider bodies or chunk history
type admitRPC struct {
	RequestID      string
	SourceFormat   string
	Model          string
	RequestedModel string
	Stream         bool
	Headers        http.Header
	Body           []byte
	TraceID        string
	ToFormat       string
	Metadata       map[string]json.RawMessage
}
type outputRPC struct {
	Model, RequestedModel string
	RequestID             string
	Body                  []byte
	StatusCode            int
	ResponseHeaders       http.Header
}
type chunkRPC struct {
	RequestID             string
	Body                  []byte
	ChunkIndex            int
	ResponseHeaders       http.Header
	Model, RequestedModel string
}
type completeRPC struct {
	Model, RequestedModel  string
	RequestID              string
	Outcome                string
	StatusCode             int
	TraceID                string
	StartedAt, CompletedAt time.Time
}

// the archive never refuses inference: when capture is blocked or full the request
// goes through uncaptured and counts as dropped

func (p *pluginRuntime) handle(method string, raw []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.configure(raw)
	case pluginabi.MethodPluginShutdown:
		_ = p.shutdown()
		return ok(struct{}{})
	case pluginabi.MethodPluginQuiesce:
		return ok(struct{}{})
	case pluginabi.MethodRequestInterceptBefore:
		var req admitRPC
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if c := p.currentClient(); c != nil && req.RequestID != "" {
			if c.Blocked() {
				c.MarkDropped()
				p.skip(req.RequestID)
				return ok(pluginapi.RequestInterceptResponse{})
			}
			model := req.RequestedModel
			if model == "" {
				model = req.Model
			}
			if !c.Submit(ipc.Message{Kind: "request", ID: req.RequestID, Protocol: req.SourceFormat, Model: model, Stream: req.Stream, Headers: req.Headers, Body: req.Body, TraceID: req.TraceID, Info: requestInfo(req)}) {
				p.skip(req.RequestID)
			}
		}
		return ok(pluginapi.RequestInterceptResponse{})
	case pluginabi.MethodRequestInterceptAfter:
		var req struct {
			RequestID, TraceID, Model, ToFormat string
			Metadata                            map[string]json.RawMessage
		}
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if c := p.currentClient(); c != nil && c.Durable() && req.RequestID != "" && !p.isSkipped(req.RequestID) {
			c.Submit(ipc.Message{Kind: "selection", ID: req.RequestID, TraceID: req.TraceID, Info: requestInfo(admitRPC{Model: req.Model, ToFormat: req.ToFormat, Metadata: req.Metadata})})
		}
		return ok(pluginapi.RequestInterceptResponse{})
	case pluginabi.MethodResponseInterceptAfter:
		var req outputRPC
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if c := p.currentClient(); c != nil && (req.Model != "" || req.RequestedModel != "") && !p.isSkipped(req.RequestID) {
			if c.Durable() {
				c.Submit(ipc.Message{Kind: "response_headers", ID: req.RequestID, Headers: req.ResponseHeaders, Status: req.StatusCode})
			}
			c.Submit(ipc.Message{Kind: "output", ID: req.RequestID, Body: req.Body, Status: req.StatusCode})
		}
		return ok(pluginapi.ResponseInterceptResponse{})
	case pluginabi.MethodResponseInterceptStreamChunk:
		var req chunkRPC
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if c := p.currentClient(); c != nil && !p.isSkipped(req.RequestID) {
			if req.ChunkIndex == -1 && c.Durable() && (req.Model != "" || req.RequestedModel != "") {
				c.Submit(ipc.Message{Kind: "response_headers", ID: req.RequestID, Headers: req.ResponseHeaders, Stream: true})
			} else if req.ChunkIndex >= 0 {
				c.Submit(ipc.Message{Kind: "output", ID: req.RequestID, Body: req.Body, Stream: true, ChunkIndex: req.ChunkIndex})
			}
		}
		return ok(pluginapi.StreamChunkInterceptResponse{})
	case pluginabi.MethodRequestComplete:
		var req completeRPC
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if p.isSkipped(req.RequestID) {
			p.unskip(req.RequestID)
		} else if c := p.currentClient(); c != nil && (req.Model != "" || req.RequestedModel != "") {
			c.Submit(ipc.Message{Kind: "completion", ID: req.RequestID, Outcome: req.Outcome, Status: req.StatusCode, TraceID: req.TraceID, Info: completionInfo(req)})
		}
		return ok(struct{}{})
	case pluginabi.MethodUsageHandle:
		var req usageRPC
		if decode(raw, &req) != nil {
			return nil, errRPC
		}
		if c := p.currentClient(); c != nil && c.Durable() && req.RequestID != "" && !p.isSkipped(req.RequestID) {
			c.Submit(ipc.Message{Kind: "usage", ID: req.RequestID, TraceID: req.TraceID, Model: req.Model, Info: usageInfo(req), Status: req.Failure.StatusCode})
		}
		return ok(struct{}{})
	default:
		return nil, errRPC
	}
}
