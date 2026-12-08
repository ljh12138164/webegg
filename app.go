package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
	"webegg-next/internal/auth"
	"webegg-next/internal/bridge"
	"webegg-next/internal/chat"
	"webegg-next/internal/config"
	"webegg-next/internal/host"
	localserver "webegg-next/internal/server"
)

const defaultServerAddress = "127.0.0.1:8787"

type ServiceStatus struct {
	Running bool   `json:"running"`
	URL     string `json:"url"`
	Error   string `json:"error,omitempty"`
}

type ExtensionStatus struct {
	Connected bool   `json:"connected"`
	LastSeen  string `json:"lastSeen,omitempty"`
}

type PendingApproval struct {
	ID        string `json:"id"`
	Tool      string `json:"tool"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"createdAt"`
	ExpiresAt string `json:"expiresAt"`
}

type ActivityStatus struct {
	Tool string `json:"tool,omitempty"`
	Time string `json:"time,omitempty"`
}

type QuotaReport struct {
	Quota        host.QuotaInfo    `json:"quota"`
	AccountEmail string            `json:"accountEmail,omitempty"`
	CurrentModel string            `json:"currentModel,omitempty"`
	AccountUsage chat.AccountUsage `json:"accountUsage"`
	Models       []chat.ModelUsage `json:"models"`
}

type Snapshot struct {
	Service          ServiceStatus           `json:"service"`
	Extension        ExtensionStatus         `json:"extension"`
	Provider         ExtensionStatus         `json:"provider"`
	Host             host.Status             `json:"host"`
	Activity         ActivityStatus          `json:"activity"`
	Projects         []config.Project        `json:"projects"`
	Profiles         []config.BrowserProfile `json:"profiles"`
	ActiveProfileID  string                  `json:"activeProfileId"`
	TokenConfigured  bool                    `json:"tokenConfigured"`
	AutomationMode   string                  `json:"automationMode"`
	ToolCallLimit    int                     `json:"toolCallLimit"`
	AutoHideHost     bool                    `json:"autoHideHost"`
	PendingApprovals []PendingApproval       `json:"pendingApprovals"`
	Usage            chat.Usage              `json:"usage"`
	ToolCount        int                     `json:"toolCount"`
}

type App struct {
	ctx          context.Context
	store        *config.Store
	server       *localserver.Server
	chatStore    *chat.Store
	chatBridge   *bridge.Bridge
	hostMgr      *host.Manager
	hostCtrl     *bridge.HostController
	mcpCleanup   func()
	startupError string
}

func NewApp() *App {
	return &App{}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx

	configPath, err := config.DefaultPath()
	if err != nil {
		a.startupError = err.Error()
		return
	}
	store, err := config.Open(configPath)
	if err != nil {
		a.startupError = err.Error()
		return
	}
	a.store = store
	hostMgr, err := host.NewManager()
	if err != nil {
		a.startupError = err.Error()
		return
	}
	hostMgr.OnStatusChange(func(status host.Status) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "host:status", status)
		}
	})
	if activeID := store.ActiveProfileID(); activeID != "" && activeID != config.DefaultProfileID {
		if pDir, sPath, pathErr := host.ProfilePaths(activeID); pathErr == nil {
			hostMgr.SwitchProfilePaths(activeID, pDir, sPath)
		}
	}
	a.hostMgr = hostMgr
	hostMgr.SetStartHidden(store.AutoHideHost())
	otherInstancesRunning := hostMgr.HasOtherLiveInstances()
	_ = hostMgr.RegisterInstance("")

	chatStore, err := chat.Open(store.ChatStorePath())
	if err != nil {
		a.startupError = err.Error()
		return
	}
	a.chatStore = chatStore
	if !otherInstancesRunning {
		if err := a.chatStore.RecoverInterrupted(); err != nil {
			a.startupError = err.Error()
			return
		}
	}
	a.chatBridge = bridge.New(chatStore)
	a.chatBridge.SetOnUpdate(func(conversationID string) {
		if a.ctx != nil {
			runtime.EventsEmit(a.ctx, "chat:updated", conversationID)
		}
	})

	a.server = localserver.New(defaultServerAddress, store.TokenHash, store)
	if err := a.server.Start(); err != nil {
		a.startupError = err.Error()
		return
	}

	executor, cleanup, err := a.server.NewInProcessExecutor(ctx)
	if err != nil {
		a.startupError = err.Error()
		return
	}
	a.mcpCleanup = cleanup

	a.hostCtrl = a.chatBridge.AttachHost(hostMgr, store, executor, a.server.Approvals(), a.server.RecordToolActivity)
	a.hostCtrl.Start(ctx)

	go func() {
		if _, ok := a.hostMgr.TryAttachExisting(ctx); ok {
			_, _ = a.hostCtrl.Reconnect(ctx)
			return
		}
		_, _ = a.hostCtrl.Launch(ctx)
	}()
}

