package recap

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestSchemaHasNoFreeTextField is the load-bearing test of this package.
//
// It WALKS the schema document rather than checking the fields it knows about,
// because a test that only checks known fields cannot catch the field somebody
// adds next year. Every string-typed node must be closed — a non-empty enum, or
// the candidate id pattern — and every object must be closed too. A future
// field that could carry prose fails here, at build time, instead of appearing
// as an invented compliment on somebody's page.
func TestSchemaHasNoFreeTextField(t *testing.T) {
	for name, schema := range map[string]map[string]any{
		SubmitRecapToolName:       SubmitRecapSchema(),
		SubmitHostileReadToolName: SubmitHostileReadSchema(),
	} {
		stringNodes := 0
		walkSchema(t, name, schema, func(path string, node map[string]any) {
			if isObjectNode(node) {
				extra, ok := node["additionalProperties"]
				if !ok {
					t.Errorf("%s: object at %s does not set additionalProperties", name, path)
				} else if allowed, _ := extra.(bool); allowed {
					t.Errorf("%s: object at %s allows additional properties, which is a free-text field with extra steps", name, path)
				}
			}
			if !isStringNode(node) {
				return
			}
			stringNodes++
			enum, _ := node["enum"].([]string)
			pattern, _ := node["pattern"].(string)
			switch {
			case len(enum) > 0:
			case pattern == candidateIDPattern:
			default:
				t.Errorf("%s: string at %s has neither a non-empty enum nor the candidate id pattern — "+
					"it is a place the model could write a sentence", name, path)
			}
		})
		if stringNodes == 0 {
			t.Errorf("%s: walked no string nodes at all; the walker is broken, not the schema", name)
		}
	}
}

// TestSchemaWalkerCatchesAFreeTextField proves the walker would actually fail.
//
// Without this, TestSchemaHasNoFreeTextField could be passing because it walks
// nothing. The guarantee is only worth what its detector is worth.
func TestSchemaWalkerCatchesAFreeTextField(t *testing.T) {
	poisoned := SubmitRecapSchema()
	props := poisoned["properties"].(map[string]any)
	props["closing_line"] = map[string]any{"type": "string", "description": "a warm sign-off"}

	var offenders []string
	walkSchema(t, "poisoned", poisoned, func(path string, node map[string]any) {
		if !isStringNode(node) {
			return
		}
		enum, _ := node["enum"].([]string)
		if pattern, _ := node["pattern"].(string); len(enum) == 0 && pattern != candidateIDPattern {
			offenders = append(offenders, path)
		}
	})
	if len(offenders) != 1 || !strings.HasSuffix(offenders[0], "closing_line") {
		t.Fatalf("walker found %v, want exactly the injected closing_line", offenders)
	}
}

// walkSchema visits every schema node, following properties, items and anyOf.
//
// It knows nothing about this schema's shape on purpose: it recurses through
// the three keys JSON Schema uses to nest, so a node added anywhere is visited
// without the walker being taught about it.
func walkSchema(t *testing.T, path string, node any, visit func(string, map[string]any)) {
	t.Helper()

	switch n := node.(type) {
	case map[string]any:
		visit(path, n)
		if props, ok := n["properties"].(map[string]any); ok {
			for _, key := range sortedKeys(props) {
				walkSchema(t, path+"."+key, props[key], visit)
			}
		}
		if items, ok := n["items"]; ok {
			walkSchema(t, path+"[]", items, visit)
		}
		if branches, ok := n["anyOf"].([]any); ok {
			for i, b := range branches {
				walkSchema(t, fmt.Sprintf("%s|%d", path, i), b, visit)
			}
		}
	case []any:
		for i, item := range n {
			walkSchema(t, fmt.Sprintf("%s[%d]", path, i), item, visit)
		}
	}
}

func isObjectNode(node map[string]any) bool {
	return typeOf(node) == "object"
}

func isStringNode(node map[string]any) bool {
	return typeOf(node) == "string"
}

func typeOf(node map[string]any) string {
	s, _ := node["type"].(string)
	return s
}

// TestSchemaIsValidJSON pins that the document survives a marshal round trip.
// It is sent as JSON; a schema that cannot be marshalled is a schema that
// cannot be sent.
func TestSchemaIsValidJSON(t *testing.T) {
	for name, schema := range map[string]map[string]any{
		SubmitRecapToolName:       SubmitRecapSchema(),
		SubmitHostileReadToolName: SubmitHostileReadSchema(),
	} {
		raw, err := json.Marshal(schema)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var back map[string]any
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// TestDecodeSelectionRejectsWhatTheSchemaForbids covers the second line of
// defence: a strict tool is validated server-side, and we validate it again
// because "the server promised" is not something we can inspect.
func TestDecodeSelectionRejectsWhatTheSchemaForbids(t *testing.T) {
	valid := goodSelectionJSON()

	cases := []struct {
		name string
		edit func(map[string]any)
	}{
		{"an id that is not an id", func(m map[string]any) {
			m["message_of_the_night"].(map[string]any)["id"] = "you're doing great!"
		}},
		{"an id outside the pattern", func(m map[string]any) {
			m["message_of_the_night"].(map[string]any)["id"] = "c12345"
		}},
		{"a reason that is not in the enum", func(m map[string]any) {
			m["message_of_the_night"].(map[string]any)["reason"] = "she deserved it"
		}},
		{"a wall below the floor", func(m map[string]any) {
			m["wall"] = m["wall"].([]any)[:2]
		}},
		{"a peak kind that is not in the enum", func(m map[string]any) {
			m["peak"].(map[string]any)["kind"] = "vibes"
		}},
		{"a turn that erupts before it goes quiet", func(m map[string]any) {
			m["turn"] = map[string]any{"quiet_bucket": 9, "erupt_bucket": 2, "anchor_id": "c9"}
		}},
		{"an exclusion reason that is not in the enum", func(m map[string]any) {
			m["excluded"] = []any{map[string]any{"id": "c4", "why": "i just didn't like it"}}
		}},
		{"an unknown field", func(m map[string]any) {
			m["note_to_the_streamer"] = "you were great tonight"
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(valid, &doc); err != nil {
				t.Fatal(err)
			}
			tc.edit(doc)
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeSelection(raw); !errors.Is(err, ErrSchemaViolation) {
				t.Fatalf("decoded %s without complaint (err = %v)", tc.name, err)
			}
		})
	}

	if _, err := DecodeSelection(valid); err != nil {
		t.Fatalf("the unedited selection must decode: %v", err)
	}
}

func goodSelectionJSON() []byte {
	wall := make([]any, 0, WallMin)
	for i := 0; i < WallMin; i++ {
		wall = append(wall, map[string]any{
			"id": fmt.Sprintf("c%d", i+2), "reason": string(ReasonSpecificAndReal),
		})
	}
	raw, err := json.Marshal(map[string]any{
		"message_of_the_night": map[string]any{"id": "c1", "reason": string(ReasonLongTimeRegular)},
		"wall":                 wall,
		"peak":                 map[string]any{"anchor_id": "c8", "kind": string(PeakRateSpike)},
		"turn":                 map[string]any{"quiet_bucket": 2, "erupt_bucket": 5, "anchor_id": "c9"},
		"excluded":             []any{map[string]any{"id": "c10", "why": string(ExcludedBackhanded)}},
	})
	if err != nil {
		panic(err)
	}
	return raw
}
