package subagentstats

import (
	"bytes"
	"testing"
	"time"

	"charm.land/fantasy"
)

func TestParseFromStderr(t *testing.T) {
	stderr := "some noise\n" + LinePrefix + `{"input_tokens":10,"output_tokens":20,"finish_reason":"stop","llm_rounds":3,"duration_ms":99}` + "\n"
	p := ParseFromStderr(stderr)
	if p == nil {
		t.Fatal("expected parsed payload")
	}
	if p.InputTokens != 10 || p.OutputTokens != 20 || p.FinishReason != "stop" || p.LLMRounds != 3 || p.DurationMs != 99 {
		t.Fatalf("unexpected payload: %+v", p)
	}
}

func TestWriteLineRoundTrip(t *testing.T) {
	var b fantasy.Usage
	b.InputTokens = 100
	b.OutputTokens = 50
	var buf bytes.Buffer
	WriteLine(&buf, b, 2, "tool-calls", 1500*time.Millisecond)
	p := ParseFromStderr(buf.String())
	if p == nil {
		t.Fatal("expected parse")
	}
	if p.InputTokens != 100 || p.OutputTokens != 50 || p.FinishReason != "tool-calls" || p.LLMRounds != 2 || p.DurationMs != 1500 {
		t.Fatalf("unexpected: %+v", p)
	}
}
