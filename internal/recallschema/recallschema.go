// Package recallschema defines the single canonical recall tool schema used by
// the executable recall tool. Keeping one definition means the schema
// advertised to providers and the executable tool can never drift apart.
package recallschema

import (
	"encoding/json"

	"github.com/featheragent/featheragent/internal/agent"
)

// Spec returns the canonical recall tool specification.
func Spec() agent.ToolSpec {
	return agent.ToolSpec{
		Name:        "recall",
		Description: "Retrieve historical records from the session archive. Supports list, search and get actions with pagination.",
		Parameters:  json.RawMessage(Parameters),
	}
}

// Parameters is the canonical JSON schema for the recall tool.
const Parameters = `{
	"type": "object",
	"properties": {
		"action": {
			"type": "string",
			"enum": ["list", "search", "get"],
			"description": "The action to perform"
		},
		"query": {
			"type": "string",
			"description": "Search query for search action"
		},
		"offset": {
			"type": "integer",
			"description": "Pagination offset for list action"
		},
		"limit": {
			"type": "integer",
			"description": "Maximum records to return (1-1000)"
		},
		"record_id": {
			"type": "string",
			"description": "Specific record ID for get action"
		},
		"content_offset": {
			"type": "integer",
			"description": "Content pagination offset for large content"
		},
		"content_limit": {
			"type": "integer",
			"description": "Content pagination limit for large content"
		}
	},
	"required": ["action"]
}`
