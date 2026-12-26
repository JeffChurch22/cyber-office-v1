package stageoutput

import (
	"encoding/json"
	"sync"
)

var (
	jsonSchemaOnce sync.Once
	jsonSchemaStr  string
)

// JSONSchema returns the compact JSON Schema for a schema_version 1
// stage-output document, suitable for `agy --json-schema`.
func JSONSchema() string {
	jsonSchemaOnce.Do(func() {
		schema := map[string]any{
			"type": "object",
			"required": []string{
				"schema_version",
				"stage",
				"result",
				"source",
				"generated",
			},
			"additionalProperties": false,
			"properties": map[string]any{
				"schema_version": map[string]any{
					"type":        "integer",
					"const":       CurrentSchemaVersion,
					"description": "Stage-output schema version (must be 1).",
				},
				"stage": map[string]any{
					"type": "string",
					"enum": []string{
						string(StagePlanner),
						string(StageArchitect),
						string(StageKrewLead),
						string(StageBuilder),
						string(StageValidator),
						string(StageDocumenter),
					},
					"description": "Pipeline stage that produced this document.",
				},
				"result": map[string]any{
					"type": "string",
					"enum": []string{
						string(ResultCanonical),
						string(ResultPunchOut),
					},
					"description": "Outcome variant: canonical (with body) or punch_out (with unresolved).",
				},
				"source": map[string]any{
					"type":                 "object",
					"required":             []string{"kind", "ref"},
					"additionalProperties": false,
					"properties": map[string]any{
						"kind": map[string]any{
							"type": "string",
							"enum": []string{
								string(SourceGitHubIssue),
								string(SourceDocument),
							},
						},
						"ref": map[string]any{
							"type":      "string",
							"minLength": 1,
						},
					},
				},
				"generated": map[string]any{
					"type":        "string",
					"format":      "date-time",
					"description": "RFC 3339 timestamp in UTC.",
				},
				"body": map[string]any{
					"type":        "string",
					"description": "Canonical markdown body (required when result is canonical; omit when result is punch_out).",
				},
				"unresolved": map[string]any{
					"type":        "array",
					"description": "Unresolved required slots (required when result is punch_out; omit when result is canonical).",
					"items": map[string]any{
						"type":                 "object",
						"required":             []string{"slot", "reason"},
						"additionalProperties": false,
						"properties": map[string]any{
							"slot":   map[string]any{"type": "string", "minLength": 1},
							"reason": map[string]any{"type": "string", "minLength": 1},
						},
					},
				},
				"inferences": map[string]any{
					"type":        "array",
					"description": "Optional audit list of inferred slots with repository evidence.",
					"items": map[string]any{
						"type":                 "object",
						"required":             []string{"slot", "inferred", "evidence"},
						"additionalProperties": false,
						"properties": map[string]any{
							"slot":     map[string]any{"type": "string", "minLength": 1},
							"inferred": map[string]any{"type": "string", "minLength": 1},
							"evidence": map[string]any{"type": "string", "minLength": 1},
						},
					},
				},
			},
			"allOf": []any{
				map[string]any{
					"if": map[string]any{
						"properties": map[string]any{
							"result": map[string]any{"const": string(ResultCanonical)},
						},
						"required": []string{"result"},
					},
					"then": map[string]any{
						"required": []string{"body"},
						"properties": map[string]any{
							"body": map[string]any{
								"type":      "string",
								"minLength": 1,
								"pattern":   `\S`,
							},
						},
						"not": map[string]any{"required": []string{"unresolved"}},
					},
				},
				map[string]any{
					"if": map[string]any{
						"properties": map[string]any{
							"result": map[string]any{"const": string(ResultPunchOut)},
						},
						"required": []string{"result"},
					},
					"then": map[string]any{
						"required": []string{"unresolved"},
						"properties": map[string]any{
							"unresolved": map[string]any{
								"type":     "array",
								"minItems": 1,
							},
						},
						"not": map[string]any{"required": []string{"body"}},
					},
				},
			},
		}
		raw, err := json.Marshal(schema)
		if err != nil {
			panic("stageoutput: marshal JSON schema: " + err.Error())
		}
		jsonSchemaStr = string(raw)
	})
	return jsonSchemaStr
}
