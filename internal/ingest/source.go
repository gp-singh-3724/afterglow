package ingest

import (
	"context"
	"time"
)

// EventKind discriminates the Event union.
type EventKind int

const (
	EventMessage EventKind = iota + 1
	EventSessionStart
	EventSessionEnd
)

// SessionMarker is a source's hint about a session boundary. Sources never
// invent session ids; the store owns session identity and decides whether a
// marker starts a new session or continues an existing one.
type SessionMarker struct {
	// SourceSessionID is the platform's own stream identifier when it has one
	// (a Twitch stream id), empty otherwise. When empty the store falls back to
	// gap-based stitching.
	SourceSessionID string
	At              time.Time
	// Reason records why the boundary was emitted, e.g. "helix_offline",
	// "run_end_record", "file_eof", "vod_aged_out".
	Reason string
}

// Event is one thing a ChatSource observed.
type Event struct {
	Kind    EventKind
	Message Message       // valid when Kind == EventMessage
	Marker  SessionMarker // valid when Kind == EventSessionStart or EventSessionEnd
}

// Handler receives events from a ChatSource. Returning an error aborts the run.
type Handler func(context.Context, Event) error

// ChatSource reads chat for one channel.
//
// The interface is read-only by construction: it has no method that can send
// anything to a platform, and no implementation may add one. That is the
// interface-level expression of "never write to a stream's chat".
//
// Run delivers events to h until ctx is cancelled or the source is exhausted,
// then returns. An error from h aborts the run and is returned unwrapped. Run
// never swallows an error.
//
// This is a callback rather than a channel deliberately. Twitch will still run a
// socket-reader goroutine internally, but a callback keeps goroutine-lifecycle
// ceremony out of every test, gives the same back-pressure, and propagates
// errors synchronously.
type ChatSource interface {
	Platform() Platform
	Run(ctx context.Context, h Handler) error
}

// ContinuesSession reports whether an observation at observedAt belongs to the
// session whose last event was at lastEventAt.
//
// Pure so that session stitching is testable without a database. The store
// applies it under an advisory lock; the decision itself lives here.
func ContinuesSession(lastEventAt, observedAt time.Time, gap time.Duration) bool {
	if lastEventAt.IsZero() {
		return false
	}
	delta := observedAt.Sub(lastEventAt)
	if delta < 0 {
		// A dump that reaches further back than the session's last known event
		// still belongs to it; only a forward gap opens a new session.
		return -delta <= gap
	}
	return delta <= gap
}
