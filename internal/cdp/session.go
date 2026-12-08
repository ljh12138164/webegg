package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const BindingName = "__webeggEmit"

type Target struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type PromptOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type BridgeEvent struct {
	Type                 string         `json:"type"`
	TurnID               string         `json:"turnId,omitempty"`
	Text                 string         `json:"text,omitempty"`
	Thought              string         `json:"thought,omitempty"`
	Options              []PromptOption `json:"options,omitempty"`
	State                string         `json:"state,omitempty"`
	Message              string         `json:"message,omitempty"`
	URL                  string         `json:"url,omitempty"`
	AccountEmail         string         `json:"accountEmail,omitempty"`
	CurrentModel         string         `json:"currentModel,omitempty"`
	CurrentThinkingLevel string         `json:"currentThinkingLevel,omitempty"`
	Plan                 string         `json:"plan,omitempty"`
	QuotaStatus          string         `json:"quotaStatus,omitempty"`
	QuotaNotice          string         `json:"quotaNotice,omitempty"`
	QuotaResetAt         string         `json:"quotaResetAt,omitempty"`
	QuotaLimited         bool           `json:"quotaLimited,omitempty"`
}

type SessionState string

const (
	SessionDisconnected SessionState = "disconnected"
	SessionNeedsLogin   SessionState = "needs_login"
	SessionReady        SessionState = "ready"
)

type Session struct {
	port             int
	bridgeJS         string
	defaultURL       string
	claimedTargetsFn func() map[string]bool

	mu            sync.RWMutex
	client        *Client
	target        Target
	state         SessionState
	onEvent       func(BridgeEvent)
	onState       func(SessionState, string)
	onDetach      func(error)
	detachFired   bool
	fileChooserCh chan int
}

func NewSession(port int, bridgeJS string) *Session {
	return &Session{
		port:     port,
		bridgeJS: bridgeJS,
		state:    SessionDisconnected,
	}
}

func (s *Session) SetTargetIsolation(defaultURL string, claimedFn func() map[string]bool) {
	s.mu.Lock()
	s.defaultURL = defaultURL
	s.claimedTargetsFn = claimedFn
	s.mu.Unlock()
}

func (s *Session) TargetID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.target.ID
}

func (s *Session) OnEvent(fn func(BridgeEvent)) {
	s.mu.Lock()
	s.onEvent = fn
	s.mu.Unlock()
}

func (s *Session) OnStateChange(fn func(SessionState, string)) {
	s.mu.Lock()
	s.onState = fn
	s.mu.Unlock()
}

func (s *Session) OnDetach(fn func(error)) {
	s.mu.Lock()
	s.onDetach = fn
	s.mu.Unlock()
}

func (s *Session) State() SessionState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

func (s *Session) TargetURL() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.target.URL
}

func (s *Session) Navigate(ctx context.Context, targetURL string) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	if err := client.Call(ctx, "Page.navigate", map[string]string{"url": targetURL}, nil); err != nil {
		return err
	}
	s.mu.Lock()
	s.target.URL = targetURL
	s.mu.Unlock()
	return nil
}

func (s *Session) Done() <-chan struct{} {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return client.Done()
}

func FetchTargets(ctx context.Context, port int) ([]Target, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP /json/list 返回 HTTP %d", resp.StatusCode)
	}
	var targets []Target
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}
	return targets, nil
}

func SelectGeminiTarget(targets []Target) (*Target, SessionState) {
	return SelectGeminiTargetExcluding(targets, nil)
}

func SelectGeminiTargetExcluding(targets []Target, claimed map[string]bool) (*Target, SessionState) {
	var loginCandidate *Target
	for i := range targets {
		target := &targets[i]
		if target.Type != "page" || strings.TrimSpace(target.WebSocketDebuggerURL) == "" {
			continue
		}
		if len(claimed) > 0 && claimed[target.ID] {
			continue
		}
		if isGeminiPageURL(target.URL) {
			return target, SessionReady
		}
		if loginCandidate == nil && isGoogleAuthURL(target.URL) {
			loginCandidate = target
		}
	}
	if loginCandidate != nil {
		return loginCandidate, SessionNeedsLogin
	}
	return nil, SessionDisconnected
}

