// Package trajectory implements the structured event stream that acts as the
// agent's sensor system: it supports replay, audit, debugging and attribution.
// Every meaningful action in the runtime emits a TraceEvent.
package trajectory

import (
	"encoding/json"
	"time"
)

// EventType enumerates the structured event kinds from the design doc's
// Session/Turn/Step/ModelCall/ToolCall/... hierarchy.
type EventType string

const (
	EventSession       EventType = "Session"
	EventTurn          EventType = "Turn"
	EventStep          EventType = "Step"
	EventModelCall     EventType = "ModelCall"
	EventContextBuilt  EventType = "ContextBuilt"
	EventToolCall      EventType = "ToolCall"
	EventPermission    EventType = "PermissionChecked"
	EventObservation   EventType = "Observation"
	EventVerification  EventType = "Verification"
	EventStateChange   EventType = "StateTransition"
	EventPlan          EventType = "Plan"
	EventPlanReview    EventType = "PlanReview"
	EventRoute         EventType = "Route"
	EventArtifact      EventType = "Artifact"
	EventError         EventType = "Error"
	EventMemoryRecall      EventType = "MemoryRecall"
	EventMemoryConsolidate EventType = "MemoryConsolidate"
	EventMemoryMaintain    EventType = "MemoryMaintain"
)

// TraceEvent is a single structured record in the trajectory. Fields mirror the
// design document's TraceEvent so the whole execution chain is replayable.
type TraceEvent struct {
	EventID   string          `json:"event_id"`
	SessionID string          `json:"session_id"`
	TurnID    string          `json:"turn_id,omitempty"`
	StepID    string          `json:"step_id,omitempty"`
	Type      EventType       `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	// DurationMS is how long the operation this event represents took, in
	// milliseconds (sub-ms precision). Zero/omitted for point-in-time events
	// (Session open, Turn start) that measure no elapsed work.
	DurationMS float64 `json:"duration_ms,omitempty"`
	Actor      string          `json:"actor"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	ParentID  string          `json:"parent_id,omitempty"`
	TraceID   string          `json:"trace_id"`
	SpanID    string          `json:"span_id"`
}
