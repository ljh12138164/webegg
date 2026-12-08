package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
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
	navMu          sync.Mutex
	draftConvID    string // guarded by navMu
	attachMu       sync.Mutex
	session        *cdp.Session
	cancelRun      context.CancelFunc
	activeMu       sync.Mutex
	activeConvID   string
	activeCancel   context.CancelFunc
	wakeCh         chan struct{}
	turnCh         chan cdp.BridgeEvent
	metaSyncing       atomic.Bool
	loginFocusPending atomic.Bool
	tempUploadMu      sync.Mutex
	tempUploadDirs    []string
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
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	hc.mu.Lock()
	cancel := hc.cancelRun
	session := hc.session
	hc.cancelRun = nil
	hc.session = nil
	hc.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	hc.cleanupTempUploadDirs()
	if session != nil {
		_ = session.Close()
	}
}

func (hc *HostController) ShutdownHost(ctx context.Context) error {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	hc.mu.Lock()
	cancel := hc.cancelRun
	session := hc.session
	hc.cancelRun = nil
	hc.session = nil
	hc.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	hc.cleanupTempUploadDirs()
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
			if ev.CurrentThinkingLevel != "" {
				hc.hostMgr.SetThinking(ev.CurrentThinkingLevel, nil)
			}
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
				hc.scheduleLoginFocus()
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
			hc.scheduleLoginFocus()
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
		hc.scheduleLoginFocus()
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

func (hc *HostController) scheduleLoginFocus() {
	if !hc.loginFocusPending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer hc.loginFocusPending.Store(false)
		// Wait past transient Google auth redirects so already-signed-in sessions never flash a window.
		time.Sleep(1500 * time.Millisecond)
		if hc.hostMgr.Status().State == host.StateNeedsLogin {
			_ = hc.hostMgr.FocusWindow()
		}
	}()
}

func (hc *HostController) maybeAutoHide() {
	if hc.cfgStore != nil && !hc.cfgStore.AutoHideHost() {
		return
	}
	if hc.hostMgr.UserVisible() || hc.hostMgr.Status().Hidden {
		return
	}
	go func() {
		if hc.hostMgr.UserVisible() || hc.hostMgr.Status().State != host.StateReady {
			return
		}
		if err := hc.hostMgr.HideWindow(); err != nil {
			time.Sleep(400 * time.Millisecond)
			if (hc.cfgStore == nil || hc.cfgStore.AutoHideHost()) && !hc.hostMgr.UserVisible() && hc.hostMgr.Status().State == host.StateReady {
				_ = hc.hostMgr.HideWindow()
			}
		}
	}()
}

func (hc *HostController) syncMetadataAsync(session *cdp.Session) {
	if !hc.metaSyncing.CompareAndSwap(false, true) {
		return
	}
	defer hc.metaSyncing.Store(false)
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	for attempt := 0; attempt < 4; attempt++ {
		if hc.currentSession() != session || ctx.Err() != nil {
			return
		}
		var meta struct {
			URL                  string               `json:"url"`
			AccountEmail         string               `json:"accountEmail"`
			CurrentModel         string               `json:"currentModel"`
			CurrentThinkingLevel string               `json:"currentThinkingLevel"`
			Plan                 string               `json:"plan"`
			QuotaStatus          string               `json:"quotaStatus"`
			QuotaNotice          string               `json:"quotaNotice"`
			QuotaResetAt         string               `json:"quotaResetAt"`
			Attachments          []string             `json:"attachments"`
			WebTools             []host.WebToolOption `json:"webTools"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta); err == nil {
			if hc.currentSession() != session {
				return
			}
			hc.hostMgr.SetMetadata(meta.AccountEmail, meta.CurrentModel, nil)
			if meta.CurrentThinkingLevel != "" {
				hc.hostMgr.SetThinking(meta.CurrentThinkingLevel, nil)
			}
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
			OK                   bool               `json:"ok"`
			CurrentModel         string             `json:"currentModel"`
			Models               []host.ModelOption `json:"models"`
			CurrentThinkingLevel string             `json:"currentThinkingLevel"`
			ThinkingLevels       []host.ModelOption `json:"thinkingLevels"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listModels() : {ok:false}`, &modelResp); err == nil && len(modelResp.Models) > 0 {
			if hc.currentSession() != session {
				return
			}
			hc.hostMgr.SetMetadata("", modelResp.CurrentModel, modelResp.Models)
			hc.hostMgr.SetThinking(modelResp.CurrentThinkingLevel, modelResp.ThinkingLevels)
			var toolsResp struct {
				OK    bool                 `json:"ok"`
				Tools []host.WebToolOption `json:"tools"`
			}
			if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listWebTools() : {ok:false}`, &toolsResp); err == nil && len(toolsResp.Tools) > 0 {
				hc.hostMgr.SetWebTools(toolsResp.Tools)
			}
			if hc.hostMgr.Status().Quota.Source != "usage_page" {
				go hc.refreshUsagePageAsync(session)
			}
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
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	return hc.refreshMetadata(ctx)
}

func (hc *HostController) refreshMetadata(ctx context.Context) (host.Status, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪")
	}
	var meta struct {
		URL                  string               `json:"url"`
		AccountEmail         string               `json:"accountEmail"`
		CurrentModel         string               `json:"currentModel"`
		CurrentThinkingLevel string               `json:"currentThinkingLevel"`
		Plan                 string               `json:"plan"`
		QuotaStatus          string               `json:"quotaStatus"`
		QuotaNotice          string               `json:"quotaNotice"`
		QuotaResetAt         string               `json:"quotaResetAt"`
		Attachments          []string             `json:"attachments"`
		WebTools             []host.WebToolOption `json:"webTools"`
	}
	_ = session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta)
	var modelResp struct {
		OK                   bool               `json:"ok"`
		CurrentModel         string             `json:"currentModel"`
		Models               []host.ModelOption `json:"models"`
		CurrentThinkingLevel string             `json:"currentThinkingLevel"`
		ThinkingLevels       []host.ModelOption `json:"thinkingLevels"`
		Error                string             `json:"error"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listModels() : {ok:false, error:"bridge 未注入"}`, &modelResp); err != nil {
		return hc.hostMgr.Status(), err
	}
	if hc.currentSession() != session {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主连接已变更，请重新刷新")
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
	thinkingLevel := modelResp.CurrentThinkingLevel
	if thinkingLevel == "" {
		thinkingLevel = meta.CurrentThinkingLevel
	}
	thinkingLevels := modelResp.ThinkingLevels
	if thinkingLevels == nil {
		thinkingLevels = []host.ModelOption{}
	}
	hc.hostMgr.SetThinking(thinkingLevel, thinkingLevels)
	hc.hostMgr.SetAttachments(meta.Attachments)
	if len(meta.WebTools) > 0 {
		hc.hostMgr.SetWebTools(meta.WebTools)
	}
	var toolsResp struct {
		OK    bool                 `json:"ok"`
		Tools []host.WebToolOption `json:"tools"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.listWebTools() : {ok:false}`, &toolsResp); err == nil && len(toolsResp.Tools) > 0 {
		hc.hostMgr.SetWebTools(toolsResp.Tools)
	}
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

func (hc *HostController) RegisterTempUploadDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	hc.tempUploadMu.Lock()
	hc.tempUploadDirs = append(hc.tempUploadDirs, dir)
	hc.tempUploadMu.Unlock()
}

