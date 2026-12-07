package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	GeminiAppURL = "https://gemini.google.com/app"

	StateStopped    = "stopped"
	StateLaunching  = "launching"
	StateNeedsLogin = "needs_login"
	StateReady      = "ready"
	StateError      = "error"
)

var ErrNoBrowserFound = errors.New("未在本机找到 Chrome 或 Microsoft Edge 浏览器")

type ModelOption struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Selected    bool   `json:"selected"`
}

type QuotaInfo struct {
	Plan      string `json:"plan,omitempty"`
	Status    string `json:"status,omitempty"`
	Notice    string `json:"notice,omitempty"`
	ResetAt   string `json:"resetAt,omitempty"`
	CheckedAt string `json:"checkedAt,omitempty"`
}

type WebToolOption struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
}

type Status struct {
	State        string          `json:"state"`
	Error        string          `json:"error,omitempty"`
	ProfileID    string          `json:"profileId,omitempty"`
	BrowserPath  string          `json:"browserPath,omitempty"`
	ProfileDir   string          `json:"profileDir,omitempty"`
	Port         int             `json:"port,omitempty"`
	PID          int             `json:"pid,omitempty"`
	URL          string          `json:"url,omitempty"`
	LastSeen     string          `json:"lastSeen,omitempty"`
	Hidden       bool            `json:"hidden"`
	AccountEmail string          `json:"accountEmail,omitempty"`
	CurrentModel string          `json:"currentModel,omitempty"`
	Models       []ModelOption   `json:"models,omitempty"`
	Quota        QuotaInfo       `json:"quota"`
	WebTools     []WebToolOption `json:"webTools,omitempty"`
	Attachments  []string        `json:"attachments,omitempty"`
}

type HostState struct {
	PID         int    `json:"pid"`
	Port        int    `json:"port"`
	BrowserPath string `json:"browserPath"`
	ProfileDir  string `json:"profileDir"`
}

type Manager struct {
	mu           sync.RWMutex
	status       Status
	hwnd         uintptr
	statePath    string
	profileDir   string
	instancesDir string
	selfPID      int
	isAliveFn    func(int) bool
	onStatusFunc func(Status)
}

func NewManager() (*Manager, error) {
	statePath, err := DefaultStatePath()
	if err != nil {
		return nil, err
	}
	profileDir, err := DefaultProfileDir()
	if err != nil {
		return nil, err
	}
	return &Manager{
		status: Status{
			State:       StateStopped,
			ProfileID:   "default",
			ProfileDir:  profileDir,
			Models:      []ModelOption{},
			WebTools:    []WebToolOption{},
			Attachments: []string{},
		},
		statePath:    statePath,
		profileDir:   profileDir,
		instancesDir: filepath.Join(filepath.Dir(statePath), "instances"),
		selfPID:      os.Getpid(),
	}, nil
}

func (m *Manager) OnStatusChange(fn func(Status)) {
	m.mu.Lock()
	m.onStatusFunc = fn
	m.mu.Unlock()
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneStatus(m.status)
}

func cloneStatus(src Status) Status {
	status := src
	if len(src.Models) > 0 {
		status.Models = append([]ModelOption(nil), src.Models...)
	} else {
		status.Models = []ModelOption{}
	}
	if len(src.WebTools) > 0 {
		status.WebTools = append([]WebToolOption(nil), src.WebTools...)
	} else {
		status.WebTools = []WebToolOption{}
	}
	if len(src.Attachments) > 0 {
		status.Attachments = append([]string(nil), src.Attachments...)
	} else {
		status.Attachments = []string{}
	}
	return status
}