func (a *App) shutdown(_ context.Context) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if a.hostCtrl != nil {
		_ = a.hostCtrl.ShutdownHost(ctx)
	}
	if a.mcpCleanup != nil {
		a.mcpCleanup()
	}
	if a.server == nil {
		return
	}
	_ = a.server.Close(ctx)
}

func (a *App) GetSnapshot() Snapshot {
	snapshot := Snapshot{
		Service: ServiceStatus{
			URL:   "http://" + defaultServerAddress + "/mcp",
			Error: a.startupError,
		},
		Projects:         make([]config.Project, 0),
		Profiles:         make([]config.BrowserProfile, 0),
		ActiveProfileID:  config.DefaultProfileID,
		AutomationMode:   config.ModeAutomatic,
		PendingApprovals: make([]PendingApproval, 0),
		Provider:         ExtensionStatus{},
		Host:             a.GetHostStatus(),
		Usage:            chat.Usage{Tools: []chat.ToolUsage{}, Categories: []chat.CategoryUsage{}, Days: []chat.DayUsage{}, Models: []chat.ModelUsage{}, Accounts: []chat.AccountUsage{}},
	}
	if a.store != nil {
		snapshot.Projects = a.store.Projects()
		snapshot.Profiles = a.store.Profiles()
		snapshot.ActiveProfileID = a.store.ActiveProfileID()
		snapshot.TokenConfigured = a.store.HasToken()
		snapshot.AutomationMode = a.store.AutomationMode()
		snapshot.ToolCallLimit = a.store.ToolCallLimit()
		snapshot.AutoHideHost = a.store.AutoHideHost()
	}
	if a.chatStore != nil {
		snapshot.Usage = a.chatStore.Usage(7)
	}
	if snapshot.Host.State == host.StateReady {
		snapshot.Provider.Connected = true
		snapshot.Provider.LastSeen = snapshot.Host.LastSeen
	}
	if a.server != nil {
		snapshot.ToolCount = a.server.ToolCount()
		snapshot.Service.Running = a.server.Running()
		if a.server.Running() {
			snapshot.Service.URL = a.server.MCPURL()
			lastSeen := a.server.ExtensionLastSeen()
			if !lastSeen.IsZero() {
				snapshot.Extension.LastSeen = lastSeen.Format(time.RFC3339)
				snapshot.Extension.Connected = time.Since(lastSeen) <= 45*time.Second
			}
		}
		tool, activityTime := a.server.ToolActivity()
		if tool != "" {
			snapshot.Activity.Tool = tool
			snapshot.Activity.Time = activityTime.Format(time.RFC3339)
		}
		pending := a.server.PendingApprovals()
		sort.Slice(pending, func(i, j int) bool { return pending[i].CreatedAt.Before(pending[j].CreatedAt) })
		for _, request := range pending {
			snapshot.PendingApprovals = append(snapshot.PendingApprovals, PendingApproval{
				ID: request.ID, Tool: request.Tool, Summary: request.Summary,
				CreatedAt: request.CreatedAt.Format(time.RFC3339), ExpiresAt: request.ExpiresAt.Format(time.RFC3339),
			})
		}
	}
	return snapshot
}

func (a *App) AddProject() (*config.Project, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	selected, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择要授权的本地项目目录",
	})
	if err != nil {
		return nil, err
	}
	if selected == "" {
		return nil, nil
	}
	project, err := a.store.AddProject(selected)
	if err != nil {
		return nil, err
	}
	return &project, nil
}

func (a *App) RemoveProject(id string) error {
	if err := a.ready(); err != nil {
		return err
	}
	return a.store.RemoveProject(id)
}

