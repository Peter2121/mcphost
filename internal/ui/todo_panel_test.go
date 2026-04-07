package ui

import (
	"testing"
)

func TestParseTodosFromWriteArgs(t *testing.T) {
	args := `{"todos":[{"id":"1","content":"A","status":"pending"},{"id":"2","content":"B","status":"completed"}]}`
	items := parseTodosFromWriteArgs(args)
	if len(items) != 2 || items[0].Content != "A" || items[1].Status != "completed" {
		t.Fatalf("got %#v", items)
	}
}

func TestParseTodosFromReadResult(t *testing.T) {
	text := "[X] done\n[ ] todo\n[~] wip"
	items := parseTodosFromReadResult(text)
	if len(items) != 3 {
		t.Fatalf("len %d", len(items))
	}
	if items[0].Status != "completed" || items[1].Status != "pending" || items[2].Status != "in_progress" {
		t.Fatalf("statuses: %#v", items)
	}
}

func TestIsTodoPrefixedTool(t *testing.T) {
	if !isTodoPrefixedTool("myserver__todowrite") {
		t.Fatal("expected todo tool")
	}
	if isTodoPrefixedTool("myserver__bash") {
		t.Fatal("unexpected")
	}
}
