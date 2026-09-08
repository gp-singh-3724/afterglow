package bmiss

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/gurpreetsingh/afterglow/internal/ingest"
)

// RejectReason names why a line was refused. The set is closed: an unclassified
// failure would be a silent one, which the project forbids.
type RejectReason string

const (
	RejectInvalidJSON    RejectReason = "invalid_json"
	RejectUnknownType    RejectReason = "unknown_type"
	RejectUnknownVersion RejectReason = "unknown_version"
	RejectOversizeLine   RejectReason = "oversize_line"
	RejectMissingHandle  RejectReason = "missing_handle"
	RejectBadTimestamp   RejectReason = "bad_timestamp"
	RejectKeyMalformed   RejectReason = "msg_key_malformed"
	RejectKeyMismatch    RejectReason = "msg_key_mismatch"
	RejectUnknownKeyVer  RejectReason = "unknown_key_version"
	RejectMissingSession RejectReason = "missing_session_id"

	// RejectTruncatedTail is the torn last line of a crashed capture. It is
	// recorded but deliberately excluded from the abort ratio: a half-written
	// final line is the *expected* shape of a crash, not evidence that
	// extraction is broken. Everything before it is good data we must keep.
	RejectTruncatedTail RejectReason = "truncated_tail"
)

// Reject is one refused line, kept for the ingest_runs audit trail.
type Reject struct {
	Line   int
	Reason RejectReason
	Prefix string // first 200 bytes, for diagnosis
}

// AbortRatio is the fraction of rejected lines above which the whole file is
// refused. A handful of bad lines is a bad capture moment; a systematic
// regression must not quietly half-fill the database.
const AbortRatio = 0.01

var (
	// ErrMissingHeader means the file did not start with a run_start record, so
	// we do not know which stream or channel it belongs to.
	ErrMissingHeader = errors.New("bmiss: file does not begin with a run_start record")

	// ErrUnsupportedSchema means the producer is writing a schema major this
	// build does not understand.
	ErrUnsupportedSchema = errors.New("bmiss: unsupported schema version")

	// ErrTooManyRejects means the reject rate exceeded AbortRatio. Nothing is
	// inserted when this is returned.
	ErrTooManyRejects = errors.New("bmiss: reject rate above threshold, file refused")
)

// Run is one parsed capture file.
type Run struct {
	Header   RunStart
	Messages []ingest.Message
	Passes   []PassEnd
	Notes    []Note
	End      *RunEnd // nil when the capture crashed without writing one

	Rejects   []Reject
	LinesRead int
}

// Crashed reports whether the capture died without closing the run. A crashed
// run is valid data; the store leaves its session open for the idle sweeper.
func (r Run) Crashed() bool { return r.End == nil }

// Parse reads a capture file and normalises its rows into ingest.Messages.
//
// Nothing is ever guessed, defaulted, or repaired: a line either satisfies the
// contract or it is rejected by name. Parse returns ErrTooManyRejects when the
// reject rate exceeds AbortRatio, and the caller must insert nothing in that
// case — the returned Run is still populated so the failure can be diagnosed.
func Parse(r io.Reader) (Run, error) {
	var out Run

	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), MaxLineBytes+1)

	pending := make([]pendingLine, 0, 1024)
	lineNo := 0
	haveHeader := false

	for sc.Scan() {
		lineNo++
		raw := sc.Bytes()
		if len(strings.TrimSpace(string(raw))) == 0 {
			continue
		}
		if len(raw) > MaxLineBytes {
			out.reject(lineNo, RejectOversizeLine, raw)
			continue
		}
		line := make([]byte, len(raw))
		copy(line, raw)

		var env Envelope
		if err := json.Unmarshal(line, &env); err != nil {
			pending = append(pending, pendingLine{no: lineNo, raw: line, badJSON: true})
			continue
		}
		if env.V != SchemaVersion {
			out.reject(lineNo, RejectUnknownVersion, line)
			continue
		}

		if !haveHeader {
			if env.Type != TypeRunStart {
				return out, fmt.Errorf("%w (line %d is %q)", ErrMissingHeader, lineNo, env.Type)
			}
			if err := json.Unmarshal(line, &out.Header); err != nil {
				return out, fmt.Errorf("bmiss: malformed run_start: %w", err)
			}
			if out.Header.KeyVersion != KeyVersion {
				return out, fmt.Errorf("%w: key_version %d, this build implements %d",
					ErrUnsupportedSchema, out.Header.KeyVersion, KeyVersion)
			}
			if out.Header.SessionID == "" {
				return out, fmt.Errorf("bmiss: run_start has no session_id")
			}
			haveHeader = true
			continue
		}

		pending = append(pending, pendingLine{no: lineNo, raw: line, typ: env.Type})
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			// The scanner cannot tell us which line, only that one was too long.
			out.reject(lineNo+1, RejectOversizeLine, nil)
		} else {
			return out, fmt.Errorf("bmiss: reading capture file: %w", err)
		}
	}
	out.LinesRead = lineNo

	if !haveHeader {
		return out, ErrMissingHeader
	}

	// A torn final line is the signature of a crash, so classify it before the
	// ratio is computed rather than letting it count as corruption.
	lastIdx := len(pending) - 1
	for i, p := range pending {
		if p.badJSON {
			if i == lastIdx {
				out.reject(p.no, RejectTruncatedTail, p.raw)
			} else {
				out.reject(p.no, RejectInvalidJSON, p.raw)
			}
			continue
		}
		out.decode(p)
	}

	if ratio := out.countedRejectRatio(); ratio > AbortRatio {
		return out, fmt.Errorf("%w: %d of %d lines (%.1f%%), reasons: %s",
			ErrTooManyRejects, out.countedRejects(), out.LinesRead, ratio*100,
			strings.Join(out.rejectReasonNames(), ", "))
	}
	return out, nil
}

