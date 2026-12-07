package bridge

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"webegg-next/internal/cdp"
	"webegg-next/internal/chat"
)

type mockExecutor struct {
	calls []map[string]any
	fn    func(name string, args map[string]any) (ToolCallOutcome, error)
}

func (m *mockExecutor) ListTools(_ context.Context) ([]ToolDefinition, error) {
	return []ToolDefinition{{Name: "webegg_project_list", Description: "List projects"}}, nil
}

func (m *mockExecutor) CallTool(_ context.Context, name string, args map[string]any) (ToolCallOutcome, error) {
	m.calls = append(m.calls, args)
	return m.fn(name, args)
}

type mockApprovalChecker struct {
	statuses map[string]string
}

func (m *mockApprovalChecker) Status(id string) string {
	return m.statuses[id]
}

func TestHostControllerInvokeToolWithApproval(t *testing.T) {
	exec := &mockExecutor{}
	exec.fn = func(_ string, args map[string]any) (ToolCallOutcome, error) {
		if args["approvalId"] == "approval_1" {
			return ToolCallOutcome{OK: true, Result: map[string]any{"done": true}}, nil
		}
		return ToolCallOutcome{
			OK: false,
			Error: &ToolCallError{
				Code:       "APPROVAL_REQUIRED",
				Message:    "need approval",
				ApprovalID: "approval_1",
				Tool:       "webegg_file_write",
			},
		}, nil
	}
	approvals := &mockApprovalChecker{statuses: map[string]string{"approval_1": "approved"}}
	hc := &HostController{executor: exec, approvals: approvals}

	outcome, err := hc.invokeToolWithApproval(context.Background(), "webegg_file_write", map[string]any{"path": "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.OK || len(exec.calls) != 2 || exec.calls[1]["approvalId"] != "approval_1" {
		t.Fatalf("expected approval retry flow, got outcome=%#v calls=%#v", outcome, exec.calls)
	}

	approvals.statuses["approval_1"] = "rejected"
	outcome, err = hc.invokeToolWithApproval(context.Background(), "webegg_file_write", map[string]any{"path": "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if outcome.OK || outcome.Error == nil || outcome.Error.Code != "APPROVAL_REJECTED" {
		t.Fatalf("expected APPROVAL_REJECTED, got %#v", outcome)
	}
}

func TestPushTurnEventPreservesDoneWhenFull(t *testing.T) {
	hc := &HostController{
		turnCh: make(chan cdp.BridgeEvent, 2),
	}
	hc.pushTurnEvent(cdp.BridgeEvent{Type: "delta", TurnID: "t1", Text: "1"})
	hc.pushTurnEvent(cdp.BridgeEvent{Type: "delta", TurnID: "t1", Text: "2"})
	hc.pushTurnEvent(cdp.BridgeEvent{Type: "done", TurnID: "t1", Text: "final"})

	var sawDone bool
	for range 2 {
		ev := <-hc.turnCh
		if ev.Type == "done" && ev.Text == "final" {
			sawDone = true
		}
	}
	if !sawDone {
		t.Fatal("done event was dropped when turnCh was full")
	}
}

func TestShouldBreakAutoContinueAndCollectCodeFiles(t *testing.T) {
	if !shouldBreakAutoContinue("请选择操作方案", []chat.PromptOption{{Label: "方案1"}}, 0, 0, "") {
		t.Fatal("expected turn with interactive options to break auto-continue immediately")
	}
	if !shouldBreakAutoContinue("这是相同的回复。", nil, 1, 0, "这是相同的回复。") {
		t.Fatal("expected repeated identical non-tool reply to break auto-continue")
	}
	if !shouldBreakAutoContinue("你希望修改哪个文件？", nil, 2, 0, "") {
		t.Fatal("expected repeated question after nudges to break auto-continue")
	}
	if shouldBreakAutoContinue("继续执行下一步分析", nil, 0, 0, "") {
		t.Fatal("initial non-question reply without options should still allow continuation")
	}

	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, ".git"), 0o700)
	_ = os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o700)
	_ = os.MkdirAll(filepath.Join(root, "src"), 0o700)
	_ = os.WriteFile(filepath.Join(root, ".git", "config"), []byte("ignored"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "node_modules", "pkg", "index.js"), []byte("ignored"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "src", "main.go"), []byte("package main\n"), 0o600)
	_ = os.WriteFile(filepath.Join(root, "src", "blob.bin"), []byte{0x00, 0x01, 0x02}, 0o600)

	files, err := collectCodeImportFiles(root, 40, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || filepath.Base(files[0]) != "main.go" {
		t.Fatalf("expected only src/main.go, got %#v", files)
	}
}