func (a *App) ListConversations(projectID string) (chat.List, error) {
	if err := a.projectReady(projectID); err != nil {
		return chat.List{Active: []chat.Summary{}, Archived: []chat.Summary{}}, err
	}
	return a.chatStore.List(projectID), nil
}

func (a *App) CreateConversation(projectID string) (chat.Conversation, error) {
	if err := a.projectReady(projectID); err != nil {
		return chat.Conversation{}, err
	}
	conversation, err := a.chatStore.Create(projectID, "gemini")
	if err != nil {
		return chat.Conversation{}, err
	}
	return conversation, nil
}

func (a *App) GetConversation(id string) (chat.Conversation, error) {
	if a.chatStore == nil {
		return chat.Conversation{}, errors.New("会话存储未就绪")
	}
	return a.chatStore.Get(id)
}

func (a *App) ArchiveConversation(id string) error {
	if a.chatStore == nil {
		return errors.New("会话存储未就绪")
	}
	return a.chatStore.Archive(id)
}

func (a *App) RestoreConversation(id string) (chat.Conversation, error) {
	if a.chatStore == nil {
		return chat.Conversation{}, errors.New("会话存储未就绪")
	}
	restored, err := a.chatStore.Restore(id)
	if err != nil {
		return chat.Conversation{}, err
	}
	return restored, nil
}

func (a *App) ClearConversations(projectID string) (int, error) {
	if err := a.projectReady(projectID); err != nil {
		return 0, err
	}
	return a.chatStore.Clear(projectID)
}

func (a *App) SendChatMessage(conversationID, content string) error {
	if a.chatBridge == nil {
		return errors.New("网页对话桥接未就绪")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return errors.New("消息不能为空")
	}
	if len(content) > 100000 {
		return errors.New("单条消息不能超过 100000 字节")
	}
	conversation, err := a.chatStore.Get(conversationID)
	if err != nil {
		return err
	}
	if _, ok := a.store.Project(conversation.ProjectID); !ok {
		return errors.New("项目授权已移除")
	}
	_, err = a.chatBridge.Send(conversationID, content)
	return err
}

func (a *App) projectReady(projectID string) error {
	if err := a.ready(); err != nil {
		return err
	}
	if a.chatStore == nil {
		return errors.New("会话存储未就绪")
	}
	if _, ok := a.store.Project(projectID); !ok {
		return errors.New("项目不存在或授权已移除")
	}
	return nil
}

func (a *App) TidyConversations(projectID string) (int, error) {
	if err := a.projectReady(projectID); err != nil {
		return 0, err
	}
	removed, err := a.chatStore.DeleteEmpty(projectID)
	if err != nil {
		return 0, err
	}
	return removed, nil
}

func (a *App) GenerateToken() (string, error) {
	if err := a.ready(); err != nil {
		return "", err
	}
	token, hash, err := auth.GenerateToken()
	if err != nil {
		return "", err
	}
	if err := a.store.SetTokenHash(hash); err != nil {
		return "", err
	}
	return token, nil
}

func (a *App) SetAutomationMode(mode string) error {
	if err := a.ready(); err != nil {
		return err
	}
	return a.store.SetAutomationMode(mode)
}

func (a *App) SetToolCallLimit(limit int) error {
	if err := a.ready(); err != nil {
		return err
	}
	return a.store.SetToolCallLimit(limit)
}

func (a *App) ResolveApproval(id string, approved bool) error {
	if a.server == nil {
		return errors.New("本地服务未启动")
	}
	return a.server.ResolveApproval(id, approved)
}

func (a *App) LaunchGeminiHost() (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateError, Error: "宿主控制器未就绪"}, errors.New("宿主控制器未就绪")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hostCtrl.Launch(ctx)
}

func (a *App) ReconnectGeminiHost() (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateError, Error: "宿主控制器未就绪"}, errors.New("宿主控制器未就绪")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hostCtrl.Reconnect(ctx)
}

func (a *App) FocusGeminiWindow() error {
	if a.hostMgr == nil {
		return errors.New("宿主管理器未就绪")
	}
	if err := a.hostMgr.FocusWindow(); err != nil {
		return err
	}
	a.hostMgr.SetUserVisible(true)
	return nil
}