func (m *Manager) SwitchProfilePaths(profileID, profileDir, statePath string) {
	if profileID == "" {
		profileID = "default"
	}
	instancesDir := filepath.Join(filepath.Dir(statePath), "instances")
	if profileID != "default" {
		instancesDir = filepath.Join(filepath.Dir(statePath), "instances-"+profileID)
	}
	m.mu.Lock()
	m.profileDir = profileDir
	m.statePath = statePath
	m.instancesDir = instancesDir
	m.hwnd = 0
	m.status = Status{
		State:       StateStopped,
		ProfileID:   profileID,
		ProfileDir:  profileDir,
		Models:      []ModelOption{},
		WebTools:    []WebToolOption{},
		Attachments: []string{},
	}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()
	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) SetQuota(q QuotaInfo) {
	m.mu.Lock()
	if q.Plan == "" {
		q.Plan = m.status.Quota.Plan
	}
	changed := m.status.Quota != q
	if changed {
		m.status.Quota = q
	}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()
	if changed && fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) SetWebTools(tools []WebToolOption) {
	if tools == nil {
		return
	}
	m.mu.Lock()
	m.status.WebTools = append([]WebToolOption(nil), tools...)
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()
	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) SetAttachments(names []string) {
	m.mu.Lock()
	if names == nil {
		names = []string{}
	}
	m.status.Attachments = append([]string(nil), names...)
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()
	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) ClearAccountMetadata() {
	m.mu.Lock()
	m.status.AccountEmail = ""
	m.status.CurrentModel = ""
	m.status.Models = []ModelOption{}
	m.status.Quota = QuotaInfo{}
	m.status.WebTools = []WebToolOption{}
	m.status.Attachments = []string{}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()
	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) SetMetadata(accountEmail, currentModel string, models []ModelOption) {
	m.mu.Lock()
	changed := false
	if accountEmail != "" && m.status.AccountEmail != accountEmail {
		m.status.AccountEmail = accountEmail
		changed = true
	}
	if currentModel != "" && m.status.CurrentModel != currentModel {
		m.status.CurrentModel = currentModel
		changed = true
	}
	if models != nil {
		copied := make([]ModelOption, len(models))
		copy(copied, models)
		m.status.Models = copied
		changed = true
	}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()

	if changed && fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) SetState(state, errMsg, pageURL string) {
	m.mu.Lock()
	m.status.State = state
	m.status.Error = errMsg
	if pageURL != "" {
		m.status.URL = pageURL
	}
	if state == StateStopped || state == StateError {
		m.status.Hidden = false
		m.hwnd = 0
	}
	if state == StateReady || state == StateNeedsLogin {
		m.status.LastSeen = time.Now().UTC().Format(time.RFC3339)
	}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()

	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) setHidden(hidden bool, hwnd uintptr) {
	m.mu.Lock()
	m.status.Hidden = hidden
	if hwnd != 0 {
		m.hwnd = hwnd
	}
	fn := m.onStatusFunc
	snapshot := cloneStatus(m.status)
	m.mu.Unlock()

	if fn != nil {
		fn(snapshot)
	}
}

func (m *Manager) updateHostInfo(state HostState) {
	m.mu.Lock()
	m.status.BrowserPath = state.BrowserPath
	m.status.ProfileDir = state.ProfileDir
	m.status.Port = state.Port
	m.status.PID = state.PID
	m.mu.Unlock()
}

func BuildLaunchArgs(profileDir string, port int) []string {
	return []string{
		"--app=" + GeminiAppURL,
		"--user-data-dir=" + profileDir,
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--remote-debugging-address=127.0.0.1",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
	}
}

func AllocateFreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("分配调试端口: %w", err)
	}
	defer listener.Close()
	tcpAddr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("无法解析本地监听端口")
	}
	return tcpAddr.Port, nil
}

func ProbeCDP(ctx context.Context, port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/json/list", port), nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var targets []json.RawMessage
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return false
	}
	return true
}

func SaveHostState(path string, state HostState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func LoadHostState(path string) (HostState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return HostState{}, err
	}
	var state HostState
	if err := json.Unmarshal(data, &state); err != nil {
		return HostState{}, err
	}
	return state, nil
}

func ResolveBrowserFromCandidates(candidates []string, statFn func(string) (os.FileInfo, error)) (string, error) {
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		info, err := statFn(candidate)
		if err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", ErrNoBrowserFound
}
