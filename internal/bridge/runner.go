package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"webegg-next/internal/cdp"
	"webegg-next/internal/chat"
	"webegg-next/internal/config"
	"webegg-next/internal/host"
)

type ToolCallOutcome struct {
	OK     bool           `json:"ok"`
	Result any            `json:"result,omitempty"`
	Error  *ToolCallError `json:"error,omitempty"`
}

type ToolCallError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	ApprovalID string `json:"approvalId,omitempty"`
	Tool       string `json:"tool,omitempty"`
}

type MCPExecutor interface {
	ListTools(ctx context.Context) ([]ToolDefinition, error)
	CallTool(ctx context.Context, name string, arguments map[string]any) (ToolCallOutcome, error)
}

type ApprovalChecker interface {
	Status(id string) string
}

type HostController struct {
	bridge    *Bridge
	hostMgr   *host.Manager
	cfgStore  *config.Store
	executor  MCPExecutor
	approvals ApprovalChecker
	onTool    func(toolName string)

	mu             sync.Mutex
	opMu           sync.Mutex
	attachMu       sync.Mutex
	session        *cdp.Session
	cancelRun      context.CancelFunc
	activeMu       sync.Mutex
	activeConvID   string
	activeCancel   context.CancelFunc
	wakeCh         chan struct{}
	turnCh         chan cdp.BridgeEvent
	metaSyncing    atomic.Bool
}

func (b *Bridge) AttachHost(
	hostMgr *host.Manager,
	cfgStore *config.Store,
	executor MCPExecutor,
	approvals ApprovalChecker,
	onTool func(toolName string),
) *HostController {
	hc := &HostController{
		bridge:    b,
		hostMgr:   hostMgr,
		cfgStore:  cfgStore,
		executor:  executor,
		approvals: approvals,
		onTool:    onTool,
		wakeCh:    make(chan struct{}, 1),
		turnCh:    make(chan cdp.BridgeEvent, 256),
	}
	b.mu.Lock()
	b.hostCtrl = hc
	b.mu.Unlock()
	return hc
}

func (hc *HostController) Start(ctx context.Context) {
	runCtx, cancel := context.WithCancel(ctx)
	hc.mu.Lock()
	hc.cancelRun = cancel
	hc.mu.Unlock()

	go hc.workerLoop(runCtx)
}

func (hc *HostController) Stop() {
	hc.mu.Lock()
	cancel := hc.cancelRun
	session := hc.session
	hc.cancelRun = nil
	hc.session = nil
	hc.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if session != nil {
		_ = session.Close()
	}
}

func (hc *HostController) ShutdownHost(ctx context.Context) error {
	hc.mu.Lock()
	cancel := hc.cancelRun
	session := hc.session
	hc.cancelRun = nil
	hc.session = nil
	hc.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if hc.hostMgr == nil {
		if session != nil {
			return session.Close()
		}
		return nil
	}

	status := hc.hostMgr.Status()
	closeTarget := func(targetCtx context.Context) error {
		if session != nil {
			return session.CloseTarget(targetCtx)
		}
		return nil
	}
	closeBrowser := func(closeCtx context.Context) error {
		if session != nil {
			return session.CloseBrowser(closeCtx)
		}
		if status.Port > 0 {
			return cdp.NewSession(status.Port, "").CloseBrowser(closeCtx)
		}
		return nil
	}
	return hc.hostMgr.CloseHost(ctx, closeTarget, closeBrowser)
}

func (hc *HostController) Wake() {
	select {
	case hc.wakeCh <- struct{}{}:
	default:
	}
}

func (hc *HostController) Launch(ctx context.Context) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	if cur := hc.currentSession(); cur != nil && cur.State() == cdp.SessionReady {
		if port := hc.hostMgr.Status().Port; port > 0 && host.ProbeCDP(ctx, port) {
			return hc.hostMgr.Status(), nil
		}
	}

	state, err := hc.hostMgr.EnsureRunning(ctx)
	if err != nil {
		return hc.hostMgr.Status(), err
	}
	return hc.attachPort(ctx, state.Port)
}

func (hc *HostController) Reconnect(ctx context.Context) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	if saved, ok := hc.hostMgr.TryAttachExisting(ctx); ok {
		return hc.attachPort(ctx, saved.Port)
	}
	state, err := hc.hostMgr.EnsureRunning(ctx)
	if err != nil {
		return hc.hostMgr.Status(), err
	}
	return hc.attachPort(ctx, state.Port)
}

