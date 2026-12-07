package chat

import (
	"path/filepath"
	"testing"
)

func TestConversationLifecycleAndRestore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chats.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddUserMessage(conversation.ID, "读取项目入口并运行测试"); err != nil {
		t.Fatal(err)
	}
	needsInit, err := store.NeedsInitialization(conversation.ID)
	if err != nil || !needsInit {
		t.Fatal("new conversation should require initialization")
	}
	if err := store.SetAssistantByCommand(conversation.ID, "我先查看项目。", "running", true); err != nil {
		t.Fatal(err)
	}
	if err := store.StartTool(conversation.ID, "tool_1", "webegg_project_list", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishTool(conversation.ID, "tool_1", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantByCommand(conversation.ID, "项目已读取。", "complete", false); err != nil {
		t.Fatal(err)
	}
	if err := store.Archive(conversation.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Restore(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.ID == conversation.ID || restored.Archived || restored.Initialized || len(restored.Messages) != 3 {
		t.Fatalf("unexpected restored conversation: %#v", restored)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	persisted, err := reopened.Get(restored.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.Messages[0].Content != "读取项目入口并运行测试" || persisted.Messages[1].Tool != "webegg_project_list" {
		t.Fatalf("messages were not persisted in order: %#v", persisted.Messages)
	}
	list := reopened.List("proj_1")
	if len(list.Active) != 1 || len(list.Archived) != 1 {
		t.Fatalf("unexpected conversation list: %#v", list)
	}
}

func TestUsageStatsAggregateLocalActivity(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddUserMessage(conversation.ID, "读取项目"); err != nil {
		t.Fatal(err)
	}
	if err := store.StartTool(conversation.ID, "tool_1", "webegg_file_read", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishTool(conversation.ID, "tool_1", map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantByCommand(conversation.ID, "完成", "complete", true); err != nil {
		t.Fatal(err)
	}
	usage := store.Usage(7)
	if usage.Conversations != 1 || usage.ToolCalls != 1 || usage.Messages != 2 {
		t.Fatalf("unexpected usage totals: %#v", usage)
	}
	if len(usage.Tools) != 1 || usage.Tools[0].Category != "文件读取" {
		t.Fatalf("unexpected tool usage: %#v", usage.Tools)
	}
	if len(usage.Days) != 7 || usage.Days[6].ToolCalls != 1 {
		t.Fatalf("unexpected daily usage: %#v", usage.Days)
	}
}

func TestRecoverInterruptedMarksIncompleteMessages(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddCommandPlaceholder(conversation.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.StartTool(conversation.ID, "tool_1", "webegg_file_read", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := store.RecoverInterrupted(); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.Get(conversation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Messages[0].Role != "tool" || recovered.Messages[0].Status != "complete" || recovered.Messages[0].Result == nil {
		t.Fatalf("interrupted tool was not recovered: %#v", recovered.Messages[0])
	}
	if recovered.Messages[1].Status != "error" || recovered.Messages[1].Content == "" {
		t.Fatalf("interrupted assistant was not recovered: %#v", recovered.Messages[1])
	}
}

func TestTidyEmptyRemovesOnlyEmptyActiveConversations(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	empty, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddUserMessage(empty.ID, "任务"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create("proj_1", "gemini"); err != nil {
		t.Fatal(err)
	}
	other, err := store.Create("proj_2", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	removed, err := store.DeleteEmpty("proj_1")
	if err != nil || removed != 1 {
		t.Fatalf("expected one removed conversation, got %d, %v", removed, err)
	}
	if _, err := store.Get(other.ID); err != nil {
		t.Fatal("other project conversations must be kept")
	}
	if err := store.Archive(other.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteEmpty("proj_2"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(other.ID); err != nil {
		t.Fatal("archived conversations must not be removed by tidy")
	}
}

func TestModelUsageRenameForkEditAndRegenerate(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conv, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetGeminiSession(conv.ID, "https://gemini.google.com/app/abc123", "Neon 高"); err != nil {
		t.Fatal(err)
	}
	u1, err := store.AddUserMessage(conv.ID, "第一条问题")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantMeta(conv.ID, "Neon 高", "user@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantByCommand(conv.ID, "第一条回答", "complete", true); err != nil {
		t.Fatal(err)
	}

	usage := store.Usage(7)
	if len(usage.Models) != 1 || usage.Models[0].Model != "Neon 高" || usage.Models[0].Messages != 2 || usage.EstimatedTokens <= 0 {
		t.Fatalf("unexpected model usage stats: %#v", usage.Models)
	}

	renamed, err := store.Rename(conv.ID, "自定义会话标题")
	if err != nil || renamed.Title != "自定义会话标题" {
		t.Fatalf("rename failed: %#v, %v", renamed, err)
	}

	forked, err := store.Fork(conv.ID, u1.ID)
	if err != nil || forked.ID == conv.ID || len(forked.Messages) != 1 || forked.GeminiURL != "" {
		t.Fatalf("fork failed: %#v, %v", forked, err)
	}

	edited, err := store.EditUserMessage(conv.ID, u1.ID, "修改后的问题")
	if err != nil || len(edited.Messages) != 2 || edited.Messages[0].Content != "修改后的问题" || edited.Messages[1].Status != "queued" {
		t.Fatalf("edit user message failed: %#v, %v", edited, err)
	}

	prompt, regen, err := store.PrepareRegenerate(conv.ID)
	if err != nil || prompt != "修改后的问题" || len(regen.Messages) != 2 || regen.Messages[1].Status != "queued" {
		t.Fatalf("prepare regenerate failed: prompt=%q conv=%#v err=%v", prompt, regen, err)
	}
}

func TestExtrasOptionsAndAccountWindowUsage(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	conv, err := store.Create("proj_1", "gemini")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddUserMessage(conv.ID, "帮我看下这个文件"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLatestUserAttachments(conv.ID, []string{"app.go"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantMeta(conv.ID, "Neon 高", "acc@example.com"); err != nil {
		t.Fatal(err)
	}
	opts := []PromptOption{{Label: "方案 A", Description: "继续修改"}, {Label: "方案 B"}}
	if err := store.SetAssistantExtras(conv.ID, "先检查路由与状态流", opts); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAssistantByCommand(conv.ID, "请选择方案", "complete", true); err != nil {
		t.Fatal(err)
	}

	got, err := store.Get(conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages[0].Attachments) != 1 || got.Messages[0].Attachments[0] != "app.go" {
		t.Fatalf("expected user attachment saved, got %#v", got.Messages[0].Attachments)
	}
	if got.Messages[1].Thought != "先检查路由与状态流" || len(got.Messages[1].Options) != 2 {
		t.Fatalf("expected thought and options saved, got %#v", got.Messages[1])
	}

	acc := store.AccountWindowUsage("acc@example.com")
	if acc.Messages3h != 2 || acc.Messages24h != 2 || acc.Messages7d != 2 || acc.Tokens24h <= 0 {
		t.Fatalf("unexpected account window stats: %#v", acc)
	}

	if err := store.ClearConversationOptions(conv.ID); err != nil {
		t.Fatal(err)
	}
	cleared, _ := store.Get(conv.ID)
	if len(cleared.Messages[1].Options) != 0 {
		t.Fatalf("expected options cleared, got %#v", cleared.Messages[1].Options)
	}
}
