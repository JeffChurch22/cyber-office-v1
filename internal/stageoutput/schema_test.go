package stageoutput

import (
	"encoding/json"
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
