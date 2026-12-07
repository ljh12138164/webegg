package cdp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSelectGeminiTarget(t *testing.T) {
	targets := []Target{
		{ID: "sw1", Type: "service_worker", URL: "https://gemini.google.com/sw.js", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/sw/1"},
		{ID: "p1", Type: "page", URL: "https://accounts.google.com/v3/signin", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/1"},
	}
	selected, state := SelectGeminiTarget(targets)
	if state != SessionNeedsLogin || selected == nil || selected.ID != "p1" {
		t.Fatalf("expected needs_login with p1, got state=%s target=%#v", state, selected)
	}

	targets = append(targets, Target{
		ID:                   "p2",
		Type:                 "page",
		URL:                  "https://gemini.google.com/app",
		WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/2",
	})
	selected, state = SelectGeminiTarget(targets)
	if state != SessionReady || selected == nil || selected.ID != "p2" {
		t.Fatalf("expected ready with p2, got state=%s target=%#v", state, selected)
	}

	selected, state = SelectGeminiTarget([]Target{{ID: "bg", Type: "background_page", URL: "https://gemini.google.com/app"}})
	if state != SessionDisconnected || selected != nil {
		t.Fatalf("expected disconnected, got state=%s target=%#v", state, selected)
	}
}

func TestClientDialOmitsOriginAndRoutesRPCAndBindings(t *testing.T) {
	var receivedOrigin string
	var mu sync.Mutex
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		receivedOrigin = r.Header.Get("Origin")
		mu.Unlock()

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("upgrade err: %v", err)
			return
		}
		defer conn.Close()

		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req rpcRequest
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}
			if req.Method == "Runtime.addBinding" {
				_ = conn.WriteJSON(map[string]any{
					"method": "Runtime.bindingCalled",
					"params": map[string]any{
						"name":    BindingName,
						"payload": `{"type":"delta","turnId":"t1","text":"hi"}`,
					},
				})
			}
			_ = conn.WriteJSON(map[string]any{
				"id":     req.ID,
				"result": map[string]any{"ok": true, "echoMethod": req.Method},
			})
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := Dial(ctx, wsURL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mu.Lock()
	origin := receivedOrigin
	mu.Unlock()
	if origin != "" {
		t.Fatalf("expected empty Origin header on CDP dial, got %q", origin)
	}

	eventCh := make(chan BridgeEvent, 1)
	session := &Session{client: client, onEvent: func(ev BridgeEvent) { eventCh <- ev }}
	client.Subscribe("Runtime.bindingCalled", session.handleBindingCalled)

	var out map[string]any
	if err := client.Call(ctx, "Runtime.addBinding", map[string]string{"name": BindingName}, &out); err != nil {
		t.Fatal(err)
	}
	if out["ok"] != true || out["echoMethod"] != "Runtime.addBinding" {
		t.Fatalf("unexpected RPC output: %#v", out)
	}

	select {
	case ev := <-eventCh:
		if ev.Type != "delta" || ev.TurnID != "t1" || ev.Text != "hi" {
			t.Fatalf("unexpected bridge event: %#v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Runtime.bindingCalled event")
	}
}

func TestSessionIntentionalCloseDoesNotFireOnDetach(t *testing.T) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client, err := Dial(ctx, wsURL)
	if err != nil {
		t.Fatal(err)
	}

	detachCalled := make(chan struct{}, 1)
	session := NewSession(0, "")
	session.client = client
	session.state = SessionReady
	session.OnDetach(func(_ error) {
		detachCalled <- struct{}{}
	})
	go func() {
		<-client.Done()
		session.notifyDetach(client.Err())
	}()

	if err := session.Close(); err != nil {
		t.Fatal(err)
	}

	select {
	case <-detachCalled:
		t.Fatal("intentional Session.Close must not fire OnDetach")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestSessionCloseBrowserSendsBrowserClose(t *testing.T) {
	methods := make(chan string, 2)
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req rpcRequest
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}
			methods <- req.Method
			_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
			if req.Method == "Browser.close" {
				return
			}
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := Dial(ctx, wsURL)
	if err != nil {
		t.Fatal(err)
	}

	session := NewSession(0, "")
	session.client = client
	session.state = SessionReady

	if err := session.CloseBrowser(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case method := <-methods:
		if method != "Browser.close" {
			t.Fatalf("expected Browser.close, got %q", method)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for Browser.close")
	}
}

func TestSelectGeminiTargetExcluding(t *testing.T) {
	targets := []Target{
		{ID: "t1", Type: "page", URL: "https://gemini.google.com/app/aaa", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/1"},
		{ID: "t2", Type: "page", URL: "https://gemini.google.com/app/bbb", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/2"},
	}
	selected, state := SelectGeminiTargetExcluding(targets, map[string]bool{"t1": true})
	if state != SessionReady || selected == nil || selected.ID != "t2" {
		t.Fatalf("expected t2 when t1 claimed, got state=%s target=%#v", state, selected)
	}

	none, noneState := SelectGeminiTargetExcluding(targets, map[string]bool{"t1": true, "t2": true})
	if none != nil || noneState != SessionDisconnected {
		t.Fatalf("expected nil/disconnected when all claimed, got state=%s target=%#v", noneState, none)
	}
}

func TestSessionUploadFilesAndSignOut(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	var mu sync.Mutex
	var calls []string
	var interceptDisabledAfter bool
	var uploadedFiles []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req rpcRequest
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}
			mu.Lock()
			calls = append(calls, req.Method)
			if req.Method == "Page.setInterceptFileChooserDialog" {
				rawParams, _ := json.Marshal(req.Params)
				if strings.Contains(string(rawParams), `"enabled":false`) {
					interceptDisabledAfter = true
				}
			}
			if req.Method == "DOM.setFileInputFiles" {
				var p struct {
					Files []string `json:"files"`
				}
				rawParams, _ := json.Marshal(req.Params)
				_ = json.Unmarshal(rawParams, &p)
				uploadedFiles = p.Files
			}
			mu.Unlock()

			if req.Method == "Runtime.evaluate" {
				_ = conn.WriteJSON(map[string]any{
					"method": "Page.fileChooserOpened",
					"params": map[string]any{"backendNodeId": 77, "mode": "selectMultiple"},
				})
			}
			_ = conn.WriteJSON(map[string]any{"id": req.ID, "result": map[string]any{}})
		}
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	client, err := Dial(ctx, wsURL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	session := NewSession(0, "")
	session.client = client
	session.state = SessionReady
	client.Subscribe("Page.fileChooserOpened", session.handleFileChooserOpened)

	if err := session.UploadFiles(ctx, []string{`C:\demo\a.go`}, `void 0`); err != nil {
		t.Fatal(err)
	}
	if !interceptDisabledAfter || len(uploadedFiles) != 1 || uploadedFiles[0] != `C:\demo\a.go` {
		t.Fatalf("unexpected upload flow: interceptDisabled=%v files=%#v", interceptDisabledAfter, uploadedFiles)
	}

	if err := session.ClearSessionAndSignOut(ctx, "https://accounts.google.com/Logout"); err != nil {
		t.Fatal(err)
	}
	if session.State() != SessionNeedsLogin {
		t.Fatalf("expected SessionNeedsLogin after signout, got %s", session.State())
	}
	mu.Lock()
	joined := strings.Join(calls, ",")
	mu.Unlock()
	for _, want := range []string{"DOM.setFileInputFiles", "Network.clearBrowserCookies", "Storage.clearDataForOrigin", "Page.navigate"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected CDP method %q in calls: %s", want, joined)
		}
	}
}
