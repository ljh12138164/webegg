package bridge

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"webegg-next/internal/cdp"
	"webegg-next/internal/chat"
)

func TestSubmitInputDispatchesOnce(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		confirmed    bool
		want         []string
	}{
		{"click", "click", true, []string{"prepare", "mouseMoved", "mousePressed", "mouseReleased", "verify"}},
		{"enter", "enter", true, []string{"prepare", "rawKeyDown", "char", "keyUp", "verify"}},
		{"unconfirmed click", "click", false, []string{"prepare", "mouseMoved", "mousePressed", "mouseReleased", "verify", "stop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var events []string
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/json/list" {
					_, _ = w.Write([]byte(`[{"id":"fixture","type":"page","url":"https://gemini.google.com/app","webSocketDebuggerUrl":"ws://` + r.Host + `/page"}]`))
					return
				}
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer conn.Close()
				for {
					var req struct {
						ID     int
						Method string
						Params struct{ Type, Expression string }
					}
					if err := conn.ReadJSON(&req); err != nil {
						return
					}
					var event string
					result := map[string]any{}
					switch {
					case strings.Contains(req.Params.Expression, ".prepareSend("):
						event = "prepare"
						result["result"] = map[string]any{"value": map[string]any{"ok": true, "method": tc.method, "x": 25, "y": 45}}
					case strings.Contains(req.Params.Expression, ".verifySubmitted("):
						event = "verify"
						result["result"] = map[string]any{"value": map[string]bool{"submitted": tc.confirmed}}
					case strings.Contains(req.Params.Expression, ".stopWatch("):
						event = "stop"
					case strings.HasPrefix(req.Method, "Input.dispatch"):
						event = req.Params.Type
					}
					if event != "" {
						mu.Lock()
						events = append(events, event)
						mu.Unlock()
					}
					if err := conn.WriteJSON(map[string]any{"id": req.ID, "result": result}); err != nil {
						return
					}
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session := cdp.NewSession(server.Listener.Addr().(*net.TCPAddr).Port, "")
			if state, err := session.Attach(ctx); err != nil || state != cdp.SessionReady {
				t.Fatalf("attach = %v, %v", state, err)
			}
			defer session.Close()

			hc := &HostController{}
			cancelCtx, cancelSend := context.WithCancel(ctx)
			cancelSend()
			if _, err := hc.submitInput(cancelCtx, session, "cancelled", `"取消"`); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled submit = %v", err)
			}
			start := time.Now()
			_, err := hc.submitInput(ctx, session, "turn", `"第一行\n第二行"`)
			if (err == nil) != tc.confirmed {
				t.Fatalf("submit error = %v, confirmed = %v", err, tc.confirmed)
			}
			if time.Since(start) < 50*time.Millisecond {
				t.Fatal("submitted before the minimum pause")
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(events, tc.want) {
				t.Fatalf("events = %v, want %v", events, tc.want)
			}
		})
	}
}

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

	outcome, err := hc.invokeToolWithApproval(context.Background(), "conv_1", "webegg_file_write", map[string]any{"path": "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.OK || len(exec.calls) != 2 || exec.calls[1]["approvalId"] != "approval_1" {
		t.Fatalf("expected approval retry flow, got outcome=%#v calls=%#v", outcome, exec.calls)
	}

	approvals.statuses["approval_1"] = "rejected"
	outcome, err = hc.invokeToolWithApproval(context.Background(), "conv_1", "webegg_file_write", map[string]any{"path": "a.txt"})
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

func TestUploadWaitsForSettledBatch(t *testing.T) {
	before := uploadStatus{Count: 1}
	for _, test := range []struct {
		name   string
		status uploadStatus
		want   bool
	}{
		{"prior attachment only", uploadStatus{Count: 1}, false},
		{"first result of two", uploadStatus{Count: 2}, false},
		{"all previews still uploading", uploadStatus{Count: 3, Uploading: true}, false},
		{"entire batch settled", uploadStatus{Count: 3}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.status.settledSince(before, 2); got != test.want {
				t.Fatalf("settledSince = %v, want %v", got, test.want)
			}
		})
	}
}

func TestGeminiRoutesPreserveAccountScope(t *testing.T) {
	const thread = "https://gemini.google.com/u/2/app/abc"
	if got := normalizeGeminiURL(thread + "?src=test#top"); got != thread || extractGeminiThreadID(got) != "abc" {
		t.Fatalf("scoped route could not be recognized: %q", got)
	}
	for _, wrong := range []string{
		"https://gemini.google.com/u/1/app/abc",
		"https://gemini.google.com/u/2/app",
		"https://example.test/gemini.google.com/u/2/app/abc",
	} {
		if matchesGeminiRoute(normalizeGeminiURL(wrong), thread) {
			t.Fatalf("accepted mismatched route: %q", wrong)
		}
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

	filtered := filterProjectListResult(map[string]any{
		"projects": []map[string]string{
			{"id": "proj_1", "name": "One"},
			{"id": "proj_2", "name": "Two"},
		},
	}, &ProjectScope{ID: "proj_2", Name: "Two"})
	projectsMap := filtered.(map[string]any)["projects"].([]map[string]string)
	if len(projectsMap) != 1 || projectsMap[0]["id"] != "proj_2" {
		t.Fatalf("expected filtered project list with only proj_2, got %#v", filtered)
	}
}