func selectTargetByID(targets []Target, targetID string) (*Target, SessionState) {
	if targetID == "" {
		return nil, SessionDisconnected
	}
	for i := range targets {
		target := &targets[i]
		if target.ID == targetID && target.Type == "page" && strings.TrimSpace(target.WebSocketDebuggerURL) != "" {
			if isGoogleAuthURL(target.URL) {
				return target, SessionNeedsLogin
			}
			return target, SessionReady
		}
	}
	return nil, SessionDisconnected
}

func (s *Session) Attach(ctx context.Context) (SessionState, error) {
	targets, err := FetchTargets(ctx, s.port)
	if err != nil {
		s.setState(SessionDisconnected, "")
		return SessionDisconnected, err
	}

	s.mu.RLock()
	pinnedID := s.target.ID
	defaultURL := s.defaultURL
	claimedFn := s.claimedTargetsFn
	s.mu.RUnlock()

	var claimed map[string]bool
	if claimedFn != nil {
		claimed = claimedFn()
	}

	var target *Target
	var state SessionState
	if pinnedID != "" {
		target, state = selectTargetByID(targets, pinnedID)
	}
	if target == nil {
		target, state = SelectGeminiTargetExcluding(targets, claimed)
	}
	if target == nil && len(claimed) > 0 && defaultURL != "" {
		newID, createErr := CreateTarget(ctx, s.port, defaultURL)
		if createErr == nil && newID != "" {
			if updated, fetchErr := FetchTargets(ctx, s.port); fetchErr == nil {
				target, state = selectTargetByID(updated, newID)
			}
		}
	}
	if target != nil {
		s.mu.Lock()
		s.target.ID = target.ID
		s.mu.Unlock()
	}
	if state == SessionNeedsLogin {
		s.setState(SessionNeedsLogin, target.URL)
		return SessionNeedsLogin, nil
	}
	if target == nil {
		s.setState(SessionDisconnected, "")
		return SessionDisconnected, errors.New("未发现 Gemini 页面 Target")
	}

	client, err := Dial(ctx, target.WebSocketDebuggerURL)
	if err != nil {
		s.setState(SessionDisconnected, "")
		return SessionDisconnected, err
	}

	s.mu.Lock()
	old := s.client
	s.client = client
	s.target = *target
	s.detachFired = false
	s.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	client.Subscribe("Runtime.bindingCalled", s.handleBindingCalled)
	client.Subscribe("Page.fileChooserOpened", s.handleFileChooserOpened)
	client.Subscribe("Inspector.detached", func(_ string, _ json.RawMessage) {
		s.notifyDetach(errors.New("CDP 调试器已分离"))
	})
	client.Subscribe("Inspector.targetCrashed", func(_ string, _ json.RawMessage) {
		s.notifyDetach(errors.New("Gemini 页面进程崩溃"))
	})
	client.Subscribe("Page.frameNavigated", s.handleFrameNavigated)

	go func() {
		<-client.Done()
		s.notifyDetach(client.Err())
	}()

	if err := s.initializePage(ctx, client); err != nil {
		_ = client.Close()
		s.setState(SessionDisconnected, "")
		return SessionDisconnected, err
	}

	s.setState(SessionReady, target.URL)
	return SessionReady, nil
}