func (hc *HostController) attachPort(ctx context.Context, port int) (host.Status, error) {
	hc.attachMu.Lock()
	defer hc.attachMu.Unlock()

	session := cdp.NewSession(port, ScriptSource())
	session.SetTargetIsolation(host.GeminiAppURL, hc.hostMgr.ClaimedTargetIDs)
	session.OnEvent(func(ev cdp.BridgeEvent) {
		if hc.currentSession() != session {
			return
		}
		if ev.Type == "state" {
			hc.hostMgr.SetMetadata(ev.AccountEmail, ev.CurrentModel, nil)
			if ev.Plan != "" || ev.QuotaStatus != "" || ev.QuotaNotice != "" {
				hc.hostMgr.SetQuota(host.QuotaInfo{
					Plan:      ev.Plan,
					Status:    ev.QuotaStatus,
					Notice:    ev.QuotaNotice,
					ResetAt:   ev.QuotaResetAt,
					CheckedAt: time.Now().UTC().Format(time.RFC3339),
				})
			}
			if hc.cfgStore != nil && (ev.AccountEmail != "" || ev.Plan != "") {
				_ = hc.cfgStore.UpdateProfileMeta(hc.hostMgr.Status().ProfileID, ev.AccountEmail, ev.Plan)
			}
			switch ev.State {
			case "login":
				hc.hostMgr.SetState(host.StateNeedsLogin, "", ev.URL)
				go func() { _ = hc.hostMgr.FocusWindow() }()
			case "ready":
				hc.hostMgr.SetState(host.StateReady, "", ev.URL)
				if len(hc.hostMgr.Status().Models) == 0 {
					go hc.syncMetadataAsync(session)
				}
				hc.maybeAutoHide()
			}
			return
		}
		hc.pushTurnEvent(ev)
	})
	session.OnStateChange(func(state cdp.SessionState, pageURL string) {
		if hc.currentSession() != session {
			return
		}
		switch state {
		case cdp.SessionNeedsLogin:
			hc.hostMgr.SetState(host.StateNeedsLogin, "", pageURL)
			go func() { _ = hc.hostMgr.FocusWindow() }()
		case cdp.SessionReady:
			hc.hostMgr.SetState(host.StateReady, "", pageURL)
			hc.maybeAutoHide()
		case cdp.SessionDisconnected:
			hc.hostMgr.SetState(host.StateStopped, "", pageURL)
		}
	})
	session.OnDetach(func(err error) {
		hc.mu.Lock()
		if hc.session != session {
			hc.mu.Unlock()
			return
		}
		hc.session = nil
		running := hc.cancelRun != nil
		hc.mu.Unlock()

		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		hc.hostMgr.SetState(host.StateStopped, errMsg, "")
		if running {
			go hc.waitAndReattach(port)
		}
	})

	hc.mu.Lock()
	old := hc.session
	hc.session = session
	hc.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}

	sessState, err := session.Attach(ctx)
	if err != nil {
		hc.mu.Lock()
		if hc.session == session {
			hc.session = nil
		}
		hc.mu.Unlock()
		_ = session.Close()
		hc.hostMgr.SetState(host.StateError, err.Error(), "")
		return hc.hostMgr.Status(), err
	}
	if sessState == cdp.SessionNeedsLogin {
		_ = hc.hostMgr.RegisterInstance(session.TargetID())
		hc.hostMgr.SetState(host.StateNeedsLogin, "", session.TargetURL())
		go func() { _ = hc.hostMgr.FocusWindow() }()
		go hc.waitForLoginCompletion(port, session)
		return hc.hostMgr.Status(), nil
	}

	_ = hc.hostMgr.RegisterInstance(session.TargetID())
	hc.hostMgr.SetState(host.StateReady, "", session.TargetURL())
	go hc.syncMetadataAsync(session)
	hc.maybeAutoHide()
	hc.Wake()
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) maybeAutoHide() {
	if hc.cfgStore == nil || !hc.cfgStore.AutoHideHost() {
		return
	}
	if hc.hostMgr.Status().Hidden {
		return
	}
	go func() {
		// Allow initial model/account metadata sync to finish before hiding the host window.
		deadline := time.Now().Add(1800 * time.Millisecond)
		for time.Now().Before(deadline) {
			if len(hc.hostMgr.Status().Models) > 0 && !hc.metaSyncing.Load() {
				break
			}
			time.Sleep(180 * time.Millisecond)
		}
		if hc.cfgStore != nil && hc.cfgStore.AutoHideHost() && hc.hostMgr.Status().State == host.StateReady {
			_ = hc.hostMgr.HideWindow()
		}
	}()
}

