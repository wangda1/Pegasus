package trajectory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	plog "pegasus/internal/log"
)

// Clock lets tests inject deterministic timestamps.
type Clock func() time.Time

// Recorder is the extension point for trajectory sinks. Implementations must be
// safe for concurrent use because parallel tasks emit events.
type Recorder interface {
	// Record persists an event, filling in identifiers as needed.
	Record(ev *TraceEvent)
	// Emit is a convenience helper that builds and records a point-in-time
	// event (no duration) with a JSON-marshalable payload.
	Emit(typ EventType, actor string, span Span, payload any)
	// EmitDur is like Emit but also records how long the operation took, so the
	// trajectory can be analyzed for latency/cost.
	EmitDur(typ EventType, actor string, span Span, dur time.Duration, payload any)
	// SessionID returns the id for the current session.
	SessionID() string
	// Close flushes and releases resources.
	Close() error
}

// Span carries the correlation identifiers threaded through an execution chain.
type Span struct {
	TurnID   string
	StepID   string
	ParentID string
	SpanID   string
	TraceID  string
}

// fileRecorder writes JSONL to disk and mirrors a human-readable line to slog.
type fileRecorder struct {
	mu        sync.Mutex
	sessionID string
	traceID   string
	f         *os.File
	enc       *json.Encoder
	log       *plog.Logger
	clock     Clock
}

// NewFileRecorder opens (creating dirs as needed) a JSONL file named after the
// session id under dir, and emits an opening Session event.
func NewFileRecorder(dir string, logger *plog.Logger) (Recorder, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create trace dir: %w", err)
	}
	sid := NewID()
	path := filepath.Join(dir, sid+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("create trace file: %w", err)
	}
	r := &fileRecorder{
		sessionID: sid,
		traceID:   sid,
		f:         f,
		enc:       json.NewEncoder(f),
		log:       logger.Component("trajectory"),
		clock:     time.Now,
	}
	r.log.Info("trajectory opened", "session", sid, "file", path)
	r.Emit(EventSession, "runtime", Span{}, map[string]any{"path": path})
	return r, nil
}

func (r *fileRecorder) SessionID() string { return r.sessionID }

func (r *fileRecorder) Record(ev *TraceEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if ev.EventID == "" {
		ev.EventID = NewID()
	}
	if ev.SessionID == "" {
		ev.SessionID = r.sessionID
	}
	if ev.TraceID == "" {
		ev.TraceID = r.traceID
	}
	if ev.SpanID == "" {
		ev.SpanID = NewID()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = r.clock()
	}
	if err := r.enc.Encode(ev); err != nil {
		r.log.Error("write trace event", "err", err)
		return
	}
	r.log.Debug("event", "type", ev.Type, "actor", ev.Actor, "span", ev.SpanID, "parent", ev.ParentID)
}

func (r *fileRecorder) Emit(typ EventType, actor string, span Span, payload any) {
	r.EmitDur(typ, actor, span, 0, payload)
}

func (r *fileRecorder) EmitDur(typ EventType, actor string, span Span, dur time.Duration, payload any) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			b, _ = json.Marshal(map[string]string{"marshal_error": err.Error()})
		}
		raw = b
	}
	r.Record(&TraceEvent{
		Type:       typ,
		Actor:      actor,
		Payload:    raw,
		DurationMS: float64(dur.Microseconds()) / 1000.0,
		TurnID:     span.TurnID,
		StepID:     span.StepID,
		ParentID:   span.ParentID,
		SpanID:     span.SpanID,
		TraceID:    span.TraceID,
	})
}

func (r *fileRecorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Close()
}

// NewID returns a random 16-hex-char identifier.
func NewID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is fatal-ish; fall back to a fixed marker.
		return "0000000000000000"
	}
	return hex.EncodeToString(b[:])
}
