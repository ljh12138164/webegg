package bridge

import (
	"path/filepath"
	"strings"
	"testing"

	"webegg-next/internal/chat"
)

func TestBridgeDrivesLocalConversation(t *testing.T) {
	store, err := chat.Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	bridge := New(store)
	command, err := bridge.Send(conversation.ID, "列出本地项目")
	if err != nil {
		t.Fatal(err)
	}
	next := bridge.Next("gemini", "")
	if next == nil || next.ID != command.ID || !next.Initialize || !next.NewSession {
		t.Fatalf("unexpected bridge command: %#v", next)
	}
	if bridge.Next("gemini", command.ID) != nil {
		t.Fatal("in-flight command should not be dispatched twice")
	}
	for _, event := range []Event{
		{Type: "ack", CommandID: command.ID},
		{Type: "tool.started", CommandID: command.ID, CallID: "tool_1", Tool: "webegg_project_list", Arguments: map[string]any{}},
		{Type: "tool.finished", CommandID: command.ID, CallID: "tool_1", Result: map[string]any{"ok": true}},
		{Type: "assistant.done", CommandID: command.ID, Text: "已列出项目。"},
	} {
		if err := bridge.HandleEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	updated, err := store.Get(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Messages) != 3 || updated.Messages[1].Role != "tool" || updated.Messages[2].Status != "complete" {
		t.Fatalf("unexpected local message timeline: %#v", updated.Messages)
	}
	if !updated.Initialized {
		t.Fatal("assistant completion should mark provider initialized")
	}
	if bridge.Next("gemini", "") != nil {
		t.Fatal("completed command should leave the queue")
	}
}

func TestBridgeFIFOAndGeminiURLMapping(t *testing.T) {
	store, err := chat.Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	c1, _ := store.Create("proj_1", "gemini")
	c2, _ := store.Create("proj_1", "gemini")
	_ = store.SetGeminiSession(c1.ID, "https://gemini.google.com/app/thread1", "Neon 高")

	b := New(store)
	cmd1, err := b.Send(c1.ID, "任务一")
	if err != nil {
		t.Fatal(err)
	}
	cmd2, err := b.Send(c2.ID, "任务二")
	if err != nil {
		t.Fatal(err)
	}

	first := b.Next("gemini", "")
	if first == nil || first.ID != cmd1.ID || first.NewSession || first.GeminiURL != "https://gemini.google.com/app/thread1" {
		t.Fatalf("expected FIFO mapped command first, got %#v", first)
	}
	if !b.HasPending() {
		t.Fatal("expected HasPending() to be true while commands are queued")
	}
	_ = b.HandleEvent(Event{Type: "assistant.done", CommandID: cmd1.ID, Text: "ok"})

	second := b.Next("gemini", "")
	if second == nil || second.ID != cmd2.ID || !second.NewSession {
		t.Fatalf("expected second unmapped command with NewSession=true, got %#v", second)
	}
	_ = b.HandleEvent(Event{Type: "assistant.done", CommandID: cmd2.ID, Text: "ok"})
	if b.HasPending() {
		t.Fatal("expected HasPending() to be false after all commands complete")
	}
}

func TestHandleEventRemovesErroredCommandAndCancelAll(t *testing.T) {
	store, err := chat.Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conv, err := store.Create("proj_bound", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	b := New(store)
	cmd, err := b.Send(conv.ID, "测试")
	if err != nil {
		t.Fatal(err)
	}
	if cmd.ProjectID != "proj_bound" {
		t.Fatalf("expected ProjectID propagated on Command, got %q", cmd.ProjectID)
	}
	// Cancel active message in store first, then simulate runner emitting an error event.
	_ = store.CancelActive(conv.ID)
	_ = b.HandleEvent(Event{Type: "error", CommandID: cmd.ID, Message: "额度用尽"})
	if next := b.Next("gemini", ""); next != nil {
		t.Fatalf("expected errored command to be removed even when store rejects update, got %#v", next)
	}

	_, err = b.Send(conv.ID, "第二条")
	if err != nil {
		t.Fatal(err)
	}
	b.CancelAll("已切换账号")
	if next := b.Next("gemini", ""); next != nil {
		t.Fatalf("expected CancelAll to clear queued commands, got %#v", next)
	}
	updated, _ := store.Get(conv.ID)
	last := updated.Messages[len(updated.Messages)-1]
	if last.Status != "error" || last.Content != "已切换账号" {
		t.Fatalf("expected CancelAll to mark queued assistant message as interrupted, got %#v", last)
	}
}

func TestBuildHistorySkipsErrorsAndIncludesAttachments(t *testing.T) {
	history := buildHistory(chat.Conversation{
		Messages: []chat.Message{
			{Role: "user", Content: "看看这张截图", Attachments: []string{"clip.png"}},
			{Role: "assistant", Status: "complete", Content: "已查看截图"},
			{Role: "assistant", Status: "error", Content: "检测到当前 Gemini 账号额度已达上限"},
		},
	})
	if !strings.Contains(history, "[附件: clip.png]") {
		t.Fatalf("expected attachment metadata in history, got %q", history)
	}
	if strings.Contains(history, "额度已达上限") {
		t.Fatalf("expected error messages to be excluded from history, got %q", history)
	}
}

func TestBuildHistoryKeepsMostRecentContextWithinBudget(t *testing.T) {
	messages := []chat.Message{{Role: "user", Content: "oldest"}}
	for range 10 {
		messages = append(messages, chat.Message{Role: "assistant", Content: strings.Repeat("旧", 2000)})
	}
	messages = append(messages, chat.Message{Role: "user", Content: "latest"})
	history := buildHistory(chat.Conversation{Messages: messages})
	if len(history) > 20_000 || strings.Contains(history, "oldest") || !strings.HasSuffix(history, "用户：latest\n") {
		t.Fatalf("history failed to prioritize the newest context (%d bytes)", len(history))
	}
}