func (hc *HostController) syncMetadataAsync(session *cdp.Session) {
	if !hc.metaSyncing.CompareAndSwap(false, true) {
		return
	}
	defer hc.metaSyncing.Store(false)

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	for attempt := 0; attempt < 4; attempt++ {
		if hc.currentSession() != session || ctx.Err() != nil {
			return
		}
		var meta struct {
			URL          string               `json:"url"`
			AccountEmail string               `json:"accountEmail"`
			CurrentModel string               `json:"currentModel"`
			Plan         string               `json:"plan"`
			QuotaStatus  string               `json:"quotaStatus"`
			QuotaNotice  string               `json:"quotaNotice"`
			QuotaResetAt string               `json:"quotaResetAt"`
			Attachments  []string             `json:"attachments"`
			WebTools     []host.WebToolOption `json:"webTools"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta); err == nil {
			hc.hostMgr.SetMetadata(meta.AccountEmail, meta.CurrentModel, nil)
			hc.hostMgr.SetAttachments(meta.Attachments)
			hc.hostMgr.SetWebTools(meta.WebTools)
			if meta.Plan != "" || meta.QuotaStatus != "" || meta.QuotaNotice != "" {
				hc.hostMgr.SetQuota(host.QuotaInfo{
					Plan:      meta.Plan,
					Status:    meta.QuotaStatus,
					Notice:    meta.QuotaNotice,
					ResetAt:   meta.QuotaResetAt,
					CheckedAt: time.Now().UTC().Format(time.RFC3339),
				})
			}
			if hc.cfgStore != nil && (meta.AccountEmail != "" || meta.Plan != "") {
				_ = hc.cfgStore.UpdateProfileMeta(hc.hostMgr.Status().ProfileID, meta.AccountEmail, meta.Plan)
			}
		}
		var modelResp struct {
			OK           bool               `json:"ok"`
			CurrentModel string             `json:"currentModel"`
			Models       []host.ModelOption `json:"models"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listModels() : {ok:false}`, &modelResp); err == nil && len(modelResp.Models) > 0 {
			hc.hostMgr.SetMetadata("", modelResp.CurrentModel, modelResp.Models)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(850 * time.Millisecond):
		}
	}
}

func (hc *HostController) RefreshMetadata(ctx context.Context) (host.Status, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪")
	}
	var meta struct {
		URL          string               `json:"url"`
		AccountEmail string               `json:"accountEmail"`
		CurrentModel string               `json:"currentModel"`
		Plan         string               `json:"plan"`
		QuotaStatus  string               `json:"quotaStatus"`
		QuotaNotice  string               `json:"quotaNotice"`
		QuotaResetAt string               `json:"quotaResetAt"`
		Attachments  []string             `json:"attachments"`
		WebTools     []host.WebToolOption `json:"webTools"`
	}
	_ = session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta)
	var modelResp struct {
		OK           bool               `json:"ok"`
		CurrentModel string             `json:"currentModel"`
		Models       []host.ModelOption `json:"models"`
		Error        string             `json:"error"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listModels() : {ok:false, error:"bridge 未注入"}`, &modelResp); err != nil {
		return hc.hostMgr.Status(), err
	}
	var models []host.ModelOption
	if len(modelResp.Models) > 0 {
		models = modelResp.Models
	}
	currentModel := modelResp.CurrentModel
	if currentModel == "" {
		currentModel = meta.CurrentModel
	}
	hc.hostMgr.SetMetadata(meta.AccountEmail, currentModel, models)
	hc.hostMgr.SetAttachments(meta.Attachments)
	hc.hostMgr.SetWebTools(meta.WebTools)
	if meta.Plan != "" || meta.QuotaStatus != "" || meta.QuotaNotice != "" {
		hc.hostMgr.SetQuota(host.QuotaInfo{
			Plan:      meta.Plan,
			Status:    meta.QuotaStatus,
			Notice:    meta.QuotaNotice,
			ResetAt:   meta.QuotaResetAt,
			CheckedAt: time.Now().UTC().Format(time.RFC3339),
		})
	}
	if hc.cfgStore != nil && (meta.AccountEmail != "" || meta.Plan != "") {
		_ = hc.cfgStore.UpdateProfileMeta(hc.hostMgr.Status().ProfileID, meta.AccountEmail, meta.Plan)
	}
	if len(modelResp.Models) == 0 && modelResp.Error != "" {
		return hc.hostMgr.Status(), errors.New(modelResp.Error)
	}
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) UploadFiles(ctx context.Context, filePaths []string, preferCodeImport bool) ([]string, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return nil, errors.New("Gemini 宿主未就绪，请先连接窗口")
	}
	var cleaned []string
	for _, p := range filePaths {
		p = strings.TrimSpace(p)
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return nil, errors.New("未选择任何有效文件")
	}
	triggerJS := fmt.Sprintf(`globalThis.__webeggBridge && globalThis.__webeggBridge.triggerUpload(%t)`, preferCodeImport)
	if err := session.UploadFiles(ctx, cleaned, triggerJS); err != nil {
		return nil, err
	}

	// Poll briefly for Gemini attachment preview chips to appear in DOM.
	var names []string
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		var listRes struct {
			Files []string `json:"files"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listAttachments() : {files:[]}`, &listRes); err == nil && len(listRes.Files) > 0 {
			names = listRes.Files
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(220 * time.Millisecond):
		}
	}
	if len(names) == 0 {
		for _, p := range cleaned {
			names = append(names, filepath.Base(p))
		}
	}
	hc.hostMgr.SetAttachments(names)
	return names, nil
}

func (hc *HostController) ImportCodeFolder(ctx context.Context, folderPath string) ([]string, error) {
	files, err := collectCodeImportFiles(folderPath, 40, 1<<20)
	if err != nil {
		return nil, err
	}
	return hc.UploadFiles(ctx, files, true)
}

func collectCodeImportFiles(root string, maxFiles int, maxBytes int64) ([]string, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("所选路径不是代码目录")
	}
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "dist": true, "build": true,
		"bin": true, "out": true, "vendor": true, ".next": true, "__pycache__": true,
	}
	var collected []string
	errStop := errors.New("limit_reached")
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.Size() == 0 || fi.Size() > maxBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil || strings.IndexByte(string(data), 0) >= 0 || !utf8.Valid(data) {
			return nil
		}
		collected = append(collected, path)
		if len(collected) >= maxFiles {
			return errStop
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStop) {
		return nil, walkErr
	}
	if len(collected) == 0 {
		return nil, errors.New("未在所选目录中找到可导入的文本源码文件")
	}
	return collected, nil
}

func (hc *HostController) ClearAttachments(ctx context.Context) error {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		hc.hostMgr.SetAttachments(nil)
		return nil
	}
	_ = session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.clearAttachments() : {ok:true}`, nil)
	hc.hostMgr.SetAttachments(nil)
	return nil
}

func (hc *HostController) ToggleWebTool(ctx context.Context, name string) (host.Status, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪")
	}
	encoded, _ := json.Marshal(name)
	var resp struct {
		OK    bool                 `json:"ok"`
		Error string               `json:"error"`
		Tools []host.WebToolOption `json:"tools"`
	}
	if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge ? globalThis.__webeggBridge.toggleWebTool(%s) : {ok:false, error:"bridge 未注入"}`, string(encoded)), &resp); err != nil {
		return hc.hostMgr.Status(), err
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "切换 Gemini 网页工具失败"
		}
		return hc.hostMgr.Status(), errors.New(resp.Error)
	}
	hc.hostMgr.SetWebTools(resp.Tools)
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) QueryQuota(ctx context.Context) (host.QuotaInfo, error) {
	status, err := hc.RefreshMetadata(ctx)
	if err != nil {
		return status.Quota, err
	}
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return status.Quota, nil
	}
	var q struct {
		Plan    string `json:"plan"`
		Status  string `json:"status"`
		Notice  string `json:"notice"`
		ResetAt string `json:"resetAt"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.detectQuotaAndPlan() : {}`, &q); err == nil {
		info := host.QuotaInfo{
			Plan:      q.Plan,
			Status:    q.Status,
			Notice:    q.Notice,
			ResetAt:   q.ResetAt,
			CheckedAt: time.Now().UTC().Format(time.RFC3339),
		}
		if info.Status == "" {
			info.Status = "ok"
		}
		hc.hostMgr.SetQuota(info)
		if hc.cfgStore != nil && info.Plan != "" {
			_ = hc.cfgStore.UpdateProfileMeta(hc.hostMgr.Status().ProfileID, "", info.Plan)
		}
		return hc.hostMgr.Status().Quota, nil
	}
	return hc.hostMgr.Status().Quota, nil
}

func (hc *HostController) SignOut(ctx context.Context) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	session := hc.currentSession()
	if session == nil {
		return hc.hostMgr.Status(), errors.New("当前没有连接的 Gemini 窗口")
	}
	if err := session.ClearSessionAndSignOut(ctx, "https://accounts.google.com/Logout?continue=https://gemini.google.com/app"); err != nil {
		return hc.hostMgr.Status(), err
	}
	hc.hostMgr.ClearAccountMetadata()
	hc.hostMgr.SetState(host.StateNeedsLogin, "", "https://accounts.google.com")
	_ = hc.hostMgr.FocusWindow()
	go hc.waitForLoginCompletion(hc.hostMgr.Status().Port, session)
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) SwitchProfile(ctx context.Context, profileID string) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	if profileID == "" {
		profileID = config.DefaultProfileID
	}
	profileDir, statePath, err := host.ProfilePaths(profileID)
	if err != nil {
		return hc.hostMgr.Status(), err
	}
	if hc.cfgStore != nil {
		if err := hc.cfgStore.SetActiveProfile(profileID); err != nil {
			return hc.hostMgr.Status(), err
		}
	}

	// Detach cleanly from the previous profile's CDP target without terminating its Chrome process.
	hc.mu.Lock()
	old := hc.session
	hc.session = nil
	hc.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	_ = hc.hostMgr.UnregisterInstance()
	hc.hostMgr.SwitchProfilePaths(profileID, profileDir, statePath)

	state, err := hc.hostMgr.EnsureRunning(ctx)
	if err != nil {
		return hc.hostMgr.Status(), err
	}
	return hc.attachPort(ctx, state.Port)
}

func (hc *HostController) SwitchModel(ctx context.Context, modelName string) (host.Status, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪，请先启动并连接窗口")
	}
	encoded, _ := json.Marshal(modelName)
	var resp struct {
		OK           bool               `json:"ok"`
		CurrentModel string             `json:"currentModel"`
		Models       []host.ModelOption `json:"models"`
		Error        string             `json:"error"`
	}
	if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge ? globalThis.__webeggBridge.switchModel(%s) : {ok:false, error:"bridge 未注入"}`, string(encoded)), &resp); err != nil {
		return hc.hostMgr.Status(), err
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "切换模型失败"
		}
		return hc.hostMgr.Status(), errors.New(resp.Error)
	}
	var models []host.ModelOption
	if len(resp.Models) > 0 {
		models = resp.Models
	}
	hc.hostMgr.SetMetadata("", resp.CurrentModel, models)
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) CancelConversation(conversationID string) error {
	hc.activeMu.Lock()
	isActive := hc.activeConvID == conversationID && hc.activeCancel != nil
	cancel := hc.activeCancel
	hc.activeMu.Unlock()

	if isActive && cancel != nil {
		cancel()
	}
	if session := hc.currentSession(); session != nil && isActive {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 2*time.Second)
		_ = session.Evaluate(stopCtx, `globalThis.__webeggBridge && globalThis.__webeggBridge.stopGeneration()`, nil)
		cancelStop()
	}
	hc.bridge.CancelConversation(conversationID)
	if hc.bridge.store != nil {
		_ = hc.bridge.store.CancelActive(conversationID)
		hc.bridge.emitUpdate(conversationID)
	}
	return nil
}

