package stageoutput

import (
	"encoding/json"
	"regexp"
	"testing"
)

func TestJSONSchemaIsValidAndCoversV1Keys(t *testing.T) {
	t.Parallel()

	raw := JSONSchema()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("JSONSchema is not valid JSON: %v", err)
	}
	if parsed["type"] != "object" {
		t.Errorf("schema type = %v, want object", parsed["type"])
	}
	if parsed["additionalProperties"] != false {
		t.Errorf("additionalProperties = %v, want false", parsed["additionalProperties"])
	}
	props, ok := parsed["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties is not an object: %T", parsed["properties"])
	}
	for _, key := range []string{"schema_version", "stage", "result", "source", "generated", "body", "unresolved", "inferences"} {
		if _, exists := props[key]; !exists {
			t.Errorf("schema properties missing %q", key)
		}
	}
}

func TestJSONSchemaEnforcesVariantConstraints(t *testing.T) {
	t.Parallel()

	var schema map[string]any
	if err := json.Unmarshal([]byte(JSONSchema()), &schema); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}

	base := func(result string) map[string]any {
		return map[string]any{
			"schema_version": float64(1),
			"stage":          "planner",
			"result":         result,
			"source": map[string]any{
				"kind": "github_issue",
				"ref":  "owner/repo#42",
			},
			"generated": "2026-10-21T12:00:00Z",
		}
	}

	cases := []struct {
		name      string
		build     func() map[string]any
		wantValid bool
	}{
		{
			name: "valid canonical",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = "# Title\n\nBody."
				return d
			},
			wantValid: true,
		},
		{
			name: "valid punch_out",
			build: func() map[string]any {
				d := base("punch_out")
				d["unresolved"] = []any{map[string]any{"slot": "goal", "reason": "missing"}}
				return d
			},
			wantValid: true,
		},
		{
			name:      "canonical missing body",
			build:     func() map[string]any { return base("canonical") },
			wantValid: false,
		},
		{
			name: "canonical empty body",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = ""
				return d
			},
			wantValid: false,
		},
		{
			name: "canonical whitespace-only body",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = "   \n\t  "
				return d
			},
			wantValid: false,
		},
		{
			name: "canonical with empty unresolved",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = "# Title"
				d["unresolved"] = []any{}
				return d
			},
			wantValid: false,
		},
		{
			name: "canonical with null unresolved",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = "# Title"
				d["unresolved"] = nil
				return d
			},
			wantValid: false,
		},
		{
			name: "canonical with nonempty unresolved",
			build: func() map[string]any {
				d := base("canonical")
				d["body"] = "# Title"
				d["unresolved"] = []any{map[string]any{"slot": "goal", "reason": "missing"}}
				return d
			},
			wantValid: false,
		},
		{
			name:      "punch_out missing unresolved",
			build:     func() map[string]any { return base("punch_out") },
			wantValid: false,
		},
		{
			name: "punch_out empty unresolved",
			build: func() map[string]any {
				d := base("punch_out")
				d["unresolved"] = []any{}
				return d
			},
			wantValid: false,
		},
		{
			name: "punch_out with empty body",
			build: func() map[string]any {
				d := base("punch_out")
				d["unresolved"] = []any{map[string]any{"slot": "goal", "reason": "missing"}}
				d["body"] = ""
				return d
			},
			wantValid: false,
		},
		{
			name: "punch_out with null body",
			build: func() map[string]any {
				d := base("punch_out")
				d["unresolved"] = []any{map[string]any{"slot": "goal", "reason": "missing"}}
				d["body"] = nil
				return d
			},
			wantValid: false,
		},
		{
			name: "punch_out with nonempty body",
			build: func() map[string]any {
				d := base("punch_out")
				d["unresolved"] = []any{map[string]any{"slot": "goal", "reason": "missing"}}
				d["body"] = "# Title"
				return d
			},
			wantValid: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.build()
			got := matchesJSONSchema(schema, doc)
			if got != tc.wantValid {
				t.Errorf("schema match = %v, want %v (doc: %#v)", got, tc.wantValid, doc)
			}
		})
	}
}

func matchesJSONSchema(schema map[string]any, val any) bool {
	if typ, ok := schema["type"].(string); ok {
		switch typ {
		case "object":
			if _, ok := val.(map[string]any); !ok {
				return false
			}
		case "array":
			if _, ok := val.([]any); !ok {
				return false
			}
		case "string":
			if _, ok := val.(string); !ok {
				return false
			}
		case "integer":
			f, ok := val.(float64)
			if !ok || f != float64(int(f)) {
				return false
			}
		}
	}
	if c, ok := schema["const"]; ok && val != c {
		return false
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			if val == e {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if s, ok := val.(string); ok {
		if minLen, ok := schema["minLength"].(float64); ok && len([]rune(s)) < int(minLen) {
			return false
		}
		if pat, ok := schema["pattern"].(string); ok {
			if !regexp.MustCompile(pat).MatchString(s) {
				return false
			}
		}
	}
	if arr, ok := val.([]any); ok {
		if minItems, ok := schema["minItems"].(float64); ok && len(arr) < int(minItems) {
			return false
		}
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for _, item := range arr {
				if !matchesJSONSchema(itemSchema, item) {
					return false
				}
			}
		}
	}
	if obj, ok := val.(map[string]any); ok {
		if req, ok := schema["required"].([]any); ok {
			for _, k := range req {
				if _, exists := obj[k.(string)]; !exists {
					return false
				}
			}
		}
		if props, ok := schema["properties"].(map[string]any); ok {
			for k, propSchema := range props {
				if v, exists := obj[k]; exists {
					if ps, ok := propSchema.(map[string]any); ok {
						if !matchesJSONSchema(ps, v) {
							return false
						}
					} else if b, ok := propSchema.(bool); ok && !b {
						return false
					}
				}
			}
			if addl, ok := schema["additionalProperties"].(bool); ok && !addl {
				for k := range obj {
					if _, defined := props[k]; !defined {
						return false
					}
				}
			}
		}
	}
	if notSchema, ok := schema["not"].(map[string]any); ok {
		if matchesJSONSchema(notSchema, val) {
			return false
		}
	}
	if cond, ok := schema["if"].(map[string]any); ok {
		if matchesJSONSchema(cond, val) {
			if thenSchema, ok := schema["then"].(map[string]any); ok && !matchesJSONSchema(thenSchema, val) {
				return false
			}
		}
	}
	if allOf, ok := schema["allOf"].([]any); ok {
		for _, sub := range allOf {
			if !matchesJSONSchema(sub.(map[string]any), val) {
				return false
			}
		}
	}
	return true
}