func (a *App) HideGeminiWindow() error {
	if a.hostMgr == nil {
		return errors.New("宿主管理器未就绪")
	}
	return a.hostMgr.HideWindow()
}

func (a *App) SetAutoHideHost(enabled bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	if err := a.store.SetAutoHideHost(enabled); err != nil {
		return err
	}
	if a.hostMgr != nil {
		a.hostMgr.SetStartHidden(enabled)
		if enabled {
			a.hostMgr.SetUserVisible(false)
			if a.hostMgr.Status().State == host.StateReady {
				_ = a.hostMgr.HideWindow()
			}
		}
	}
	return nil
}

func (a *App) GetHostStatus() host.Status {
	if a.hostMgr == nil {
		return host.Status{State: host.StateStopped, Models: []host.ModelOption{}}
	}
	return a.hostMgr.Status()
}

func (a *App) RefreshHostMetadata() (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped, Models: []host.ModelOption{}}, errors.New("宿主控制器未就绪")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hostCtrl.RefreshMetadata(ctx)
}

func (a *App) SwitchGeminiModel(modelName string) (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped, Models: []host.ModelOption{}, ThinkingLevels: []host.ModelOption{}}, errors.New("宿主控制器未就绪")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hostCtrl.SwitchModel(ctx, modelName)
}

func (a *App) SwitchGeminiThinkingLevel(level string) (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped, Models: []host.ModelOption{}, ThinkingLevels: []host.ModelOption{}}, errors.New("宿主控制器未就绪")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	return a.hostCtrl.SwitchThinkingLevel(ctx, level)
}

func (a *App) StopGeneration(conversationID string) error {
	if a.hostCtrl == nil {
		if a.chatStore == nil {
			return errors.New("会话存储未就绪")
		}
		return a.chatStore.CancelActive(conversationID)
	}
	return a.hostCtrl.CancelConversation(conversationID)
}

func (a *App) RenameConversation(conversationID, title string) (chat.Conversation, error) {
	if a.chatStore == nil {
		return chat.Conversation{}, errors.New("会话存储未就绪")
	}
	return a.chatStore.Rename(conversationID, title)
}

func (a *App) ForkConversation(conversationID, messageID string) (chat.Conversation, error) {
	if a.chatStore == nil {
		return chat.Conversation{}, errors.New("会话存储未就绪")
	}
	forked, err := a.chatStore.Fork(conversationID, messageID)
	if err != nil {
		return chat.Conversation{}, err
	}
	return forked, nil
}

func (a *App) RegenerateMessage(conversationID string) (chat.Conversation, error) {
	if a.chatBridge == nil || a.chatStore == nil {
		return chat.Conversation{}, errors.New("网页对话桥接未就绪")
	}
	if a.hostCtrl != nil {
		_ = a.hostCtrl.CancelConversation(conversationID)
	}
	prompt, updated, err := a.chatStore.PrepareRegenerate(conversationID)
	if err != nil {
		return chat.Conversation{}, err
	}
	if _, err := a.chatBridge.EnqueueExisting(conversationID, prompt); err != nil {
		return chat.Conversation{}, err
	}
	return updated, nil
}

func (a *App) EditAndResendMessage(conversationID, messageID, content string) (chat.Conversation, error) {
	if a.chatBridge == nil || a.chatStore == nil {
		return chat.Conversation{}, errors.New("网页对话桥接未就绪")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return chat.Conversation{}, errors.New("消息不能为空")
	}
	if len(content) > 100000 {
		return chat.Conversation{}, errors.New("单条消息不能超过 100000 字节")
	}
	if a.hostCtrl != nil {
		_ = a.hostCtrl.CancelConversation(conversationID)
	}
	updated, err := a.chatStore.EditUserMessage(conversationID, messageID, content)
	if err != nil {
		return chat.Conversation{}, err
	}
	if _, err := a.chatBridge.EnqueueExisting(conversationID, content); err != nil {
		return chat.Conversation{}, err
	}
	return updated, nil
}

func (a *App) CopyText(text string) error {
	return runtime.ClipboardSetText(a.ctx, text)
}

