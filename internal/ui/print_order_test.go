package ui

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"
	"github.com/mark3labs/mcphost/internal/app"
)

// runCmdsAdversarially emulates the Bubble Tea runtime, but always runs the
// most recently returned command first (the worst case of goroutine
// scheduling). Messages produced by one sequence are delivered in order, as
// the real runtime does. It returns everything printed above the program.
func runCmdsAdversarially(t *testing.T, m *AppModel, pending []tea.Cmd) string {
	t.Helper()
	var out strings.Builder

	var deliver func(msg tea.Msg)
	deliver = func(msg tea.Msg) {
		if msg == nil {
			return
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			pending = append(pending, batch...)
			return
		}
		v := reflect.ValueOf(msg)
		if v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeOf(tea.Cmd(nil)) {
			// tea.Sequence: run the commands one at a time, in order.
			for i := 0; i < v.Len(); i++ {
				if c := v.Index(i).Interface().(tea.Cmd); c != nil {
					deliver(c())
				}
			}
			return
		}
		if v.Type().Name() == "printLineMessage" {
			out.WriteString(v.FieldByName("messageBody").String())
			out.WriteString("\n")
		}
		_, cmd := m.Update(msg)
		if cmd != nil {
			pending = append(pending, cmd)
		}
	}

	for steps := 0; len(pending) > 0; steps++ {
		if steps > 1000 {
			t.Fatal("command loop did not settle")
		}
		last := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if last != nil {
			deliver(last())
		}
	}
	return out.String()
}

// TestScrollbackPrintOrder checks that text streamed before a tool call, the
// tool call, its result and the LLM round line reach the scrollback in event
// order, whatever order Bubble Tea runs the returned commands in.
func TestScrollbackPrintOrder(t *testing.T) {
	m, stream, _ := newTestAppModel(&stubAppController{})
	m.compactMode = true

	var pending []tea.Cmd
	send := func(msg tea.Msg) {
		_, cmd := m.Update(msg)
		if cmd != nil {
			pending = append(pending, cmd)
		}
	}

	stream.renderedContent = "MARK-TEXT-1"
	send(app.ToolCallStartedEvent{ToolName: "srv__first", ToolArgs: `{"q":"MARK-CALL-1"}`})
	send(app.ToolResultEvent{ToolName: "srv__first", ToolArgs: `{"q":"MARK-CALL-1"}`, Result: "MARK-RESULT-1"})
	send(app.LLMStepCompleteEvent{Usage: fantasy.Usage{InputTokens: 11, OutputTokens: 22}, FinishReason: fantasy.FinishReasonToolCalls})
	stream.renderedContent = "MARK-TEXT-2"
	send(app.ToolCallStartedEvent{ToolName: "srv__second", ToolArgs: `{"q":"MARK-CALL-2"}`})
	send(app.ToolResultEvent{ToolName: "srv__second", ToolArgs: `{"q":"MARK-CALL-2"}`, Result: "MARK-RESULT-2"})

	out := runCmdsAdversarially(t, m, pending)

	order := []string{"MARK-TEXT-1", "MARK-CALL-1", "MARK-RESULT-1", "LLM round", "MARK-TEXT-2", "MARK-CALL-2", "MARK-RESULT-2"}
	prev := -1
	for _, marker := range order {
		idx := strings.Index(out, marker)
		if idx < 0 {
			t.Fatalf("%q not printed; output:\n%s", marker, out)
		}
		if idx < prev {
			t.Fatalf("%q printed out of order; output:\n%s", marker, out)
		}
		prev = idx
	}
	if m.printing || len(m.printQueue) != 0 {
		t.Fatalf("print queue not drained: printing=%v queue=%d", m.printing, len(m.printQueue))
	}
}
