//go:build windows

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func DefaultLocalAppDataDir() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("定位 LOCALAPPDATA 目录: %w", err)
		}
		localAppData = cacheDir
	}
	return filepath.Join(localAppData, "WebEgg"), nil
}

func DefaultProfileDir() (string, error) {
	base, err := DefaultLocalAppDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "gemini-cdp-profile"), nil
}

func DefaultStatePath() (string, error) {
	base, err := DefaultLocalAppDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "host-state.json"), nil
}

func ProfilePaths(profileID string) (string, string, error) {
	if profileID == "" || profileID == "default" {
		profileDir, err := DefaultProfileDir()
		if err != nil {
			return "", "", err
		}
		statePath, err := DefaultStatePath()
		if err != nil {
			return "", "", err
		}
		return profileDir, statePath, nil
	}
	for _, r := range profileID {
		isSafe := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
		if !isSafe {
			return "", "", errors.New("账号配置 ID 包含非法字符")
		}
	}
	base, err := DefaultLocalAppDataDir()
	if err != nil {
		return "", "", err
	}
	profilesRoot := filepath.Join(base, "profiles")
	return filepath.Join(profilesRoot, profileID), filepath.Join(profilesRoot, profileID+"-state.json"), nil
}

func BrowserCandidates() []string {
	programFiles := os.Getenv("ProgramFiles")
	programFilesX86 := os.Getenv("ProgramFiles(x86)")
	localAppData := os.Getenv("LOCALAPPDATA")

	var candidates []string
	if programFiles != "" {
		candidates = append(candidates, filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if programFilesX86 != "" {
		candidates = append(candidates, filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if localAppData != "" {
		candidates = append(candidates, filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"))
	}
	if programFilesX86 != "" {
		candidates = append(candidates, filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	if programFiles != "" {
		candidates = append(candidates, filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"))
	}
	return candidates
}

func DetectBrowser() (string, error) {
	return ResolveBrowserFromCandidates(BrowserCandidates(), os.Stat)
}

func (m *Manager) TryAttachExisting(ctx context.Context) (HostState, bool) {
	saved, err := LoadHostState(m.statePath)
	if err != nil || saved.Port <= 0 {
		return HostState{}, false
	}
	if !ProbeCDP(ctx, saved.Port) {
		return HostState{}, false
	}
	if saved.ProfileDir == "" {
		saved.ProfileDir = m.profileDir
	}
	m.updateHostInfo(saved)
	return saved, true
}

func (m *Manager) EnsureRunning(ctx context.Context) (HostState, error) {
	if saved, ok := m.TryAttachExisting(ctx); ok {
		return saved, nil
	}

	m.SetState(StateLaunching, "", "")

	browserPath, err := DetectBrowser()
	if err != nil {
		m.SetState(StateError, err.Error(), "")
		return HostState{}, err
	}
	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		err = fmt.Errorf("创建浏览器配置目录: %w", err)
		m.SetState(StateError, err.Error(), "")
		return HostState{}, err
	}

	port, err := AllocateFreePort()
	if err != nil {
		m.SetState(StateError, err.Error(), "")
		return HostState{}, err
	}

	startHidden := m.StartHidden()
	args := BuildLaunchArgsWithOptions(m.profileDir, port, startHidden)
	cmd := exec.Command(browserPath, args...)
	if startHidden {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
	if err := cmd.Start(); err != nil {
		err = fmt.Errorf("启动浏览器宿主失败: %w", err)
		m.SetState(StateError, err.Error(), "")
		return HostState{}, err
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		_ = cmd.Process.Release()
	}

	state := HostState{
		PID:         pid,
		Port:        port,
		BrowserPath: browserPath,
		ProfileDir:  m.profileDir,
	}
	if err := SaveHostState(m.statePath, state); err != nil {
		err = fmt.Errorf("保存宿主状态失败: %w", err)
		m.SetState(StateError, err.Error(), "")
		return HostState{}, err
	}
	m.updateHostInfo(state)

	earlyHidden := false
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			m.SetState(StateError, ctx.Err().Error(), "")
			return HostState{}, ctx.Err()
		}
		if startHidden && !earlyHidden && pid > 0 {
			if hwnd, hideErr := HideGeminiWindow(pid, 0); hideErr == nil {
				earlyHidden = true
				m.setHidden(true, hwnd)
			}
		}
		if ProbeCDP(ctx, port) {
			if startHidden && !earlyHidden && pid > 0 {
				if hwnd, hideErr := HideGeminiWindow(pid, 0); hideErr == nil {
					m.setHidden(true, hwnd)
				}
			}
			return state, nil
		}
		select {
		case <-ctx.Done():
			m.SetState(StateError, ctx.Err().Error(), "")
			return HostState{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}

	err = errors.New("浏览器已启动，但调试端口未在 15 秒内就绪（请关闭使用相同配置目录的旧实例后重试）")
	m.SetState(StateError, err.Error(), "")
	return HostState{}, err
}

func (m *Manager) FocusWindow() error {
	m.mu.RLock()
	pid := m.status.PID
	cached := m.hwnd
	m.mu.RUnlock()

	hwnd, err := FocusGeminiWindow(pid, cached)
	if err != nil {
		return err
	}
	m.setHidden(false, hwnd)
	return nil
}

func (m *Manager) HideWindow() error {
	m.SetUserVisible(false)
	m.mu.RLock()
	pid := m.status.PID
	cached := m.hwnd
	m.mu.RUnlock()

	hwnd, err := HideGeminiWindow(pid, cached)
	if err != nil {
		return err
	}
	m.setHidden(true, hwnd)
	return nil
}

func (m *Manager) CloseHost(ctx context.Context, closeTarget func(context.Context) error, closeCDP func(context.Context) error) error {
	_ = m.UnregisterInstance()
	if m.HasOtherLiveInstances() {
		if closeTarget != nil {
			_ = closeTarget(ctx)
		}
		m.SetState(StateStopped, "", "")
		return nil
	}

	m.mu.RLock()
	pid := m.status.PID
	port := m.status.Port
	cached := m.hwnd
	m.mu.RUnlock()

	if closeCDP != nil {
		_ = closeCDP(ctx)
	}

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if (port <= 0 || !ProbeCDP(ctx, port)) && (pid <= 0 || !IsProcessAlive(pid)) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	if (port > 0 && ProbeCDP(ctx, port)) || (pid > 0 && IsProcessAlive(pid)) {
		_ = CloseGeminiWindow(pid, cached)
		waitDeadline := time.Now().Add(1200 * time.Millisecond)
		for time.Now().Before(waitDeadline) {
			if (port <= 0 || !ProbeCDP(ctx, port)) && (pid <= 0 || !IsProcessAlive(pid)) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	_ = os.Remove(m.statePath)
	m.SetState(StateStopped, "", "")
	return nil
}