func (hc *HostController) cleanupTempUploadDirs() {
	hc.tempUploadMu.Lock()
	dirs := hc.tempUploadDirs
	hc.tempUploadDirs = nil
	hc.tempUploadMu.Unlock()
	for _, dir := range dirs {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}
}

func (hc *HostController) UploadFiles(ctx context.Context, filePaths []string, preferCodeImport bool, tempDir string) ([]string, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	hc.navMu.Lock()
	defer hc.navMu.Unlock()
	defer func() {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
	}()
	if hc.hasActiveOrPending() {
		return nil, errors.New("请等待当前消息处理完成后再上传附件")
	}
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
	var beforeStatus uploadStatus
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getUploadStatus()`, &beforeStatus); err != nil {
		return nil, err
	}
	if beforeStatus.Uploading {
		return nil, errors.New("请等待 Gemini 处理完已有附件后再上传")
	}

	triggerJS := fmt.Sprintf(`globalThis.__webeggBridge && globalThis.__webeggBridge.triggerUpload(%t)`, preferCodeImport)
	if err := session.UploadFiles(ctx, cleaned, triggerJS); err != nil {
		return nil, err
	}
	hc.RegisterTempUploadDir(tempDir)
	tempDir = ""

	// Poll for Gemini attachment preview chips & upload completion (e.g. image upload/thumbnail).
	waitCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	want := len(cleaned)
	if preferCodeImport {
		want = 1
	}
	var status uploadStatus
	for {
		var next uploadStatus
		if err := session.Evaluate(waitCtx, `globalThis.__webeggBridge.getUploadStatus()`, &next); err == nil {
			status = next
		}
		if status.settledSince(beforeStatus, want) {
			hc.hostMgr.SetAttachments(status.Files)
			if status.BrokenImages > beforeStatus.BrokenImages {
				return nil, errors.New("图片上传到 Gemini 后加载失败，请清空附件后重试")
			}
			return status.Files[min(len(beforeStatus.Files), len(status.Files)):], nil
		}
		select {
		case <-waitCtx.Done():
			hc.hostMgr.SetAttachments(status.Files)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("未能确认整批附件已上传到 Gemini，请检查网页附件后重试")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type uploadStatus struct {
	Files        []string `json:"files"`
	Count        int      `json:"count"`
	Uploading    bool     `json:"uploading"`
	BrokenImages int      `json:"brokenImages"`
}

func (status uploadStatus) settledSince(before uploadStatus, want int) bool {
	return !status.Uploading && status.Count-before.Count >= want
}

func (hc *HostController) ImportCodeFolder(ctx context.Context, folderPath string) ([]string, error) {
	files, err := collectCodeImportFiles(folderPath, 40, 1<<20)
	if err != nil {
		return nil, err
	}
	return hc.UploadFiles(ctx, files, true, "")
}

func (hc *HostController) ImportCodeFromGitHub(ctx context.Context, repoURL string) ([]string, error) {
	repoURL = strings.TrimSpace(repoURL)
	if repoURL == "" {
		return nil, errors.New("GitHub 代码库网址不能为空")
	}
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return nil, errors.New("Gemini 宿主未就绪，请先连接窗口")
	}
	encoded, _ := json.Marshal(repoURL)
	var resp struct {
		OK    bool     `json:"ok"`
		Files []string `json:"files"`
		Error string   `json:"error"`
	}
	if err := session.EvaluateWithUserGesture(ctx, fmt.Sprintf(`globalThis.__webeggBridge ? globalThis.__webeggBridge.importCodeFromGitHub(%s) : {ok:false, error:"bridge 未注入"}`, string(encoded)), &resp); err != nil {
		return nil, err
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "从 GitHub 导入代码失败"
		}
		return nil, errors.New(resp.Error)
	}
	if len(resp.Files) > 0 {
		hc.hostMgr.SetAttachments(resp.Files)
		return resp.Files, nil
	}
	return []string{"GitHub 代码库"}, nil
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
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	hc.navMu.Lock()
	defer hc.navMu.Unlock()
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		hc.hostMgr.SetAttachments(nil)
		hc.cleanupTempUploadDirs()
		return nil
	}
	var cleared struct {
		OK bool `json:"ok"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.clearAttachments()`, &cleared); err != nil {
		return err
	}
	if !cleared.OK {
		return errors.New("Gemini 网页仍有附件，请在网页中清除")
	}
	hc.hostMgr.SetAttachments(nil)
	hc.cleanupTempUploadDirs()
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

func (hc *HostController) refreshUsagePageAsync(session *cdp.Session) {
	if session == nil || hc.currentSession() != session {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	usageInfo, err := session.FetchUsagePage(ctx)
	if err != nil || hc.currentSession() != session {
		return
	}
	hc.applyUsagePageInfo(usageInfo, "")
}

func (hc *HostController) applyUsagePageInfo(u cdp.UsagePageInfo, fallbackNotice string) {
	st := hc.hostMgr.Status()
	status := "ok"
	if (u.HasCurrent && u.CurrentPercent >= 100) || (u.HasWeekly && u.WeeklyPercent >= 100) {
		status = "limited"
	} else if (u.HasCurrent && u.CurrentPercent >= 80) || (u.HasWeekly && u.WeeklyPercent >= 80) {
		status = "warning"
	}
	resetAt := strings.TrimSpace(u.CurrentResetAt)
	if resetAt == "" {
		resetAt = strings.TrimSpace(u.WeeklyResetAt)
	}
	notice := strings.TrimSpace(u.Notice)
	if notice == "" {
		notice = strings.TrimSpace(fallbackNotice)
	}
	info := host.QuotaInfo{
		Plan:           strings.TrimSpace(u.Plan),
		Status:         status,
		Notice:         notice,
		ResetAt:        resetAt,
		CheckedAt:      time.Now().UTC().Format(time.RFC3339),
		CurrentPercent: u.CurrentPercent,
		HasCurrent:     u.HasCurrent,
		CurrentResetAt: strings.TrimSpace(u.CurrentResetAt),
		WeeklyPercent:  u.WeeklyPercent,
		HasWeekly:      u.HasWeekly,
		WeeklyResetAt:  strings.TrimSpace(u.WeeklyResetAt),
		ExtraUsage:     strings.TrimSpace(u.ExtraUsage),
		UpdatedText:    strings.TrimSpace(u.UpdatedText),
		Source:         "usage_page",
	}
	hc.hostMgr.SetQuota(info)
	if hc.cfgStore != nil && info.Plan != "" {
		_ = hc.cfgStore.UpdateProfileMeta(st.ProfileID, st.AccountEmail, info.Plan)
	}
}

func (hc *HostController) QueryQuota(ctx context.Context) (host.Status, error) {
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪")
	}

	// Best-effort metadata refresh under opMu, then release lock before fetching /usage tab.
	hc.opMu.Lock()
	_, _ = hc.refreshMetadata(ctx)
	var q struct {
		Plan    string `json:"plan"`
		Status  string `json:"status"`
		Notice  string `json:"notice"`
		ResetAt string `json:"resetAt"`
	}
	domErr := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.detectQuotaAndPlan() : {}`, &q)
	hc.opMu.Unlock()

	if hc.currentSession() != session {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主连接已变更，请重新查询额度")
	}

	st := hc.hostMgr.Status()
	fallbackNotice := strings.TrimSpace(q.Notice)
	if fallbackNotice == "" {
		var disabledModels []string
		for _, m := range st.Models {
			if m.Disabled {
				if m.DisabledReason != "" {
					disabledModels = append(disabledModels, fmt.Sprintf("%s（%s）", m.Name, m.DisabledReason))
				} else {
					disabledModels = append(disabledModels, m.Name)
				}
			}
		}
		if len(disabledModels) > 0 {
			fallbackNotice = "当前受限模型：" + strings.Join(disabledModels, "、")
		}
	}

	usageCtx, cancelUsage := context.WithTimeout(ctx, 12*time.Second)
	usageInfo, usageErr := session.FetchUsagePage(usageCtx)
	cancelUsage()
	if usageErr == nil && (usageInfo.HasCurrent || usageInfo.HasWeekly || usageInfo.Plan != "") {
		if q.Status == "limited" && fallbackNotice != "" {
			usageInfo.Notice = fallbackNotice
		}
		hc.applyUsagePageInfo(usageInfo, fallbackNotice)
		if q.Status == "limited" {
			cur := hc.hostMgr.Status().Quota
			cur.Status = "limited"
			hc.hostMgr.SetQuota(cur)
		}
		return hc.hostMgr.Status(), nil
	}

	if domErr != nil && usageErr != nil {
		return hc.hostMgr.Status(), usageErr
	}

	info := host.QuotaInfo{
		Plan:      strings.TrimSpace(q.Plan),
		Status:    strings.TrimSpace(q.Status),
		Notice:    fallbackNotice,
		ResetAt:   strings.TrimSpace(q.ResetAt),
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
		Source:    "dom",
	}
	if info.Status == "" {
		info.Status = "unknown"
	}
	hc.hostMgr.SetQuota(info)
	if hc.cfgStore != nil && info.Plan != "" {
		_ = hc.cfgStore.UpdateProfileMeta(st.ProfileID, st.AccountEmail, info.Plan)
	}
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) SignOut(ctx context.Context) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()

	hc.cancelAllActive("已退出当前账号登录态，进行中的任务已中断。")

	session := hc.currentSession()
	if session == nil {
		return hc.hostMgr.Status(), errors.New("当前没有连接的 Gemini 窗口")
	}
	if err := session.ClearSessionAndSignOut(ctx, "https://accounts.google.com/Logout?continue=https://gemini.google.com/app"); err != nil {
		return hc.hostMgr.Status(), err
	}
	hc.cleanupTempUploadDirs()
	hc.hostMgr.ClearAccountMetadata()
	hc.hostMgr.SetUserVisible(false)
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

	hc.cancelAllActive("已切换独立账号，原账号进行中的任务已中断。")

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
	hc.cleanupTempUploadDirs()
	_ = hc.hostMgr.UnregisterInstance()
	hc.hostMgr.SwitchProfilePaths(profileID, profileDir, statePath)

	state, err := hc.hostMgr.EnsureRunning(ctx)
	if err != nil {
		return hc.hostMgr.Status(), err
	}
	return hc.attachPort(ctx, state.Port)
}