func (a *App) SelectGeminiOption(conversationID, optionLabel string) (chat.Conversation, error) {
	if a.chatBridge == nil || a.chatStore == nil {
		return chat.Conversation{}, errors.New("网页对话桥接未就绪")
	}
	optionLabel = strings.TrimSpace(optionLabel)
	if optionLabel == "" {
		return chat.Conversation{}, errors.New("选项内容不能为空")
	}
	conversation, err := a.chatStore.Get(conversationID)
	if err != nil {
		return chat.Conversation{}, err
	}
	if _, ok := a.store.Project(conversation.ProjectID); !ok {
		return chat.Conversation{}, errors.New("项目授权已移除")
	}
	if _, err := a.chatBridge.SendOption(conversationID, optionLabel); err != nil {
		return chat.Conversation{}, err
	}
	return a.chatStore.Get(conversationID)
}

func (a *App) PickAndUploadFiles() ([]string, error) {
	if a.hostCtrl == nil {
		return nil, errors.New("宿主控制器未就绪")
	}
	files, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择要上传到 Gemini 的文件",
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return []string{}, nil
	}
	return a.hostCtrl.UploadFiles(a.opContext(), files, false, "")
}

func (a *App) UploadPastedFiles(names, base64Contents []string) ([]string, error) {
	if a.hostCtrl == nil {
		return nil, errors.New("宿主控制器未就绪")
	}
	if len(names) == 0 || len(names) != len(base64Contents) {
		return nil, errors.New("粘贴的文件数据无效")
	}
	tempDir, err := os.MkdirTemp("", "webegg-paste-*")
	if err != nil {
		return nil, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(tempDir)
		}
	}()

	const maxPastedFileSize = 25 << 20
	paths := make([]string, 0, len(names))
	nameReplacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	for i, rawName := range names {
		encoded := strings.TrimSpace(base64Contents[i])
		if strings.HasPrefix(encoded, "data:") {
			if _, after, ok := strings.Cut(encoded, ","); ok {
				encoded = after
			}
		}
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, errors.New("无法解析粘贴的文件内容")
		}
		if len(data) == 0 {
			return nil, errors.New("粘贴的文件内容为空")
		}
		if len(data) > maxPastedFileSize {
			return nil, errors.New("单个粘贴文件不能超过 25MB")
		}
		cleanName := filepath.Base(strings.TrimSpace(rawName))
		if cleanName == "" || cleanName == "." || cleanName == ".." {
			cleanName = "pasted-file"
		}
		cleanName = nameReplacer.Replace(cleanName)
		fileDir := filepath.Join(tempDir, fmt.Sprint(i))
		if err := os.Mkdir(fileDir, 0o700); err != nil {
			return nil, err
		}
		target := filepath.Join(fileDir, cleanName)
		if err := os.WriteFile(target, data, 0o600); err != nil {
			return nil, err
		}
		paths = append(paths, target)
	}
	cleanupOnErr = false
	return a.hostCtrl.UploadFiles(a.opContext(), paths, false, tempDir)
}

func (a *App) PickAndImportCodeFolder() ([]string, error) {
	if a.hostCtrl == nil {
		return nil, errors.New("宿主控制器未就绪")
	}
	dir, err := runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "选择要导入到 Gemini 的代码文件夹",
	})
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return []string{}, nil
	}
	return a.hostCtrl.ImportCodeFolder(a.opContext(), dir)
}

func (a *App) ImportCodeFromGitHub(repoURL string) ([]string, error) {
	if a.hostCtrl == nil {
		return nil, errors.New("宿主控制器未就绪")
	}
	return a.hostCtrl.ImportCodeFromGitHub(a.opContext(), repoURL)
}

func (a *App) UploadProjectFiles(projectID string, relPaths []string) ([]string, error) {
	if err := a.projectReady(projectID); err != nil {
		return nil, err
	}
	if a.hostCtrl == nil {
		return nil, errors.New("宿主控制器未就绪")
	}
	project, ok := a.store.Project(projectID)
	if !ok {
		return nil, errors.New("项目不存在")
	}
	rootClean := filepath.Clean(project.Path)
	resolved := make([]string, 0, len(relPaths))
	for _, rel := range relPaths {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		joined := filepath.Clean(filepath.Join(rootClean, filepath.FromSlash(rel)))
		relCheck, err := filepath.Rel(rootClean, joined)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return nil, errors.New("拒绝访问项目目录之外的文件")
		}
		info, err := os.Stat(joined)
		if err != nil || info.IsDir() {
			continue
		}
		resolved = append(resolved, joined)
	}
	if len(resolved) == 0 {
		return nil, errors.New("未找到可上传的项目文件")
	}
	return a.hostCtrl.UploadFiles(a.opContext(), resolved, false, "")
}