func (s *Session) initializePage(ctx context.Context, client *Client) error {
	initCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := client.Call(initCtx, "Page.enable", nil, nil); err != nil {
		return err
	}
	if err := client.Call(initCtx, "Runtime.enable", nil, nil); err != nil {
		return err
	}
	_ = client.Call(initCtx, "DOM.enable", nil, nil)
	if err := client.Call(initCtx, "Emulation.setFocusEmulationEnabled", map[string]bool{"enabled": true}, nil); err != nil {
		return err
	}
	if err := client.Call(initCtx, "Runtime.addBinding", map[string]string{"name": BindingName}, nil); err != nil {
		return err
	}
	if s.bridgeJS != "" {
		if err := client.Call(initCtx, "Page.addScriptToEvaluateOnNewDocument", map[string]string{"source": s.bridgeJS}, nil); err != nil {
			return err
		}
		if err := client.Call(initCtx, "Runtime.evaluate", map[string]any{
			"expression":    s.bridgeJS,
			"returnByValue": true,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) InsertText(ctx context.Context, text string) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	return client.Call(ctx, "Input.insertText", map[string]string{"text": text}, nil)
}

func (s *Session) Click(ctx context.Context, x, y float64) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	for _, event := range []map[string]any{
		{"type": "mouseMoved", "x": x, "y": y},
		{"type": "mousePressed", "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1},
		{"type": "mouseReleased", "x": x, "y": y, "button": "left", "buttons": 0, "clickCount": 1},
	} {
		if err := client.Call(ctx, "Input.dispatchMouseEvent", event, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) PressEnter(ctx context.Context) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	steps := []map[string]any{
		{
			"type":                  "rawKeyDown",
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
			"nativeVirtualKeyCode":  13,
		},
		{
			"type":                  "char",
			"text":                  "\r",
			"unmodifiedText":        "\r",
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
			"nativeVirtualKeyCode":  13,
		},
		{
			"type":                  "keyUp",
			"key":                   "Enter",
			"code":                  "Enter",
			"windowsVirtualKeyCode": 13,
			"nativeVirtualKeyCode":  13,
		},
	}
	for _, payload := range steps {
		if err := client.Call(ctx, "Input.dispatchKeyEvent", payload, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) Evaluate(ctx context.Context, expression string, out any) error {
	return s.evaluate(ctx, expression, false, out)
}

func (s *Session) EvaluateWithUserGesture(ctx context.Context, expression string, out any) error {
	return s.evaluate(ctx, expression, true, out)
}

func (s *Session) evaluate(ctx context.Context, expression string, userGesture bool, out any) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	var evalResp struct {
		Result struct {
			Type        string          `json:"type"`
			Subtype     string          `json:"subtype"`
			Description string          `json:"description"`
			Value       json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	params := map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": true,
	}
	if userGesture {
		params["userGesture"] = true
	}
	err := client.Call(ctx, "Runtime.evaluate", params, &evalResp)
	if err != nil {
		return err
	}
	if evalResp.ExceptionDetails != nil {
		msg := evalResp.ExceptionDetails.Text
		if evalResp.ExceptionDetails.Exception != nil && evalResp.ExceptionDetails.Exception.Description != "" {
			msg = evalResp.ExceptionDetails.Exception.Description
		}
		return fmt.Errorf("页面脚本执行异常: %s", msg)
	}
	if out != nil && len(evalResp.Result.Value) > 0 {
		if err := json.Unmarshal(evalResp.Result.Value, out); err != nil {
			return fmt.Errorf("解析页面返回值: %w", err)
		}
	}
	return nil
}

func (s *Session) BringToFront(ctx context.Context) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	return client.Call(ctx, "Page.bringToFront", nil, nil)
}

func (s *Session) ClearSessionAndSignOut(ctx context.Context, logoutURL string) error {
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}
	_ = client.Call(ctx, "Network.clearBrowserCookies", nil, nil)
	for _, origin := range []string{"https://gemini.google.com", "https://accounts.google.com"} {
		_ = client.Call(ctx, "Storage.clearDataForOrigin", map[string]string{
			"origin":       origin,
			"storageTypes": "cookies,local_storage,session_storage,indexeddb",
		}, nil)
	}
	if logoutURL == "" {
		logoutURL = "https://accounts.google.com/Logout?continue=https://gemini.google.com/app"
	}
	if err := s.Navigate(ctx, logoutURL); err != nil {
		return err
	}
	s.setState(SessionNeedsLogin, logoutURL)
	return nil
}

func (s *Session) UploadFiles(ctx context.Context, files []string, triggerJS string) error {
	if len(files) == 0 {
		return errors.New("未提供要上传的文件")
	}
	client := s.currentClient()
	if client == nil {
		return ErrClientClosed
	}

	ch := make(chan int, 1)
	s.mu.Lock()
	s.fileChooserCh = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.fileChooserCh == ch {
			s.fileChooserCh = nil
		}
		s.mu.Unlock()
	}()

	_ = client.Call(ctx, "Page.setInterceptFileChooserDialog", map[string]bool{"enabled": true}, nil)
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = client.Call(cleanupCtx, "Page.setInterceptFileChooserDialog", map[string]bool{"enabled": false}, nil)
		cancel()
	}()

	if strings.TrimSpace(triggerJS) != "" {
		_ = s.EvaluateWithUserGesture(ctx, triggerJS, nil)
	}

	var backendNodeID int
	select {
	case id := <-ch:
		backendNodeID = id
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(3500 * time.Millisecond):
	}

	if backendNodeID > 0 {
		return client.Call(ctx, "DOM.setFileInputFiles", map[string]any{
			"backendNodeId": backendNodeID,
			"files":         files,
		}, nil)
	}

	// Fallback: locate an <input type="file"> directly when Gemini attaches one without opening a native file dialog.
	var docResp struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := client.Call(ctx, "DOM.getDocument", map[string]any{"depth": -1, "pierce": true}, &docResp); err != nil {
		return fmt.Errorf("未捕获文件选择器且获取 DOM 失败: %w", err)
	}
	var queryResp struct {
		NodeID int `json:"nodeId"`
	}
	if hasMediaFile(files) {
		_ = client.Call(ctx, "DOM.querySelector", map[string]any{
			"nodeId":   docResp.Root.NodeID,
			"selector": `input[type="file"][accept*="image"]`,
		}, &queryResp)
	}
	if queryResp.NodeID == 0 {
		if err := client.Call(ctx, "DOM.querySelector", map[string]any{
			"nodeId":   docResp.Root.NodeID,
			"selector": `input[type="file"]`,
		}, &queryResp); err != nil || queryResp.NodeID == 0 {
			return errors.New("未能定位 Gemini 文件上传控件，请确认页面已加载完成")
		}
	}
	if err := client.Call(ctx, "DOM.setFileInputFiles", map[string]any{
		"nodeId": queryResp.NodeID,
		"files":  files,
	}, nil); err != nil {
		return err
	}
	_ = s.Evaluate(ctx, `document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', keyCode: 27, bubbles: true }))`, nil)
	return nil
}

func hasMediaFile(files []string) bool {
	for _, f := range files {
		lower := strings.ToLower(strings.TrimSpace(f))
		for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg", ".avif", ".mp4", ".mov", ".webm"} {
			if strings.HasSuffix(lower, ext) {
				return true
			}
		}
	}
	return false
}