func (hc *HostController) SwitchModel(ctx context.Context, modelName string) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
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
	go hc.syncMetadataAsync(session)
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) SwitchThinkingLevel(ctx context.Context, level string) (host.Status, error) {
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return hc.hostMgr.Status(), errors.New("Gemini 宿主未就绪，请先启动并连接窗口")
	}
	encoded, _ := json.Marshal(level)
	var resp struct {
		OK                   bool               `json:"ok"`
		CurrentThinkingLevel string             `json:"currentThinkingLevel"`
		ThinkingLevels       []host.ModelOption `json:"thinkingLevels"`
		Error                string             `json:"error"`
	}
	if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge ? globalThis.__webeggBridge.switchThinkingLevel(%s) : {ok:false, error:"bridge 未注入"}`, string(encoded)), &resp); err != nil {
		return hc.hostMgr.Status(), err
	}
	if !resp.OK {
		if resp.Error == "" {
			resp.Error = "切换思考程度失败"
		}
		return hc.hostMgr.Status(), errors.New(resp.Error)
	}
	hc.hostMgr.SetThinking(resp.CurrentThinkingLevel, resp.ThinkingLevels)
	return hc.hostMgr.Status(), nil
}

func (hc *HostController) cancelAllActive(reason string) {
	hc.activeMu.Lock()
	cancel := hc.activeCancel
	hc.activeMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if session := hc.currentSession(); session != nil {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = session.Evaluate(stopCtx, `globalThis.__webeggBridge && globalThis.__webeggBridge.stopGeneration()`, nil)
		cancelStop()
	}
	if hc.bridge != nil {
		hc.bridge.CancelAll(reason)
	}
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

func (hc *HostController) hasActiveOrPending() bool {
	hc.activeMu.Lock()
	active := hc.activeConvID != ""
	hc.activeMu.Unlock()
	return active || (hc.bridge != nil && hc.bridge.HasPending())
}

// SyncConversation aligns the live Gemini tab with the selected local conversation's thread URL.
func (hc *HostController) SyncConversation(ctx context.Context, conversationID string) error {
	if hc.bridge == nil || hc.bridge.store == nil || conversationID == "" {
		return nil
	}
	if hc.hasActiveOrPending() {
		return nil
	}
	hc.opMu.Lock()
	defer hc.opMu.Unlock()
	hc.navMu.Lock()
	defer hc.navMu.Unlock()

	if hc.hasActiveOrPending() {
		return nil
	}
	session := hc.currentSession()
	if session == nil || session.State() != cdp.SessionReady {
		return nil
	}
	var meta struct {
		URL          string `json:"url"`
		AccountEmail string `json:"accountEmail"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getMetadata()`, &meta); err != nil {
		return err
	}

	status := hc.hostMgr.Status()
	if meta.AccountEmail == "" && status.AccountEmail != "" {
		return errors.New("尚未确认 Gemini 网页当前账号，请稍后重试")
	}
	effectiveURL, _ := hc.bridge.store.ResolveGeminiURL(conversationID, status.ProfileID, meta.AccountEmail)
	syncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := hc.checkDraftOwner(syncCtx, session, conversationID); err != nil {
		return err
	}
	if effectiveURL != "" {
		if !hc.navigateToConversation(syncCtx, session, effectiveURL, 5*time.Second) {
			return errors.New("无法打开当前会话对应的 Gemini 网页线程")
		}
	} else if !hc.openEmptyConversation(syncCtx, session, meta.URL) {
		return errors.New("无法打开新的 Gemini 网页会话")
	}
	hc.draftConvID = conversationID
	hc.cleanupTempUploadDirsIfEmpty(syncCtx, session)
	return nil
}

func (hc *HostController) checkDraftOwner(ctx context.Context, session *cdp.Session, conversationID string) error {
	if hc.draftConvID == "" || hc.draftConvID == conversationID {
		return nil
	}
	var status uploadStatus
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getUploadStatus()`, &status); err != nil {
		return err
	}
	if status.Count > 0 || status.Uploading {
		return errors.New("Gemini 输入框还有上一会话的附件，请先发送或清空附件")
	}
	return nil
}

