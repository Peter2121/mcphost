package ui

import (
	"encoding/json"

	"github.com/mark3labs/mcphost/internal/subagentstats"
)

func subagentUsageFromToolMeta(meta map[string]any) *subagentstats.Payload {
	if meta == nil {
		return nil
	}
	raw, ok := meta["subagent_usage"]
	if !ok || raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case *subagentstats.Payload:
		return v
	case subagentstats.Payload:
		p := v
		return &p
	case map[string]any:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var p subagentstats.Payload
		if json.Unmarshal(b, &p) != nil {
			return nil
		}
		return &p
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		var p subagentstats.Payload
		if json.Unmarshal(b, &p) != nil {
			return nil
		}
		return &p
	}
}
