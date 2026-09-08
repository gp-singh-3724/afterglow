// Package bmiss reads the capture side's JSONL and normalises it into
// ingest.Message values.
//
// The wire format is specified in capture/host/CONTRACT.md. This file is that
// document's Go transcription; the two must not drift, and a change to one is a
// change to the other in the same commit.
package bmiss

import (
	"encoding/json"
	"time"
)

// SchemaVersion is the wire schema major this build understands. A record
// carrying a different major is rejected rather than interpreted: a field whose
// meaning changed silently is worse than a file that fails loudly.
const SchemaVersion = 1

// KeyVersion is the msg_key derivation this build implements.
const KeyVersion = 1

// MaxLineBytes caps a single JSONL line. A longer line is a reject, never a
// truncation — quoting a fragment of someone's message is a provenance failure,
// not a formatting one.
const MaxLineBytes = 64 * 1024

// RecordType discriminates the wire records.
type RecordType string

const (
	TypeRunStart  RecordType = "run_start"
	TypePassStart RecordType = "pass_start"
	TypeRow       RecordType = "row"
	TypePassEnd   RecordType = "pass_end"
	TypeRunEnd    RecordType = "run_end"
	TypeNote      RecordType = "note"
)

// Envelope is the part of every record that must parse before we can decide
// what the record is. Decoding happens in two steps so that an unknown type can
// be rejected by name rather than by a confusing field error.
type Envelope struct {
	V    int        `json:"v"`
	Type RecordType `json:"type"`
}

// Device describes the emulator a run was captured on. Purely diagnostic: when
// extraction breaks after an app update, this is how you tell which runs came
// from which environment.
type Device struct {
	AVD        string `json:"avd"`
	AndroidAPI int    `json:"android_api"`
	Model      string `json:"model"`
	ScreenW    int    `json:"screen_w"`
	ScreenH    int    `json:"screen_h"`
	Density    int    `json:"density"`
}

// App identifies the Bmiss build that was captured. A version change is the
// leading indicator that the node tree is about to stop matching the profile.
type App struct {
	Package     string `json:"package"`
	VersionName string `json:"version_name"`
	VersionCode int    `json:"version_code"`
}

// RunStart is the first line of every file.
type RunStart struct {
	V            int        `json:"v"`
	Type         RecordType `json:"type"`
	RunID        string     `json:"run_id"`
	At           time.Time  `json:"at"`
	SessionID    string     `json:"session_id"`
	TargetHandle string     `json:"target_handle"`
	CaptureTool  string     `json:"capture_tool"`
	ToolVersion  string     `json:"tool_version"`
	ProfileID    string     `json:"profile_id"`
	KeyVersion   int        `json:"key_version"`
	Device       Device     `json:"device"`
	DeviceTZ     string     `json:"device_tz"`
	App          App        `json:"app"`
	Notes        []string   `json:"notes"`
}

// PassStart opens one scroll pass.
type PassStart struct {
	V        int        `json:"v"`
	Type     RecordType `json:"type"`
	RunID    string     `json:"run_id"`
	At       time.Time  `json:"at"`
	PassSeq  int        `json:"pass_seq"`
	Trigger  string     `json:"trigger"`
	AnchorOK bool       `json:"anchor_ok"`
}

// Inline is a non-text element inside a message: an emote, a sticker, an image.
// It is carried beside the text rather than substituted into it, so that Text
// stays exactly what the viewer typed.
type Inline struct {
	Kind string `json:"kind"`
	Desc string `json:"desc"`
	At   int    `json:"at"`
}

// Row is one captured chat line.
type Row struct {
	V                int        `json:"v"`
	Type             RecordType `json:"type"`
	RunID            string     `json:"run_id"`
	SessionID        string     `json:"session_id"`
	PassSeq          int        `json:"pass_seq"`
	DumpSeq          int        `json:"dump_seq"`
	RowIndex         int        `json:"row_index"`
	MsgKey           string     `json:"msg_key"`
	KeyVersion       int        `json:"key_version"`
	Handle           string     `json:"handle"`
	HandleConfidence string     `json:"handle_confidence"`
	Text             string     `json:"text"`
	TextSource       string     `json:"text_source"`
	Inline           []Inline   `json:"inline"`
	Badges           []string   `json:"badges"`
	RowKind          string     `json:"row_kind"`

	// AppTS is the timestamp string the app displayed, verbatim and unparsed —
	// "19:34", "2分钟前", or absent. Capture never normalises it, because
	// guessing at a displayed time is authoring. Nil means the app showed none,
	// in which case CapturedAt is a capture time and not a send time.
	AppTS *string `json:"app_ts"`

	CapturedAt   time.Time `json:"captured_at"`
	Truncated    bool      `json:"truncated"`
	NodePath     string    `json:"node_path"`
	ProfileID    string    `json:"profile_id"`
	LocatorLevel int       `json:"locator_level"`
}

// Gap marks a place where a pass could not prove continuity between two dumps.
// Ordering across a gap is unverified and must be treated as such.
type Gap struct {
	AfterKey  string `json:"after_key"`
	BeforeKey string `json:"before_key"`
}

// Quality is the capture side's own report on a pass. It is the tripwire for a
// silent extraction break: an app update that changes the node tree shows up
// here as handles going empty long before anyone notices a bad recap.
type Quality struct {
	HandleNonemptyPct float64 `json:"handle_nonempty_pct"`
	TextNonemptyPct   float64 `json:"text_nonempty_pct"`
	MedianTextLen     int     `json:"median_text_len"`
}

// PassEnd closes a scroll pass.
//
// Order is the load-bearing field: the fully stitched oldest-to-newest list of
// keys for this pass, computed capture-side. Dumps within a pass run backwards
// in time, and only the capture side holds every dump and knows where they
// overlap. The reader takes ordering from here and never reasons about scroll
// direction itself.
type PassEnd struct {
	V                int        `json:"v"`
	Type             RecordType `json:"type"`
	RunID            string     `json:"run_id"`
	At               time.Time  `json:"at"`
	PassSeq          int        `json:"pass_seq"`
	StopReason       string     `json:"stop_reason"`
	Steps            int        `json:"steps"`
	Dumps            int        `json:"dumps"`
	Rows             int        `json:"rows"`
	UniqueKeys       int        `json:"unique_keys"`
	DistinctHandles  int        `json:"distinct_handles"`
	ReachedRoomStart bool       `json:"reached_room_start"`
	Gaps             []Gap      `json:"gaps"`
	Order            []string   `json:"order"`
	Quality          Quality    `json:"quality"`
}

// Counts summarises a whole run.
type Counts struct {
	Passes          int `json:"passes"`
	Dumps           int `json:"dumps"`
	Rows            int `json:"rows"`
	UniqueKeys      int `json:"unique_keys"`
	DistinctHandles int `json:"distinct_handles"`
}

// RunEnd is the last line of a clean run. Its absence means the capture crashed,
// which is valid and must be accepted — crashed runs are exactly the data we
// most need.
type RunEnd struct {
	V      int        `json:"v"`
	Type   RecordType `json:"type"`
	RunID  string     `json:"run_id"`
	At     time.Time  `json:"at"`
	Reason string     `json:"reason"`
	Counts Counts     `json:"counts"`
}

// Note is a capture-side diagnostic. Notes land in ingest_runs.notes and never
// become messages.
type Note struct {
	V       int             `json:"v"`
	Type    RecordType      `json:"type"`
	RunID   string          `json:"run_id"`
	At      time.Time       `json:"at"`
	Level   string          `json:"level"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}