func (hc *HostController) waitForLoginCompletion(port int, session *cdp.Session) {
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()

	for {
		<-ticker.C
		hc.mu.Lock()
		current := hc.session
		running := hc.cancelRun != nil
		hc.mu.Unlock()
		if !running || current != session {
			return
		}
		if hc.hostMgr.Status().State != host.StateNeedsLogin {
			return
		}
		ctx, cancelProbe := context.WithTimeout(context.Background(), 3*time.Second)
		state, err := session.Attach(ctx)
		cancelProbe()
		if err != nil {
			if !host.ProbeCDP(context.Background(), port) {
				hc.mu.Lock()
				if hc.session == session {
					hc.session = nil
				}
				hc.mu.Unlock()
				_ = session.Close()
				hc.hostMgr.SetState(host.StateStopped, "Gemini 浏览器窗口已关闭", "")
				return
			}
			continue
		}
		if state == cdp.SessionReady {
			hc.hostMgr.SetState(host.StateReady, "", session.TargetURL())
			go hc.syncMetadataAsync(session)
			hc.maybeAutoHide()
			hc.Wake()
			return
		}
	}
}

func (hc *HostController) waitAndReattach(port int) {
	time.Sleep(600 * time.Millisecond)
	for range 3 {
		hc.mu.Lock()
		running := hc.cancelRun != nil
		existing := hc.session
		hc.mu.Unlock()
		if !running || existing != nil {
			return
		}
		if !host.ProbeCDP(context.Background(), port) {
			// Browser window was closed; stay cleanly stopped without flapping.
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, err := hc.attachPort(ctx, port)
		cancel()
		if err == nil {
			return
		}
		time.Sleep(1000 * time.Millisecond)
	}
}

func (hc *HostController) currentSession() *cdp.Session {
	hc.mu.Lock()
	defer hc.mu.Unlock()
	return hc.session
}

func (hc *HostController) workerLoop(ctx context.Context) {
	ticker := time.NewTicker(800 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-hc.wakeCh:
		case <-ticker.C:
		}

		session := hc.currentSession()
		if session == nil || session.State() != cdp.SessionReady {
			continue
		}

		cmd := hc.bridge.Next("gemini", "")
		if cmd == nil {
			continue
		}

		hc.executeCommand(ctx, session, cmd)
	}
}