func (s *Session) handleFileChooserOpened(_ string, raw json.RawMessage) {
	var payload struct {
		BackendNodeID int `json:"backendNodeId"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.BackendNodeID <= 0 {
		return
	}
	s.mu.RLock()
	ch := s.fileChooserCh
	s.mu.RUnlock()
	if ch == nil {
		return
	}
	select {
	case ch <- payload.BackendNodeID:
	default:
	}
}

func (s *Session) Close() error {
	s.mu.Lock()
	s.detachFired = true
	client := s.client
	s.client = nil
	s.state = SessionDisconnected
	s.mu.Unlock()
	if client != nil {
		return client.Close()
	}
	return nil
}

func dialBrowserClient(ctx context.Context, port int) (*Client, error) {
	if port <= 0 {
		return nil, errors.New("无效的 CDP 调试端口")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/version", port), nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP /json/version 返回 HTTP %d", resp.StatusCode)
	}
	var ver struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ver); err != nil {
		return nil, err
	}
	if ver.WebSocketDebuggerURL == "" {
		return nil, errors.New("未获取浏览器级 WebSocket 调试地址")
	}
	return Dial(reqCtx, ver.WebSocketDebuggerURL)
}

type UsagePageInfo struct {
	Plan           string `json:"plan"`
	CurrentPercent int    `json:"currentPercent"`
	HasCurrent     bool   `json:"hasCurrent"`
	CurrentResetAt string `json:"currentResetAt"`
	WeeklyPercent  int    `json:"weeklyPercent"`
	HasWeekly      bool   `json:"hasWeekly"`
	WeeklyResetAt  string `json:"weeklyResetAt"`
	ExtraUsage     string `json:"extraUsage"`
	UpdatedText    string `json:"updatedText"`
	Notice         string `json:"notice"`
}

func (s *Session) FetchUsagePage(ctx context.Context) (UsagePageInfo, error) {
	if s.port <= 0 {
		return UsagePageInfo{}, errors.New("无效的 CDP 调试端口")
	}
	browserClient, err := dialBrowserClient(ctx, s.port)
	if err != nil {
		return UsagePageInfo{}, err
	}
	defer browserClient.Close()

	var created struct {
		TargetID string `json:"targetId"`
	}
	createCtx, cancelCreate := context.WithTimeout(ctx, 4*time.Second)
	err = browserClient.Call(createCtx, "Target.createTarget", map[string]any{
		"url":    "https://gemini.google.com/usage",
		"hidden": true,
	}, &created)
	cancelCreate()
	if err != nil || created.TargetID == "" {
		fallbackCtx, cancelFallback := context.WithTimeout(ctx, 4*time.Second)
		err = browserClient.Call(fallbackCtx, "Target.createTarget", map[string]any{
			"url":        "https://gemini.google.com/usage",
			"background": true,
			"focus":      false,
		}, &created)
		cancelFallback()
	}
	if err != nil || created.TargetID == "" {
		if err != nil {
			return UsagePageInfo{}, err
		}
		return UsagePageInfo{}, errors.New("未能创建后台用量页面标签")
	}
	defer func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 2*time.Second)
		_ = browserClient.Call(closeCtx, "Target.closeTarget", map[string]string{"targetId": created.TargetID}, nil)
		cancelClose()
	}()

	var wsURL string
	findDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(findDeadline) {
		targets, fetchErr := FetchTargets(ctx, s.port)
		if fetchErr == nil {
			for _, t := range targets {
				if t.ID == created.TargetID && strings.TrimSpace(t.WebSocketDebuggerURL) != "" {
					wsURL = t.WebSocketDebuggerURL
					break
				}
			}
			if wsURL != "" {
				break
			}
		}
		select {
		case <-ctx.Done():
			return UsagePageInfo{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	if wsURL == "" {
		return UsagePageInfo{}, errors.New("未能连接后台用量页面")
	}

	pageClient, err := Dial(ctx, wsURL)
	if err != nil {
		return UsagePageInfo{}, err
	}
	defer pageClient.Close()

	const extractExpr = `(() => {
		const root = document.querySelector('[data-usage-island-root]') || document.querySelector('main') || document.body;
		if (!root) return { ready: false };
		const clean = (s) => String(s || '').replace(/\s+/g, ' ').trim();
		const header = root.querySelector('header');
		const headerText = header ? (header.innerText || '') : '';
		let plan = '';
		if (/\bULTRA\b/i.test(headerText)) plan = 'Google AI Ultra';
		else if (/\bPRO\b/i.test(headerText)) plan = 'Google AI Pro';
		else if (/\bFREE\b|标准版/i.test(headerText)) plan = 'Gemini 标准版';

		const parseSection = (sel) => {
			const el = root.querySelector(sel);
			if (!el) return { found: false, percent: 0, resetAt: '' };
			const txt = String(el.innerText || el.textContent || '');
			const pctMatch = txt.match(/(\d{1,3})\s*%/);
			const resetMatch = txt.match(/(?:重置时间|Resets?(?:\s+at)?)\s*[:：]?\s*([^\r\n]+)/i);
			let percent = pctMatch ? Number.parseInt(pctMatch[1], 10) : 0;
			if (Number.isNaN(percent)) percent = 0;
			if (percent < 0) percent = 0;
			if (percent > 100) percent = 100;
			return {
				found: Boolean(pctMatch || resetMatch),
				percent,
				resetAt: resetMatch ? clean(resetMatch[1]) : '',
			};
		};

		const cur = parseSection('[data-testid="current-usage"]');
		const weekly = parseSection('[data-testid="weekly-usage"]');
		const updatedEl = root.querySelector('[data-testid="usage-updated"]');
		const updatedText = updatedEl ? clean(updatedEl.innerText || updatedEl.textContent) : '';
		const extraEl = root.querySelector('[data-testid="extra-usage-row"]');
		let extraUsage = '';
		if (extraEl) {
			extraUsage = clean(String(extraEl.innerText || '').replace(/(?:额外用量|Extra usage|arrow_forward_ios|chevron_right)/gi, ''));
		}
		const hasData = cur.found || weekly.found;
		return {
			ready: hasData,
			hasHeader: Boolean(header && headerText.trim()),
			plan,
			currentPercent: cur.percent,
			hasCurrent: cur.found,
			currentResetAt: cur.resetAt,
			weeklyPercent: weekly.percent,
			hasWeekly: weekly.found,
			weeklyResetAt: weekly.resetAt,
			extraUsage,
			updatedText,
		};
	})()`

	var lastInfo UsagePageInfo
	var gotHeader bool
	headerTime := time.Time{}
	deadline := time.Now().Add(7 * time.Second)
	for time.Now().Before(deadline) {
		var evalResp struct {
			Result struct {
				Value json.RawMessage `json:"value"`
			} `json:"result"`
		}
		evalCtx, cancelEval := context.WithTimeout(ctx, 2*time.Second)
		callErr := pageClient.Call(evalCtx, "Runtime.evaluate", map[string]any{
			"expression":    extractExpr,
			"returnByValue": true,
		}, &evalResp)
		cancelEval()
		if callErr == nil && len(evalResp.Result.Value) > 0 {
			var parsed struct {
				Ready          bool   `json:"ready"`
				HasHeader      bool   `json:"hasHeader"`
				Plan           string `json:"plan"`
				CurrentPercent int    `json:"currentPercent"`
				HasCurrent     bool   `json:"hasCurrent"`
				CurrentResetAt string `json:"currentResetAt"`
				WeeklyPercent  int    `json:"weeklyPercent"`
				HasWeekly      bool   `json:"hasWeekly"`
				WeeklyResetAt  string `json:"weeklyResetAt"`
				ExtraUsage     string `json:"extraUsage"`
				UpdatedText    string `json:"updatedText"`
			}
			if json.Unmarshal(evalResp.Result.Value, &parsed) == nil {
				lastInfo = UsagePageInfo{
					Plan:           parsed.Plan,
					CurrentPercent: parsed.CurrentPercent,
					HasCurrent:     parsed.HasCurrent,
					CurrentResetAt: parsed.CurrentResetAt,
					WeeklyPercent:  parsed.WeeklyPercent,
					HasWeekly:      parsed.HasWeekly,
					WeeklyResetAt:  parsed.WeeklyResetAt,
					ExtraUsage:     parsed.ExtraUsage,
					UpdatedText:    parsed.UpdatedText,
				}
				if parsed.Ready {
					return lastInfo, nil
				}
				if parsed.HasHeader && !gotHeader {
					gotHeader = true
					headerTime = time.Now()
				}
				if gotHeader && parsed.Plan != "" && time.Since(headerTime) > 2500*time.Millisecond {
					return lastInfo, nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return UsagePageInfo{}, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if lastInfo.Plan != "" || lastInfo.HasCurrent || lastInfo.HasWeekly {
		return lastInfo, nil
	}
	return UsagePageInfo{}, errors.New("未能从 Gemini 用量限额页面读取到额度数据")
}

func CreateTarget(ctx context.Context, port int, targetURL string) (string, error) {
	browserClient, err := dialBrowserClient(ctx, port)
	if err != nil {
		return "", err
	}
	defer browserClient.Close()

	var result struct {
		TargetID string `json:"targetId"`
	}
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := browserClient.Call(callCtx, "Target.createTarget", map[string]any{
		"url":        targetURL,
		"newWindow":  true,
		"background": true,
		"focus":      false,
	}, &result); err != nil {
		return "", err
	}
	return result.TargetID, nil
}

func (s *Session) CloseTarget(ctx context.Context) error {
	targetID := s.TargetID()
	err := s.Close()
	if targetID != "" && s.port > 0 {
		if browserClient, dialErr := dialBrowserClient(ctx, s.port); dialErr == nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			closeErr := browserClient.Call(callCtx, "Target.closeTarget", map[string]string{"targetId": targetID}, nil)
			cancel()
			_ = browserClient.Close()
			if closeErr != nil {
				return closeErr
			}
		}
	}
	return err
}

func (s *Session) CloseBrowser(ctx context.Context) error {
	client := s.currentClient()
	if client != nil {
		closeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := client.Call(closeCtx, "Browser.close", nil, nil)
		cancel()
		_ = s.Close()
		return err
	}
	// Fallback: dial browser-level /json/version WebSocket if page session was not attached.
	if s.port > 0 {
		if browserClient, err := dialBrowserClient(ctx, s.port); err == nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			callErr := browserClient.Call(callCtx, "Browser.close", nil, nil)
			cancel()
			_ = browserClient.Close()
			_ = s.Close()
			return callErr
		}
	}
	return s.Close()
}

func (s *Session) currentClient() *Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.client
}

func (s *Session) setState(state SessionState, pageURL string) {
	s.mu.Lock()
	s.state = state
	if pageURL != "" {
		s.target.URL = pageURL
	}
	fn := s.onState
	s.mu.Unlock()
	if fn != nil {
		fn(state, pageURL)
	}
}

func (s *Session) notifyDetach(err error) {
	s.mu.Lock()
	if s.detachFired {
		s.mu.Unlock()
		return
	}
	s.detachFired = true
	s.client = nil
	s.state = SessionDisconnected
	fn := s.onDetach
	s.mu.Unlock()
	if fn != nil {
		fn(err)
	}
}

func (s *Session) handleBindingCalled(_ string, raw json.RawMessage) {
	var binding struct {
		Name    string `json:"name"`
		Payload string `json:"payload"`
	}
	if err := json.Unmarshal(raw, &binding); err != nil || binding.Name != BindingName {
		return
	}
	var event BridgeEvent
	if err := json.Unmarshal([]byte(binding.Payload), &event); err != nil {
		return
	}
	s.mu.RLock()
	fn := s.onEvent
	s.mu.RUnlock()
	if fn != nil {
		fn(event)
	}
}

func (s *Session) handleFrameNavigated(_ string, raw json.RawMessage) {
	var payload struct {
		Frame struct {
			ParentID string `json:"parentId"`
			URL      string `json:"url"`
		} `json:"frame"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Frame.ParentID != "" {
		return
	}
	if isGoogleAuthURL(payload.Frame.URL) {
		s.setState(SessionNeedsLogin, payload.Frame.URL)
	} else if isGeminiPageURL(payload.Frame.URL) {
		s.setState(SessionReady, payload.Frame.URL)
	}
}

func isGeminiPageURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "gemini.google.com")
}

func isGoogleAuthURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "accounts.google.com" ||
		host == "accounts.youtube.com" ||
		host == "myaccount.google.com" ||
		host == "gds.google.com" ||
		host == "consent.google.com"
}
