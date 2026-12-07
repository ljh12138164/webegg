package bridge

import (
	"strings"
	"testing"
)

func TestBuildPromptEmbedsLiveSchemasAndRules(t *testing.T) {
	prompt := BuildPrompt([]ToolDefinition{{
		Name:        "webegg_file_read",
		Description: "Read a local file",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"projectId": map[string]any{"type": "string"}}},
	}})

	for _, want := range []string{
		"webegg_file_read",
		"inputSchema",
		"每次只输出一个 webegg 代码块",
		"收到工具结果后，必须立刻规划并输出下一次 webegg 工具调用",
		"禁止仅凭记忆、文件名或常识猜测项目内容",
		"expectedHash",
		"一次工具调用几乎不可能完成复杂任务",
		"输出 [WebEgg:DONE] 前自检",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q", want)
		}
	}
}

func TestExtractToolCall(t *testing.T) {
	fenced := "```webegg\n{\"tool\":\"webegg_file_read\",\"arguments\":{\"projectId\":\"proj_1\",\"path\":\"main.go\"}}\n```"
	call := ExtractToolCall(fenced)
	if call == nil || call.Invalid || call.Tool != "webegg_file_read" || call.Arguments["path"] != "main.go" {
		t.Fatalf("unexpected extracted tool call: %#v", call)
	}

	// Takes last block when multiple appear.
	multi := "```webegg\n{\"tool\":\"webegg_project_list\",\"arguments\":{}}\n```\n\n```webegg\n{\"tool\":\"webegg_directory_list\",\"arguments\":{\"projectId\":\"proj_1\"}}\n```"
	call = ExtractToolCall(multi)
	if call == nil || call.Invalid || call.Tool != "webegg_directory_list" {
		t.Fatalf("expected last webegg block, got: %#v", call)
	}

	// Rejects malformed JSON inside webegg block.
	bad := "```webegg\n{\"tool\":\"webegg_file_read\"\n```"
	call = ExtractToolCall(bad)
	if call == nil || !call.Invalid {
		t.Fatalf("expected invalid tool call, got: %#v", call)
	}

	// Rejects non-webegg tool names.
	foreign := "```webegg\n{\"tool\":\"exec_shell\",\"arguments\":{}}\n```"
	call = ExtractToolCall(foreign)
	if call == nil || !call.Invalid {
		t.Fatalf("expected non-webegg tool to be rejected, got: %#v", call)
	}

	// Plain text returns nil.
	if got := ExtractToolCall("[WebEgg:DONE]\n已完成"); got != nil {
		t.Fatalf("expected nil for plain reply, got: %#v", got)
	}
}

func TestCompletionMarkerAndContinuationRules(t *testing.T) {
	if !HasCompletionMarker("[WebEgg:DONE]\n完成") {
		t.Fatal("expected completion marker to be detected")
	}
	if HasCompletionMarker("还没完成") {
		t.Fatal("unexpected completion marker")
	}
	if got := StripCompletionMarker("[WebEgg:DONE]\n完成"); got != "完成" {
		t.Fatalf("unexpected stripped text: %q", got)
	}

	if !NeedsContinuation("普通总结", 1, "读取 README") {
		t.Fatal("reply without [WebEgg:DONE] must continue")
	}
	if !NeedsContinuation("[WebEgg:DONE] 初步结论", 1, "分析项目结构") {
		t.Fatal("complex task with only 1 tool call must continue")
	}
	if NeedsContinuation("[WebEgg:DONE] 完整结论", 2, "分析项目结构") {
		t.Fatal("complex task with >=2 tool calls and [WebEgg:DONE] should complete")
	}
	if NeedsContinuation("[WebEgg:DONE] 文件内容如下", 1, "读取 README.md") {
		t.Fatal("simple read task with 1 tool call and [WebEgg:DONE] should complete")
	}

	stripped := StripToolBlocks("先看看\n```webegg\n{\"tool\":\"webegg_project_list\",\"arguments\":{}}\n```\n")
	if stripped != "先看看" {
		t.Fatalf("StripToolBlocks mismatch: %q", stripped)
	}
}