func (hc *HostController) executeCommand(parentCtx context.Context, session *cdp.Session, cmd *Command) {
	ctx, cancelCmd := context.WithCancel(parentCtx)
	hc.activeMu.Lock()
	hc.activeConvID = cmd.ConversationID
	hc.activeCancel = cancelCmd
	hc.activeMu.Unlock()
	defer func() {
		cancelCmd()
		hc.activeMu.Lock()
		if hc.activeConvID == cmd.ConversationID {
			hc.activeConvID = ""
			hc.activeCancel = nil
		}
		hc.activeMu.Unlock()
	}()

	fail := func(err error) {
		if errors.Is(err, context.Canceled) {
			return
		}
		msg := "网页对话失败"
		if err != nil {
			msg = err.Error()
		}
		_ = hc.bridge.HandleEvent(Event{
			Type:      "error",
			CommandID: cmd.ID,
			Message:   msg,
		})
	}

	if err := hc.bridge.HandleEvent(Event{Type: "ack", CommandID: cmd.ID}); err != nil {
		return
	}

	status := hc.hostMgr.Status()
	if hc.bridge.store != nil {
		_ = hc.bridge.store.SetAssistantMeta(cmd.ConversationID, status.CurrentModel, status.AccountEmail)
		hc.bridge.emitUpdate(cmd.ConversationID)
	}

	resumedMappedChat := false
	if cmd.GeminiURL != "" {
		targetNorm := normalizeGeminiURL(cmd.GeminiURL)
		var meta struct {
			URL string `json:"url"`
		}
		_ = session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta)
		if normalizeGeminiURL(meta.URL) == targetNorm {
			resumedMappedChat = true
		} else if err := session.Navigate(ctx, cmd.GeminiURL); err == nil {
			if hc.waitForRouteReady(ctx, session, targetNorm, 8*time.Second) {
				// Allow existing Gemini turns to finish hydrating before capturing baseline.
				select {
				case <-ctx.Done():
					return
				case <-time.After(450 * time.Millisecond):
				}
				resumedMappedChat = true
			}
		}
	}

	if !resumedMappedChat && cmd.NewSession {
		var newChatRes struct {
			OK        bool `json:"ok"`
			Clicked   bool `json:"clicked"`
			IsRootApp bool `json:"isRootApp"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.startNewChat() : {ok:false}`, &newChatRes); err != nil {
			fail(err)
			return
		}
		if !newChatRes.OK && !newChatRes.IsRootApp {
			if err := session.Navigate(ctx, host.GeminiAppURL); err != nil || !hc.waitForRouteReady(ctx, session, host.GeminiAppURL, 8*time.Second) {
				fail(errors.New("无法在 Gemini 窗口中打开新空白对话，请检查页面状态"))
				return
			}
		} else if newChatRes.Clicked {
			if !hc.waitForBridgeReady(ctx, session, 5*time.Second) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(900 * time.Millisecond):
				}
			}
		}
	}

	var sections []string
	needProtocol := cmd.Initialize || cmd.NewSession || !resumedMappedChat
	if needProtocol {
		tools, err := hc.executor.ListTools(ctx)
		if err != nil {
			fail(fmt.Errorf("同步 MCP 工具协议失败: %w", err))
			return
		}
		sections = append(sections, BuildPrompt(tools))
	}
	if !resumedMappedChat && cmd.History != "" {
		sections = append(sections, "【本地会话历史】\n"+cmd.History)
	}
	if cmd.Prompt != "" {
		sections = append(sections, "【用户任务】\n"+cmd.Prompt)
	} else {
		sections = append(sections, "【初始化任务】\n先调用 webegg_project_list 确认项目环境；只有一个项目时继续调用 webegg_directory_list 查看根目录。完成后以 [WebEgg:DONE] 简短汇报环境，等待用户新的任务，不要自行修改项目。")
	}

	if hc.bridge.store != nil {
		if att := hc.hostMgr.Status().Attachments; len(att) > 0 {
			_ = hc.bridge.store.SetLatestUserAttachments(cmd.ConversationID, att)
		}
	}

	outbound := strings.Join(sections, "\n\n")
	toolIndex := 0
	autoContinues := 0
	const maxAutoContinues = 50
	toolCallLimit := 0
	if hc.cfgStore != nil {
		toolCallLimit = hc.cfgStore.ToolCallLimit()
	}
	prevNormReply := ""

	for turn := 1; ; turn++ {
		turnID := fmt.Sprintf("%s_t%d", cmd.ID, turn)
		clickLabel := ""
		if turn == 1 {
			clickLabel = cmd.ClickOptionLabel
		}
		res, err := hc.runSingleTurn(ctx, session, cmd.ID, turnID, outbound, clickLabel)
		if err != nil {
			fail(err)
			return
		}
		if turn == 1 {
			hc.hostMgr.SetAttachments(nil)
		}

		currentStatus := hc.hostMgr.Status()
		if hc.bridge.store != nil {
			if strings.Contains(res.pageURL, "gemini.google.com/app/") {
				_ = hc.bridge.store.SetGeminiSession(cmd.ConversationID, res.pageURL, currentStatus.CurrentModel)
			} else if currentStatus.CurrentModel != "" {
				_ = hc.bridge.store.SetGeminiSession(cmd.ConversationID, "", currentStatus.CurrentModel)
			}
			_ = hc.bridge.store.SetAssistantMeta(cmd.ConversationID, currentStatus.CurrentModel, currentStatus.AccountEmail)
		}

		if IsQuotaLimited(res.text) {
			hc.hostMgr.SetQuota(host.QuotaInfo{
				Status:    "limited",
				Notice:    "检测到 Gemini 额度或频率上限提示",
				CheckedAt: time.Now().UTC().Format(time.RFC3339),
			})
		}

		if call := ExtractToolCall(res.text); call != nil && !call.Invalid {
			if toolCallLimit > 0 && toolIndex >= toolCallLimit {
				fail(fmt.Errorf("本次任务已达到桌面端设置的 %d 次工具调用上限", toolCallLimit))
				return
			}
			prevNormReply = ""
			toolIndex++
			callID := fmt.Sprintf("tool_%s_%d", cmd.ID, toolIndex)
			_ = hc.bridge.HandleEvent(Event{
				Type:      "tool.started",
				CommandID: cmd.ID,
				CallID:    callID,
				Tool:      call.Tool,
				Arguments: call.Arguments,
			})

			outcome, err := hc.invokeToolWithApproval(ctx, call.Tool, call.Arguments)
			if err != nil {
				outcome = ToolCallOutcome{
					OK:    false,
					Error: &ToolCallError{Code: "TOOL_ERROR", Message: err.Error()},
				}
			}
			if hc.onTool != nil {
				hc.onTool(call.Tool)
			}
			_ = hc.bridge.HandleEvent(Event{
				Type:      "tool.finished",
				CommandID: cmd.ID,
				CallID:    callID,
				Result:    outcome,
			})

			feedbackPayload, _ := json.Marshal(map[string]any{
				"tool":   call.Tool,
				"ok":     outcome.OK,
				"result": outcome.Result,
				"error":  outcome.Error,
			})
			outbound = "【WebEgg 工具结果】\n" + string(feedbackPayload)
			continue
		}

		completed := HasCompletionMarker(res.text)
		normCur := normalizeReplyDedup(res.text)
		breakForChoicesOrLoop := shouldBreakAutoContinue(res.text, res.options, autoContinues, toolIndex, prevNormReply)
		if !breakForChoicesOrLoop && !IsQuotaLimited(res.text) && NeedsContinuation(res.text, toolIndex, cmd.Prompt) && autoContinues < maxAutoContinues {
			prevNormReply = normCur
			autoContinues++
			reason := "任务尚未达到完成标准"
			if completed && reDepthTask.MatchString(cmd.Prompt) && toolIndex < 2 {
				reason = "复杂任务只完成了一次工具调用"
			}
			outbound = fmt.Sprintf("【WebEgg 自动续行】\n%s。请继续检查相关文件、执行必要操作并验证结果；不要总结，不要输出 [WebEgg:DONE]，直接继续下一个 webegg 工具调用。自动续行 %d/%d。", reason, autoContinues, maxAutoContinues)
			continue
		}

		finalText := StripCompletionMarker(StripToolBlocks(res.text))
		if !completed && !IsQuotaLimited(res.text) && len(res.options) == 0 && !breakForChoicesOrLoop {
			if finalText != "" {
				finalText += "\n\n> 自动续行达到上限，任务可能尚未完全完成。"
			} else {
				finalText = "> 自动续行达到上限，任务可能尚未完全完成。"
			}
		}
		if finalText == "" && len(res.options) == 0 {
			finalText = "任务已完成。"
		}
		_ = hc.bridge.HandleEvent(Event{
			Type:      "assistant.done",
			CommandID: cmd.ID,
			Text:      finalText,
			Thought:   res.thought,
			Options:   res.options,
		})
		return
	}
}

