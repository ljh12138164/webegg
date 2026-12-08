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
		"每次调用工具都会消耗用户的网页对话额度",
		"禁止凭猜测回答",
		"webegg_grep",
		"lineLimit",
		"expectedHash",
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
	if NeedsContinuationForScope("[WebEgg:DONE] 完整结论", 1, "分析项目结构", true) {
		t.Fatal("scoped project task with 1 tool call and [WebEgg:DONE] should complete")
	}
	if NeedsContinuation("[WebEgg:DONE] 文件内容如下", 1, "读取 README.md") {
		t.Fatal("simple read task with 1 tool call and [WebEgg:DONE] should complete")
	}
	if !NeedsContinuationForScope("[WebEgg:DONE]\n本轮工具调用次数已达到单轮上限，尚未修改任何代码。下一轮需读取 1001-2052 行。", 1, "实现本地 Skill 索引", true) {
		t.Fatal("premature fake tool-limit stop must trigger auto-continue even with [WebEgg:DONE]")
	}
	if !NeedsContinuationForScope("[WebEgg:DONE]\n当前对话线程的底层工具调用额度已达到上限（剩余 0 次），因此尚未执行文件写入修改。", 0, "继续", true) {
		t.Fatal("fake remaining-0 tool quota excuse must trigger auto-continue")
	}
	if !NeedsContinuationForScope("[WebEgg:DONE]\n底层工具调用额度已用尽，剩余 0 次。", 0, "继续", true) {
		t.Fatal("fake exhausted tool quota excuse must trigger auto-continue")
	}

	stripped := StripToolBlocks("先看看\n```webegg\n{\"tool\":\"webegg_project_list\",\"arguments\":{}}\n```\n")
	if stripped != "先看看" {
		t.Fatalf("StripToolBlocks mismatch: %q", stripped)
	}
}

func TestExtractToolCallWithEmbeddedBackticksAndProjectScope(t *testing.T) {
	payload := "```webegg\n{\"tool\":\"webegg_file_write\",\"arguments\":{\"projectId\":\"proj_1\",\"path\":\"README.md\",\"content\":\"```go\\nfmt.Println()\\n```\",\"expectedHash\":\"abc\"}}\n```"
	call := ExtractToolCall(payload)
	if call == nil || call.Invalid || call.Tool != "webegg_file_write" {
		t.Fatalf("expected embedded backticks in webegg_file_write to parse cleanly, got %#v", call)
	}
	if gotContent, _ := call.Arguments["content"].(string); !strings.Contains(gotContent, "```go") {
		t.Fatalf("expected content with backticks preserved, got %q", gotContent)
	}
	if stripped := StripToolBlocks("前缀\n" + payload + "\n后缀"); stripped != "前缀\n\n后缀" {
		t.Fatalf("expected StripToolBlocks to strip full embedded-backtick block, got %q", stripped)
	}

	scoped := BuildPromptForProject([]ToolDefinition{
		{Name: "webegg_project_list", Description: "List all"},
		{Name: "webegg_file_patch", Description: "Patch file"},
	}, &ProjectScope{ID: "proj_only", Name: "WebEgg"})
	if strings.Contains(scoped, `"name": "webegg_project_list"`) {
		t.Fatalf("scoped prompt should omit webegg_project_list tool definition")
	}
	if !strings.Contains(scoped, "proj_only") || !strings.Contains(scoped, "WebEgg") {
		t.Fatalf("scoped prompt missing bound project metadata")
	}
}

func TestIsQuotaLimitedDetection(t *testing.T) {
	for _, msg := range []string{
		"您已达到 Pro 模型的使用上限，请在 14:30 后再试。",
		"You've reached your usage limit. Upgrade to Google AI Pro to continue.",
		"Rate limit exceeded. Too many requests.",
	} {
		if !IsQuotaLimited(msg) {
			t.Fatalf("expected quota limit detected for %q", msg)
		}
	}
	codeReply := "```go\nconst notice = \"rate limit quota\"\n```\n[WebEgg:DONE]\n已读取代码。"
	if IsQuotaLimited(codeReply) {
		t.Fatalf("code block mentioning quota should not falsely trigger quota limit")
	}
	toolReply := "```webegg\n{\"tool\":\"webegg_grep\",\"arguments\":{\"projectId\":\"p1\",\"pattern\":\"quota\"}}\n```"
	if IsQuotaLimited(toolReply) {
		t.Fatalf("tool call searching for quota should not trigger quota limit")
	}
	for _, msg := range []string{
		"Upgrade to Google AI Pro for higher usage limits.",
		"Something went wrong. Try again later.",
		"请稍后再试。",
		"[WebEgg:DONE]\n已修复应用显示的 Rate limit exceeded 提示。",
		"本轮工具调用次数已达到单轮上限，尚未修改任何代码。",
		"当前对话线程的底层工具调用额度已达到上限（剩余 0 次），因此尚未执行文件写入修改。",
		"底层工具调用额度已用尽，剩余 0 次。",
	} {
		if IsQuotaLimited(msg) {
			t.Fatalf("false quota limit for %q", msg)
		}
	}
}