func (hc *HostController) openEmptyConversation(ctx context.Context, session *cdp.Session, currentURL string) bool {
	rootURL := host.GeminiAppURL
	if current := normalizeGeminiURL(currentURL); current != "" {
		rootURL = strings.SplitN(current, "/app", 2)[0] + "/app"
	}
	if matchesGeminiRoute(normalizeGeminiURL(currentURL), rootURL) {
		return hc.waitForRouteReady(ctx, session, rootURL, 5*time.Second)
	}
	var result struct {
		Clicked bool `json:"clicked"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.startNewChat()`, &result); err == nil && result.Clicked &&
		hc.waitForRouteReady(ctx, session, rootURL, 3*time.Second) {
		return true
	}
	return session.Navigate(ctx, rootURL) == nil && hc.waitForRouteReady(ctx, session, rootURL, 5*time.Second)
}

func (hc *HostController) cleanupTempUploadDirsIfEmpty(ctx context.Context, session *cdp.Session) {
	var status uploadStatus
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getUploadStatus()`, &status); err == nil {
		hc.hostMgr.SetAttachments(status.Files)
		if status.Count == 0 && !status.Uploading {
			hc.cleanupTempUploadDirs()
		}
	}
}

func (hc *HostController) navigateToConversation(ctx context.Context, session *cdp.Session, targetURL string, timeout time.Duration) bool {
	targetNorm := normalizeGeminiURL(targetURL)
	if targetNorm == "" {
		return false
	}
	var meta struct {
		URL   string `json:"url"`
		Ready bool   `json:"ready"`
	}
	_ = session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {}`, &meta)
	if meta.Ready && matchesGeminiRoute(normalizeGeminiURL(meta.URL), targetNorm) {
		return true
	}

	encoded, _ := json.Marshal(targetURL)
	var openRes struct {
		OK bool `json:"ok"`
	}
	if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge && globalThis.__webeggBridge.openConversation ? globalThis.__webeggBridge.openConversation(%s) : {ok:false}`, string(encoded)), &openRes); err == nil && openRes.OK {
		if hc.waitForRouteReady(ctx, session, targetNorm, timeout) {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(350 * time.Millisecond):
			}
			return true
		}
	}

	if err := session.Navigate(ctx, targetURL); err == nil {
		if hc.waitForRouteReady(ctx, session, targetNorm, timeout) {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(450 * time.Millisecond):
			}
			return true
		}
	}
	return false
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
	var meta struct {
		URL          string `json:"url"`
		AccountEmail string `json:"accountEmail"`
		CurrentModel string `json:"currentModel"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getMetadata()`, &meta); err != nil {
		fail(err)
		return
	}
	accountEmail, currentModel := meta.AccountEmail, meta.CurrentModel
	if accountEmail == "" && status.AccountEmail != "" {
		fail(errors.New("尚未确认 Gemini 网页当前账号，请稍后重试"))
		return
	}
	hc.hostMgr.SetMetadata(accountEmail, currentModel, nil)
	if hc.bridge.store != nil {
		_ = hc.bridge.store.SetAssistantMeta(cmd.ConversationID, currentModel, accountEmail)
		hc.bridge.emitUpdate(cmd.ConversationID)
	}

	if limited, notice := hc.checkLiveQuota(ctx, session); limited {
		fail(errors.New(notice))
		return
	}

	var boundProject *ProjectScope
	if cmd.ProjectID != "" && hc.cfgStore != nil {
		if proj, ok := hc.cfgStore.Project(cmd.ProjectID); ok {
			boundProject = &ProjectScope{ID: proj.ID, Name: proj.Name}
		}
	}

	effectiveGeminiURL := cmd.GeminiURL
	accountSwitched := false
	if hc.bridge.store != nil {
		effectiveGeminiURL, accountSwitched = hc.bridge.store.ResolveGeminiURL(cmd.ConversationID, status.ProfileID, accountEmail)
	}

	hc.navMu.Lock()
	if err := hc.checkDraftOwner(ctx, session, cmd.ConversationID); err != nil {
		hc.navMu.Unlock()
		fail(err)
		return
	}
	resumedMappedChat := effectiveGeminiURL != ""
	if effectiveGeminiURL != "" {
		if !hc.navigateToConversation(ctx, session, effectiveGeminiURL, 8*time.Second) {
			hc.navMu.Unlock()
			fail(errors.New("无法切换到当前会话对应的 Gemini 网页线程，请检查 Gemini 窗口后重试"))
			return
		}
	} else if !hc.openEmptyConversation(ctx, session, meta.URL) {
		hc.navMu.Unlock()
		fail(errors.New("无法在 Gemini 窗口中打开新空白对话，请检查页面状态"))
		return
	}
	hc.draftConvID = cmd.ConversationID
	hc.navMu.Unlock()

	if ctx.Err() != nil {
		return
	}
	var routed struct {
		AccountEmail string `json:"accountEmail"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getMetadata()`, &routed); err != nil {
		fail(err)
		return
	}
	if !strings.EqualFold(accountEmail, routed.AccountEmail) {
		fail(errors.New("Gemini 网页账号已变更，请确认当前账号后重新发送"))
		return
	}

	var sections []string
	needProtocol := cmd.Initialize || !resumedMappedChat || accountSwitched
	if needProtocol {
		tools, err := hc.executor.ListTools(ctx)
		if err != nil {
			fail(fmt.Errorf("同步 MCP 工具协议失败: %w", err))
			return
		}
		sections = append(sections, BuildPromptForProject(tools, boundProject))
	}
	if (!resumedMappedChat || accountSwitched) && cmd.History != "" {
		sections = append(sections, "【本地会话历史】\n"+cmd.History)
	}
	if cmd.Prompt != "" {
		sections = append(sections, "【用户任务】\n"+cmd.Prompt)
	} else if boundProject != nil {
		sections = append(sections, fmt.Sprintf("【初始化任务】\n直接调用 webegg_directory_list 查看项目「%s」（projectId: %q）根目录。完成后以 [WebEgg:DONE] 简短汇报环境，等待用户新的任务，不要自行修改项目。", boundProject.Name, boundProject.ID))
	} else {
		sections = append(sections, "【初始化任务】\n先调用 webegg_project_list 确认项目环境；只有一个项目时继续调用 webegg_directory_list 查看根目录。完成后以 [WebEgg:DONE] 简短汇报环境，等待用户新的任务，不要自行修改项目。")
	}

	var upload uploadStatus
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.getUploadStatus()`, &upload); err != nil ||
		upload.Uploading || upload.BrokenImages > 0 || len(upload.Files) < len(hc.hostMgr.Status().Attachments) {
		fail(errors.New("Gemini 输入框的附件未就绪，请检查附件后重试"))
		return
	}
	attachments := upload.Files
	lastBoundURL := ""
	bindThread := func(raw string) {
		url := normalizeGeminiURL(raw)
		if hc.bridge.store == nil || ctx.Err() != nil || url == lastBoundURL || extractGeminiThreadID(url) == "" {
			return
		}
		current := hc.hostMgr.Status()
		if current.ProfileID != status.ProfileID || !strings.EqualFold(accountEmail, current.AccountEmail) {
			return
		}
		if err := hc.bridge.store.SetGeminiSessionForAccount(cmd.ConversationID, url, currentModel, status.ProfileID, accountEmail); err == nil {
			lastBoundURL = url
		}
	}

	outbound := strings.Join(sections, "\n\n")
	toolIndex := 0
	autoContinues := 0
	invalidToolRetries := 0
	const maxAutoContinues = 50
	const maxInvalidToolRetries = 3
	toolCallLimit := 0
	if hc.cfgStore != nil {
		toolCallLimit = hc.cfgStore.ToolCallLimit()
	}
	prevNormReply := ""

	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			return
		}
		turnID := fmt.Sprintf("%s_t%d", cmd.ID, turn)
		clickLabel := ""
		if turn == 1 && !needProtocol && len(attachments) == 0 {
			clickLabel = cmd.ClickOptionLabel
		}
		res, err := hc.runSingleTurn(ctx, session, cmd.ID, turnID, outbound, clickLabel, bindThread)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fail(err)
			return
		}
		if current := hc.hostMgr.Status(); current.ProfileID != status.ProfileID ||
			(accountEmail != "" && !strings.EqualFold(accountEmail, current.AccountEmail)) {
			fail(errors.New("Gemini 网页账号已变更，当前对话已中断"))
			return
		}
		if turn == 1 {
			if hc.bridge.store != nil && len(attachments) > 0 {
				_ = hc.bridge.store.SetLatestUserAttachments(cmd.ConversationID, attachments)
			}
			hc.hostMgr.SetAttachments(nil)
			hc.cleanupTempUploadDirs()
		}

		bindThread(res.pageURL)

		call := ExtractToolCall(res.text)
		textQuotaLimited := call == nil && IsQuotaLimited(res.text)
		if res.quotaLimited || textQuotaLimited {
			hc.hostMgr.SetQuota(host.QuotaInfo{
				Status:    "limited",
				Notice:    "检测到 Gemini 额度或频率上限提示，已自动中断",
				CheckedAt: time.Now().UTC().Format(time.RFC3339),
			})
			finalText := StripCompletionMarker(StripToolBlocks(res.text))
			if finalText == "" {
				fail(errors.New("检测到当前 Gemini 账号额度已达上限，已自动中断对话。请切换独立账号或等待额度恢复后重试。"))
				return
			}
			finalText += "\n\n> 检测到当前 Gemini 账号额度已达上限，已自动中断后续自动续行。"
			_ = hc.bridge.HandleEvent(Event{
				Type:      "assistant.done",
				CommandID: cmd.ID,
				Text:      finalText,
				Thought:   res.thought,
				Options:   res.options,
			})
			return
		}

		if call != nil && call.Invalid {
			if invalidToolRetries < maxInvalidToolRetries {
				invalidToolRetries++
				outbound = fmt.Sprintf("【WebEgg 工具调用解析失败 (%d/%d)】\n你刚才输出的 webegg 代码块不是合法 JSON 或缺少必需字段（tool / arguments）。修改已有文件请优先使用 webegg_file_patch（oldText/newText 或 edits），避免整文件大段输出导致截断或转义出错；若包含反引号请确保 JSON 字符串正确转义。请修正后仅输出单个合法 ```webegg 代码块。", invalidToolRetries, maxInvalidToolRetries)
				continue
			}
			fail(errors.New("Gemini 连续输出的 webegg 工具调用格式无效，已自动中断"))
			return
		}

		if call != nil && !call.Invalid {
			invalidToolRetries = 0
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

			outcome, err := hc.invokeToolWithApproval(ctx, cmd.ConversationID, call.Tool, call.Arguments)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				outcome = ToolCallOutcome{
					OK:    false,
					Error: &ToolCallError{Code: "TOOL_ERROR", Message: err.Error()},
				}
			}
			if call.Tool == "webegg_project_list" && boundProject != nil && outcome.OK {
				outcome.Result = filterProjectListResult(outcome.Result, boundProject)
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

		if limited, notice := hc.checkLiveQuota(ctx, session); limited {
			finalText := StripCompletionMarker(StripToolBlocks(res.text))
			if finalText == "" {
				fail(errors.New(notice))
				return
			}
			finalText += "\n\n> " + notice
			_ = hc.bridge.HandleEvent(Event{
				Type:      "assistant.done",
				CommandID: cmd.ID,
				Text:      finalText,
				Thought:   res.thought,
				Options:   res.options,
			})
			return
		}

		completed := HasCompletionMarker(res.text)
		normCur := normalizeReplyDedup(res.text)
		breakForChoicesOrLoop := shouldBreakAutoContinue(res.text, res.options, autoContinues, toolIndex, prevNormReply)
		if !breakForChoicesOrLoop && NeedsContinuationForScope(res.text, toolIndex, cmd.Prompt, boundProject != nil) && autoContinues < maxAutoContinues {
			prevNormReply = normCur
			autoContinues++
			reason := "任务尚未达到完成标准"
			if isPrematureToolStop(res.text) {
				reason = "WebEgg 没有任何“单轮工具调用次数上限”或“底层工具调用额度（剩余 0 次）”限制，刚才并未触发任何调用配额，请勿误判停工"
			} else if completed && boundProject == nil && reDepthTask.MatchString(cmd.Prompt) && toolIndex < 2 {
				reason = "复杂任务只完成了一次工具调用"
			}
			outbound = fmt.Sprintf("【WebEgg 自动续行】\n%s。请继续检查相关文件、执行必要操作并验证结果；不要总结，不要输出 [WebEgg:DONE]，直接继续下一个 webegg 工具调用。自动续行 %d/%d。", reason, autoContinues, maxAutoContinues)
			continue
		}

		finalText := StripCompletionMarker(StripToolBlocks(res.text))
		if isPrematureToolStop(res.text) && len(res.options) == 0 {
			const notice = "> 提示：Gemini 网页端模型误判存在“工具调用额度/单轮上限”并拒绝继续输出工具块（WebEgg 本身无此限制）。若重试仍被当前网页线程上下文卡住，请新建会话继续任务。"
			if finalText != "" {
				finalText += "\n\n" + notice
			} else {
				finalText = notice
			}
		} else if !completed && len(res.options) == 0 && !breakForChoicesOrLoop {
			if finalText != "" {
				finalText += "\n\n> 自动续行达到上限，任务可能尚未完全完成。"
			} else {
				finalText = "> 自动续行达到上限，任务可能尚未完全完成。"
			}
		}
		if finalText == "" && len(res.options) == 0 {
			finalText = "任务已完成。"
		}
		if ctx.Err() != nil {
			return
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

func (hc *HostController) waitForRouteReady(ctx context.Context, session *cdp.Session, expectedNormURL string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var meta struct {
			URL   string `json:"url"`
			Ready bool   `json:"ready"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.getMetadata() : {ready:false}`, &meta); err == nil && meta.Ready {
			currentNorm := normalizeGeminiURL(meta.URL)
			if matchesGeminiRoute(currentNorm, expectedNormURL) {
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

func extractGeminiThreadID(norm string) string {
	idx := strings.Index(norm, "/app/")
	if idx < 0 {
		return ""
	}
	rest := norm[idx+len("/app/"):]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	return strings.TrimSpace(rest)
}

func matchesGeminiRoute(currentNorm, expectedNorm string) bool {
	return expectedNorm != "" && currentNorm == expectedNorm
}

var geminiRoute = regexp.MustCompile(`^https://gemini\.google\.com(?:/u/[0-9]+)?/app(?:/[^/]+)?$`)

func normalizeGeminiURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.SplitN(trimmed, "?", 2)[0]
	trimmed = strings.SplitN(trimmed, "#", 2)[0]
	trimmed = strings.TrimSuffix(trimmed, "/")
	if !geminiRoute.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

type turnOutput struct {
	text         string
	thought      string
	options      []chat.PromptOption
	pageURL      string
	quotaLimited bool
}

func (hc *HostController) checkLiveQuota(ctx context.Context, session *cdp.Session) (bool, string) {
	if session == nil {
		return false, ""
	}
	var q struct {
		Plan    string `json:"plan"`
		Status  string `json:"status"`
		Notice  string `json:"notice"`
		ResetAt string `json:"resetAt"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.detectQuotaAndPlan() : {}`, &q); err != nil {
		return false, ""
	}
	if q.Status == "limited" {
		notice := strings.TrimSpace(q.Notice)
		if notice == "" {
			notice = "检测到当前 Gemini 账号额度已达上限，已自动中断对话。"
		}
		hc.hostMgr.SetQuota(host.QuotaInfo{
			Plan:      q.Plan,
			Status:    "limited",
			Notice:    notice,
			ResetAt:   q.ResetAt,
			CheckedAt: time.Now().UTC().Format(time.RFC3339),
		})
		return true, notice
	}
	return false, ""
}

func filterProjectListResult(result any, bound *ProjectScope) any {
	if bound == nil || bound.ID == "" {
		return result
	}
	return map[string]any{
		"projects": []map[string]string{
			{"id": bound.ID, "name": bound.Name},
		},
	}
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

func (hc *HostController) runSingleTurn(ctx context.Context, session *cdp.Session, commandID, turnID, text, clickOptionLabel string, bindThread func(string)) (turnOutput, error) {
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
			OK           bool   `json:"ok"`
			QuotaLimited bool   `json:"quotaLimited"`
			Error        string `json:"error"`
		}
		if err := session.Evaluate(ctx, `globalThis.__webeggBridge ? globalThis.__webeggBridge.prepareInput() : {ok:false, error:"bridge 脚本未注入"}`, &prepRes); err != nil {
			return turnOutput{}, err
		}
		if !prepRes.OK {
			if prepRes.Error == "" {
				prepRes.Error = "Gemini 输入框未就绪"
			}
			if prepRes.QuotaLimited {
				hc.hostMgr.SetQuota(host.QuotaInfo{Status: "limited", Notice: prepRes.Error, CheckedAt: time.Now().UTC().Format(time.RFC3339)})
			}
			return turnOutput{quotaLimited: prepRes.QuotaLimited}, errors.New(prepRes.Error)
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

		if result, err := hc.submitInput(ctx, session, turnID, string(encodedText)); err != nil {
			return result, err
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
				bindThread(ev.URL)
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
					text:         ev.Text,
					thought:      ev.Thought,
					options:      convertCDPOptions(ev.Options),
					pageURL:      ev.URL,
					quotaLimited: ev.QuotaLimited,
				}, nil
			case "error":
				msg := ev.Message
				if msg == "" {
					msg = "Gemini 回复失败"
				}
				if ev.QuotaLimited {
					hc.hostMgr.SetQuota(host.QuotaInfo{Status: "limited", Notice: msg, CheckedAt: time.Now().UTC().Format(time.RFC3339)})
				}
				return turnOutput{pageURL: ev.URL, quotaLimited: ev.QuotaLimited}, errors.New(msg)
			}
		}
	}
}

func (hc *HostController) submitInput(ctx context.Context, session *cdp.Session, turnID, encodedText string) (turnOutput, error) {
	delay := time.NewTimer(time.Duration(50+rand.IntN(151)) * time.Millisecond)
	defer delay.Stop()
	select {
	case <-ctx.Done():
		return turnOutput{}, ctx.Err()
	case <-delay.C:
	}
	if err := ctx.Err(); err != nil {
		return turnOutput{}, err
	}

	var target struct {
		OK           bool    `json:"ok"`
		Method       string  `json:"method"`
		X            float64 `json:"x"`
		Y            float64 `json:"y"`
		QuotaLimited bool    `json:"quotaLimited"`
		Error        string  `json:"error"`
	}
	quotaError := func(message string) (turnOutput, error) {
		hc.hostMgr.SetQuota(host.QuotaInfo{Status: "limited", Notice: message, CheckedAt: time.Now().UTC().Format(time.RFC3339)})
		return turnOutput{quotaLimited: true}, errors.New(message)
	}
	if err := session.Evaluate(ctx, fmt.Sprintf(`globalThis.__webeggBridge.prepareSend(%q, %s)`, turnID, encodedText), &target); err != nil {
		return turnOutput{}, err
	}
	if !target.OK {
		if target.QuotaLimited {
			return quotaError(target.Error)
		}
		return turnOutput{}, errors.New(target.Error)
	}
	submitted := false
	defer func() {
		if !submitted {
			stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = session.Evaluate(stopCtx, `globalThis.__webeggBridge?.stopWatch()`, nil)
		}
	}()

	if err := ctx.Err(); err != nil {
		return turnOutput{}, err
	}
	var err error
	switch target.Method {
	case "click":
		err = session.Click(ctx, target.X, target.Y)
	case "enter":
		err = session.PressEnter(ctx)
	default:
		return turnOutput{}, errors.New("Gemini 页面未返回可用的发送方式")
	}
	if err != nil {
		return turnOutput{}, fmt.Errorf("无法确认发送操作，请先检查 Gemini 网页: %w", err)
	}
	var verified struct {
		Submitted    bool   `json:"submitted"`
		QuotaLimited bool   `json:"quotaLimited"`
		Error        string `json:"error"`
	}
	if err := session.Evaluate(ctx, `globalThis.__webeggBridge.verifySubmitted()`, &verified); err != nil {
		return turnOutput{}, fmt.Errorf("无法确认发送结果，请先检查 Gemini 网页: %w", err)
	}
	if verified.QuotaLimited {
		return quotaError(verified.Error)
	}
	if !verified.Submitted {
		return turnOutput{}, errors.New("消息发送结果未确认，请先检查 Gemini 网页中的消息记录")
	}
	submitted = true
	return turnOutput{}, nil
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

func (hc *HostController) invokeToolWithApproval(ctx context.Context, conversationID, name string, args map[string]any) (ToolCallOutcome, error) {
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
	if hc.bridge != nil && conversationID != "" {
		hc.bridge.emitUpdate(conversationID)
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