func (hc *HostController) waitForBridgeReady(ctx context.Context, session *cdp.Session, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var meta struct {
			Ready bool `json:"ready"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {ready:false}`, &meta); err == nil && meta.Ready {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return false
}

func (hc *HostController) waitForRouteReady(ctx context.Context, session *cdp.Session, expectedNormURL string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var meta struct {
			URL   string `json:"url"`
			Ready bool   `json:"ready"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {ready:false}`, &meta); err == nil && meta.Ready {
			currentNorm := normalizeGeminiURL(meta.URL)
			if expectedNormURL == "" || currentNorm == expectedNormURL || strings.HasPrefix(currentNorm, expectedNormURL) {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return false
}

func normalizeGeminiURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.SplitN(trimmed, "?", 2)[0]
	trimmed = strings.SplitN(trimmed, "#", 2)[0]
	return strings.TrimSuffix(trimmed, "/")
}

type turnOutput struct {
	text    string
	thought string
	options []chat.PromptOption
	pageURL string
}

var reAskUserChoice = regexp.MustCompile(`(?i)(请选择|请确认|你想|希望我|which option|choose one|\?|？)`)

func normalizeReplyDedup(raw string) string {
	return strings.Join(strings.Fields(strings.ToLower(StripCompletionMarker(StripToolBlocks(raw)))), " ")
}

func shouldBreakAutoContinue(replyText string, options []chat.PromptOption, autoContinues, toolIndex int, prevNorm string) bool {
	if len(options) > 0 {
		return true
	}
	norm := normalizeReplyDedup(replyText)
	if norm != "" && prevNorm != "" && norm == prevNorm {
		return true
	}
	if autoContinues >= 2 && toolIndex == 0 && reAskUserChoice.MatchString(replyText) {
		return true
	}
	return false
}

func convertCDPOptions(opts []cdp.PromptOption) []chat.PromptOption {
	if len(opts) == 0 {
		return nil
	}
	out := make([]chat.PromptOption, len(opts))
	for i, o := range opts {
		out[i] = chat.PromptOption{Label: o.Label, Description: o.Description}
	}
	return out
}

func (hc *HostController) runSingleTurn(ctx context.Context, session *cdp.Session, commandID, turnID, text, clickOptionLabel string) (turnOutput, error) {
	// Drain stale turn events before starting this turn.
	for {
		select {
		case <-hc.turnCh:
		default:
			goto drained
		}
	}
drained:

	clickedOption := false
	if clickOptionLabel != "" {
		encodedLabel, _ := json.Marshal(clickOptionLabel)
		var optRes struct {
			OK      bool `json:"ok"`
			Clicked bool `json:"clicked"`
		}
		if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge ? globalThis.__webeggBridge.clickOption(%q, %s) : {ok:false}`, turnID, string(encodedLabel)), &optRes); err == nil && optRes.Clicked {
			clickedOption = true
		}
	}

	if !clickedOption {
		var prepRes struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.prepareInput() : {ok:false, error:"bridge 脚本未注入"}`, &prepRes); err != nil {
			return turnOutput{}, err
		}
		if !prepRes.OK {
			if prepRes.Error == "" {
				prepRes.Error = "Gemini 输入框未就绪"
			}
			return turnOutput{}, errors.New(prepRes.Error)
		}

		if err := session.InsertText(ctx, text); err != nil {
			return turnOutput{}, fmt.Errorf("写入 Gemini 输入框失败: %w", err)
		}

		encodedText, _ := json.Marshal(text)
		var ensureRes struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge.ensureInput(%s)`, string(encodedText)), &ensureRes); err != nil {
			return turnOutput{}, err
		}
		if !ensureRes.OK {
			if ensureRes.Error == "" {
				ensureRes.Error = "文本未能写入 Gemini 输入框"
			}
			return turnOutput{}, errors.New(ensureRes.Error)
		}

		var clickRes struct {
			OK        bool `json:"ok"`
			Submitted bool `json:"submitted"`
			NeedEnter bool `json:"needEnter"`
		}
		clickExpr := fmt.Sprintf(`globalThis.__webeggBridge.clickSend(%q)`, turnID)
		if err := session.Evaluate(ctx, clickExpr, &clickRes); err != nil {
			return turnOutput{}, err
		}
		if !clickRes.Submitted {
			if clickRes.NeedEnter {
				if err := session.PressEnter(ctx); err != nil {
					return turnOutput{}, fmt.Errorf("发送 Enter 键失败: %w", err)
				}
			}
			var verifyRes struct {
				OK        bool `json:"ok"`
				Submitted bool `json:"submitted"`
			}
			if err := session.Evaluate(ctx, `globalThis.__webeggBridge.verifySubmitted()`, &verifyRes); err != nil {
				return turnOutput{}, err
			}
			if !verifyRes.Submitted {
				_ = session.Evaluate(context.Background(), `globalThis.__webeggBridge && globalThis.__webeggBridge.stopWatch()`, nil)
				return turnOutput{}, errors.New("消息未能发送，仍停留在 Gemini 输入框中，请检查页面状态后重试")
			}
		}
	}

	turnCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()

	leaseTicker := time.NewTicker(45 * time.Second)
	defer leaseTicker.Stop()

	lastDisplay := ""
	lastThought := ""

	for {
		select {
		case <-session.Done():
			return turnOutput{}, errors.New("Gemini 浏览器连接已断开")
		case <-turnCtx.Done():
			_ = session.Evaluate(context.Background(), `globalThis.__webeggBridge && globalThis.__webeggBridge.stopWatch()`, nil)
			if errors.Is(ctx.Err(), context.Canceled) {
				return turnOutput{}, context.Canceled
			}
			return turnOutput{}, errors.New("等待 Gemini 回复超时或任务已取消")
		case <-leaseTicker.C:
			hc.bridge.RenewLease("gemini", commandID)
		case ev := <-hc.turnCh:
			if ev.TurnID != turnID {
				continue
			}
			switch ev.Type {
			case "delta":
				if hc.bridge.store != nil && strings.Contains(ev.URL, "gemini.google.com/app/") {
					_ = hc.bridge.store.SetGeminiSession(commandIDConversation(hc.bridge, commandID), ev.URL, "")
				}
				displayText := StripCompletionMarker(StripToolBlocks(ev.Text))
				if displayText != lastDisplay || ev.Thought != lastThought {
					lastDisplay = displayText
					lastThought = ev.Thought
					if displayText != "" || ev.Thought != "" {
						_ = hc.bridge.HandleEvent(Event{
							Type:      "assistant.delta",
							CommandID: commandID,
							Text:      displayText,
							Thought:   ev.Thought,
						})
					}
				}
			case "done":
				return turnOutput{
					text:    ev.Text,
					thought: ev.Thought,
					options: convertCDPOptions(ev.Options),
					pageURL: ev.URL,
				}, nil
			case "error":
				msg := ev.Message
				if msg == "" {
					msg = "Gemini 回复失败"
				}
				return turnOutput{pageURL: ev.URL}, errors.New(msg)
			}
		}
	}
}

func commandIDConversation(b *Bridge, commandID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cmd, ok := b.commands[commandID]; ok {
		return cmd.ConversationID
	}
	return ""
}

func (hc *HostController) pushTurnEvent(ev cdp.BridgeEvent) {
	if ev.Type == "done" || ev.Type == "error" {
		for {
			select {
			case hc.turnCh <- ev:
				return
			default:
				select {
				case <-hc.turnCh:
				default:
				}
			}
		}
	}
	select {
	case hc.turnCh <- ev:
	default:
	}
}

func (hc *HostController) invokeToolWithApproval(ctx context.Context, name string, args map[string]any) (ToolCallOutcome, error) {
	if !strings.HasPrefix(name, "webegg_") {
		return ToolCallOutcome{
			OK:    false,
			Error: &ToolCallError{Code: "INVALID_TOOL", Message: "不允许调用非 WebEgg 工具"},
		}, nil
	}

	outcome, err := hc.executor.CallTool(ctx, name, args)
	if err != nil {
		return outcome, err
	}
	if outcome.Error == nil || outcome.Error.Code != "APPROVAL_REQUIRED" || outcome.Error.ApprovalID == "" {
		return outcome, nil
	}

	approvalID := outcome.Error.ApprovalID
	if hc.approvals == nil {
		return ToolCallOutcome{
			OK:    false,
			Error: &ToolCallError{Code: "APPROVAL_UNAVAILABLE", Message: "本地审批管理器未就绪"},
		}, nil
	}

	decision, err := hc.waitForApproval(ctx, approvalID)
	if err != nil {
		return ToolCallOutcome{
			OK:    false,
			Error: &ToolCallError{Code: "APPROVAL_TIMEOUT", Message: err.Error()},
		}, nil
	}
	if decision == "rejected" {
		return ToolCallOutcome{
			OK:    false,
			Error: &ToolCallError{Code: "APPROVAL_REJECTED", Message: "用户已在桌面端拒绝这次操作"},
		}, nil
	}

	approvedArgs := make(map[string]any, len(args)+1)
	for k, v := range args {
		approvedArgs[k] = v
	}
	approvedArgs["approvalId"] = approvalID
	return hc.executor.CallTool(ctx, name, approvedArgs)
}

func (hc *HostController) waitForApproval(ctx context.Context, approvalID string) (string, error) {
	deadline := time.Now().Add(5 * time.Minute)
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for time.Now().Before(deadline) {
		status := hc.approvals.Status(approvalID)
		switch status {
		case "approved", "rejected":
			return status, nil
		case "not-found":
			return "", errors.New("审批已失效，请重新发起工具调用")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
	return "", errors.New("等待本地批准超时，未执行该操作")
}