func (a *App) ListProjectFiles(projectID, query string) ([]string, error) {
	if err := a.projectReady(projectID); err != nil {
		return []string{}, err
	}
	project, ok := a.store.Project(projectID)
	if !ok {
		return []string{}, nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "dist": true, "build": true,
		"bin": true, "out": true, "vendor": true, ".next": true, "__pycache__": true,
	}
	var results []string
	errStop := errors.New("limit_reached")
	_ = filepath.WalkDir(project.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != project.Path && skipDirs[strings.ToLower(d.Name())] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(project.Path, path)
		if err != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if q == "" || strings.Contains(strings.ToLower(slash), q) {
			results = append(results, slash)
			if len(results) >= 40 {
				return errStop
			}
		}
		return nil
	})
	return results, nil
}

func (a *App) ClearGeminiAttachments() error {
	if a.hostCtrl == nil {
		return nil
	}
	return a.hostCtrl.ClearAttachments(a.opContext())
}

func (a *App) ToggleGeminiWebTool(name string) (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped}, errors.New("宿主控制器未就绪")
	}
	return a.hostCtrl.ToggleWebTool(a.opContext(), name)
}

func (a *App) SyncGeminiConversation(conversationID string) error {
	if a.hostCtrl == nil || conversationID == "" {
		return nil
	}
	return a.hostCtrl.SyncConversation(a.opContext(), conversationID)
}

func (a *App) QueryQuota() (QuotaReport, error) {
	report := QuotaReport{
		Models: []chat.ModelUsage{},
	}
	st := a.GetHostStatus()
	if a.hostCtrl != nil {
		var err error
		st, err = a.hostCtrl.QueryQuota(a.opContext())
		if err != nil {
			return report, err
		}
	}
	report.AccountEmail = st.AccountEmail
	report.CurrentModel = st.CurrentModel
	report.Quota = st.Quota
	if a.chatStore != nil {
		usage := a.chatStore.Usage(7)
		report.Models = usage.Models
		report.AccountUsage = a.chatStore.AccountWindowUsage(st.AccountEmail)
	}
	return report, nil
}

func (a *App) SignOutGemini() (host.Status, error) {
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped}, errors.New("宿主控制器未就绪")
	}
	return a.hostCtrl.SignOut(a.opContext())
}

func (a *App) CreateAndSwitchProfile(name string) (host.Status, error) {
	if err := a.ready(); err != nil {
		return host.Status{State: host.StateStopped}, err
	}
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped}, errors.New("宿主控制器未就绪")
	}
	profile, err := a.store.CreateProfile(name)
	if err != nil {
		return a.GetHostStatus(), err
	}
	return a.hostCtrl.SwitchProfile(a.opContext(), profile.ID)
}

func (a *App) SwitchProfile(profileID string) (host.Status, error) {
	if err := a.ready(); err != nil {
		return host.Status{State: host.StateStopped}, err
	}
	if a.hostCtrl == nil {
		return host.Status{State: host.StateStopped}, errors.New("宿主控制器未就绪")
	}
	return a.hostCtrl.SwitchProfile(a.opContext(), profileID)
}

func (a *App) RenameProfile(profileID, name string) error {
	if err := a.ready(); err != nil {
		return err
	}
	return a.store.RenameProfile(profileID, name)
}

func (a *App) DeleteProfile(profileID string) error {
	if err := a.ready(); err != nil {
		return err
	}
	wasActive := a.store.ActiveProfileID() == profileID
	if err := a.store.DeleteProfile(profileID); err != nil {
		return err
	}
	if wasActive && a.hostCtrl != nil {
		_, err := a.hostCtrl.SwitchProfile(a.opContext(), config.DefaultProfileID)
		return err
	}
	return nil
}

func (a *App) opContext() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a *App) ready() error {
	if a.store == nil {
		if a.startupError != "" {
			return errors.New(a.startupError)
		}
		return errors.New("应用尚未就绪")
	}
	return nil
}
