// Package subagentstats handles stderr usage lines for nested mcphost subprocesses.
package subagentstats

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/fantasy"
)

// EmitEnv is set by the parent process when spawning a nested mcphost so the
// child emits one stats line on stderr after a successful --quiet --prompt run.
const EmitEnv = "MCPHOST_EMIT_SUBAGENT_STATS"

// LinePrefix is written before the JSON payload on stderr.
const LinePrefix = "MCPHOST_SUBAGENT_STATS:"

// Payload is the JSON object after LinePrefix.
type Payload struct {
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CacheReadTokens  int    `json:"cache_read_tokens"`
	CacheWriteTokens int    `json:"cache_write_tokens"`
	FinishReason     string `json:"finish_reason"`
	LLMRounds        int    `json:"llm_rounds"`
	DurationMs       int64  `json:"duration_ms"`
}

// WriteLine writes one MCPHOST_SUBAGENT_STATS line for a completed child run.
func WriteLine(w io.Writer, totalUsage fantasy.Usage, stepCount int, finishReason string, elapsed time.Duration) {
	if w == nil {
		return
	}
	st := Payload{
		InputTokens:      int(totalUsage.InputTokens),
		OutputTokens:     int(totalUsage.OutputTokens),
		CacheReadTokens:  int(totalUsage.CacheReadTokens),
		CacheWriteTokens: int(totalUsage.CacheCreationTokens),
		FinishReason:     finishReason,
		LLMRounds:        stepCount,
		DurationMs:       elapsed.Milliseconds(),
	}
	b, err := json.Marshal(st)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "%s%s\n", LinePrefix, b)
}

// ParseFromStderr extracts stats from nested mcphost stderr output.
func ParseFromStderr(stderr string) *Payload {
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, LinePrefix) {
			continue
		}
		jsonPart := strings.TrimPrefix(line, LinePrefix)
		var st Payload
		if err := json.Unmarshal([]byte(jsonPart), &st); err != nil {
			continue
		}
		return &st
	}
	return nil
}
