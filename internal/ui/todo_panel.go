package ui

import (
	"encoding/json"
	"strings"
)

const todoToolWrite = "todowrite"
const todoToolRead = "todoread"

// todoPanelItem is one row in the sticky todo panel.
type todoPanelItem struct {
	Status  string
	Content string
}

func splitMCPToolName(prefixed string) (serverKey, toolName string, ok bool) {
	i := strings.LastIndex(prefixed, "__")
	if i < 0 || i == len(prefixed)-2 {
		return "", "", false
	}
	return prefixed[:i], prefixed[i+2:], true
}

func isTodoPrefixedTool(prefixedName string) bool {
	_, t, ok := splitMCPToolName(prefixedName)
	if !ok {
		return false
	}
	return t == todoToolWrite || t == todoToolRead
}

func isSubagentRunTool(prefixedName string) bool {
	_, t, ok := splitMCPToolName(prefixedName)
	return ok && t == "run"
}

// parseTodoPanelItems extracts todo rows from a todo tool call or result.
func parseTodoPanelItems(toolName, toolArgs, result string) []todoPanelItem {
	_, base, ok := splitMCPToolName(toolName)
	if !ok {
		return nil
	}
	switch base {
	case todoToolWrite:
		return parseTodosFromWriteArgs(toolArgs)
	case todoToolRead:
		return parseTodosFromReadResult(result)
	default:
		return nil
	}
}

func parseTodosFromWriteArgs(toolArgs string) []todoPanelItem {
	var wrap struct {
		Todos []struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if err := json.Unmarshal([]byte(toolArgs), &wrap); err != nil || len(wrap.Todos) == 0 {
		return nil
	}
	out := make([]todoPanelItem, 0, len(wrap.Todos))
	for _, t := range wrap.Todos {
		out = append(out, todoPanelItem{Status: t.Status, Content: strings.TrimSpace(t.Content)})
	}
	return out
}

func parseTodosFromReadResult(text string) []todoPanelItem {
	lines := strings.Split(text, "\n")
	out := make([]todoPanelItem, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(strings.ToLower(line), "no todos") {
			continue
		}
		st := "pending"
		rest := line
		switch {
		case strings.HasPrefix(line, "[X]"):
			st = "completed"
			rest = strings.TrimSpace(strings.TrimPrefix(line, "[X]"))
		case strings.HasPrefix(line, "[~]"):
			st = "in_progress"
			rest = strings.TrimSpace(strings.TrimPrefix(line, "[~]"))
		case strings.HasPrefix(line, "[ ]"):
			st = "pending"
			rest = strings.TrimSpace(strings.TrimPrefix(line, "[ ]"))
		}
		if rest != "" {
			out = append(out, todoPanelItem{Status: st, Content: rest})
		}
	}
	return out
}