type pendingLine struct {
	no      int
	raw     []byte
	typ     RecordType
	badJSON bool
}

func (out *Run) decode(p pendingLine) {
	switch p.typ {
	case TypeRow:
		var row Row
		if err := json.Unmarshal(p.raw, &row); err != nil {
			// A row whose timestamp will not parse lands here, because
			// time.Time unmarshalling is what fails.
			out.reject(p.no, RejectBadTimestamp, p.raw)
			return
		}
		if reason, ok := validateRow(row, out.Header.SessionID); !ok {
			out.reject(p.no, reason, p.raw)
			return
		}
		out.Messages = append(out.Messages, toMessage(row, out.Header, len(out.Messages)+1))

	case TypePassEnd:
		var pe PassEnd
		if err := json.Unmarshal(p.raw, &pe); err != nil {
			out.reject(p.no, RejectInvalidJSON, p.raw)
			return
		}
		out.Passes = append(out.Passes, pe)

	case TypeRunEnd:
		var re RunEnd
		if err := json.Unmarshal(p.raw, &re); err != nil {
			out.reject(p.no, RejectInvalidJSON, p.raw)
			return
		}
		out.End = &re

	case TypeNote:
		var n Note
		if err := json.Unmarshal(p.raw, &n); err != nil {
			out.reject(p.no, RejectInvalidJSON, p.raw)
			return
		}
		out.Notes = append(out.Notes, n)

	case TypePassStart, TypeRunStart:
		// Structural markers with nothing the reader needs beyond what
		// pass_end and the header already carry.

	default:
		// Fail loud on a record type this build has never heard of. Ignoring it
		// would mean silently dropping data a newer producer thought mattered.
		out.reject(p.no, RejectUnknownType, p.raw)
	}
}

// validateRow applies the contract's row-level checks. It never repairs.
func validateRow(row Row, sessionID string) (RejectReason, bool) {
	if row.SessionID == "" {
		return RejectMissingSession, false
	}
	if row.KeyVersion != KeyVersion {
		return RejectUnknownKeyVer, false
	}
	if len(row.MsgKey) != 16 {
		return RejectKeyMalformed, false
	}
	if _, err := hex.DecodeString(row.MsgKey); err != nil {
		return RejectKeyMalformed, false
	}
	// A handle is required unless the producer has explicitly told us it could
	// not recover one. An empty handle with a confident claim is a bug.
	if row.Handle == "" && row.HandleConfidence != string(ingest.HandleUnknown) {
		return RejectMissingHandle, false
	}
	if row.CapturedAt.IsZero() {
		return RejectBadTimestamp, false
	}
	// Verify rather than trust: a mismatch means the producer and this reader
	// disagree about the derivation, which would break dedupe silently.
	kind := KindFromRow(row.RowKind)
	if !ingest.VerifyMessageKey(row.MsgKey, row.SessionID, row.Handle, row.Text, kind) {
		return RejectKeyMismatch, false
	}
	return "", true
}

func (out *Run) reject(line int, reason RejectReason, raw []byte) {
	prefix := string(raw)
	if len(prefix) > 200 {
		prefix = prefix[:200]
	}
	out.Rejects = append(out.Rejects, Reject{Line: line, Reason: reason, Prefix: prefix})
}

// countedRejects excludes the torn-tail case, which is expected rather than
// anomalous.
func (out Run) countedRejects() int {
	n := 0
	for _, r := range out.Rejects {
		if r.Reason != RejectTruncatedTail {
			n++
		}
	}
	return n
}

func (out Run) countedRejectRatio() float64 {
	if out.LinesRead == 0 {
		return 0
	}
	return float64(out.countedRejects()) / float64(out.LinesRead)
}

func (out Run) rejectReasonNames() []string {
	seen := map[RejectReason]bool{}
	var names []string
	for _, r := range out.Rejects {
		if !seen[r.Reason] {
			seen[r.Reason] = true
			names = append(names, string(r.Reason))
		}
	}
	return names
}
