//go:build windows

package host

import (
	"errors"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows         = user32.NewProc("EnumWindows")
	procGetWindowThreadPID  = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW      = user32.NewProc("GetWindowTextW")
	procGetClassNameW       = user32.NewProc("GetClassNameW")
	procIsWindow            = user32.NewProc("IsWindow")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procIsIconic            = user32.NewProc("IsIconic")
	procShowWindow          = user32.NewProc("ShowWindow")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procBringWindowToTop    = user32.NewProc("BringWindowToTop")
	procGetForegroundWindow = user32.NewProc("GetForegroundWindow")
	procAttachThreadInput   = user32.NewProc("AttachThreadInput")
	procPostMessageW        = user32.NewProc("PostMessageW")
)

const (
	swHide           = 0
	swShow           = 5
	swRestore        = 9
	swShowNoActivate = 4
	wmClose          = 0x0010
)

func IsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	var exitCode uint32
	if err := windows.GetExitCodeProcess(handle, &exitCode); err != nil {
		return false
	}
	const stillActive = 259
	return exitCode == stillActive
}

func isValidWindow(hwnd windows.HWND) bool {
	if hwnd == 0 {
		return false
	}
	ret, _, _ := procIsWindow.Call(uintptr(hwnd))
	return ret != 0
}

func FindGeminiHWND(pid int, cached uintptr) (windows.HWND, error) {
	if cached != 0 {
		w := windows.HWND(cached)
		if isValidWindow(w) {
			return w, nil
		}
	}

	var visiblePIDMatch windows.HWND
	var visibleTitleMatch windows.HWND
	var hiddenPIDMatch windows.HWND
	var hiddenTitleMatch windows.HWND

	callback := syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		w := windows.HWND(hwnd)
		className := getWindowClassName(w)
		if className != "Chrome_WidgetWin_1" {
			return 1
		}
		title := getWindowTitle(w)
		if title == "" {
			return 1
		}

		var winPID uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
		visible := isWindowVisible(w)

		if pid > 0 && winPID == uint32(pid) {
			if visible {
				visiblePIDMatch = w
				return 0
			}
			if hiddenPIDMatch == 0 {
				hiddenPIDMatch = w
			}
		}
		if isGeminiBrowserTitle(title) {
			if visible && visibleTitleMatch == 0 {
				visibleTitleMatch = w
			} else if !visible && hiddenTitleMatch == 0 {
				hiddenTitleMatch = w
			}
		}
		return 1
	})

	procEnumWindows.Call(callback, 0)

	switch {
	case visiblePIDMatch != 0:
		return visiblePIDMatch, nil
	case hiddenPIDMatch != 0:
		return hiddenPIDMatch, nil
	case visibleTitleMatch != 0:
		return visibleTitleMatch, nil
	case hiddenTitleMatch != 0:
		return hiddenTitleMatch, nil
	default:
		return 0, errors.New("未找到可控制的 Gemini 浏览器窗口")
	}
}

func FocusGeminiWindow(pid int, cached uintptr) (uintptr, error) {
	hwnd, err := FindGeminiHWND(pid, cached)
	if err != nil {
		return 0, err
	}
	if !isValidWindow(hwnd) {
		return 0, errors.New("目标 Gemini 窗口已关闭")
	}

	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 {
		procShowWindow.Call(uintptr(hwnd), swRestore)
	} else {
		procShowWindow.Call(uintptr(hwnd), swShow)
	}

	fg, _, _ := procGetForegroundWindow.Call()
	var fgThread uintptr
	if fg != 0 {
		fgThread, _, _ = procGetWindowThreadPID.Call(fg, 0)
	}
	targetThread, _, _ := procGetWindowThreadPID.Call(uintptr(hwnd), 0)
	currentThread := uintptr(windows.GetCurrentThreadId())

	if fgThread != 0 && fgThread != currentThread {
		procAttachThreadInput.Call(currentThread, fgThread, 1)
		defer procAttachThreadInput.Call(currentThread, fgThread, 0)
	}
	if targetThread != 0 && targetThread != currentThread {
		procAttachThreadInput.Call(currentThread, targetThread, 1)
		defer procAttachThreadInput.Call(currentThread, targetThread, 0)
	}

	procBringWindowToTop.Call(uintptr(hwnd))
	procSetForegroundWindow.Call(uintptr(hwnd))
	return uintptr(hwnd), nil
}

func HideGeminiWindow(pid int, cached uintptr) (uintptr, error) {
	hwnd, err := FindGeminiHWND(pid, cached)
	if err != nil {
		return 0, err
	}
	if !isValidWindow(hwnd) {
		return 0, errors.New("目标 Gemini 窗口已关闭")
	}
	// Restore non-minimized geometry first without activating so Chromium keeps layout dimensions when hidden.
	if iconic, _, _ := procIsIconic.Call(uintptr(hwnd)); iconic != 0 {
		procShowWindow.Call(uintptr(hwnd), swShowNoActivate)
	}
	procShowWindow.Call(uintptr(hwnd), swHide)
	return uintptr(hwnd), nil
}

func CloseGeminiWindow(pid int, cached uintptr) error {
	hwnd, err := FindGeminiHWND(pid, cached)
	if err != nil {
		return err
	}
	if !isValidWindow(hwnd) {
		return nil
	}
	procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
	return nil
}

func isWindowVisible(hwnd windows.HWND) bool {
	ret, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	return ret != 0
}

func getWindowTitle(hwnd windows.HWND) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func getWindowClassName(hwnd windows.HWND) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

func isGeminiBrowserTitle(title string) bool {
	lower := strings.ToLower(strings.TrimSpace(title))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "gemini") ||
		strings.Contains(lower, "accounts.google.com") ||
		strings.Contains(lower, "myaccount.google.com") ||
		strings.Contains(lower, "gds.google.com") ||
		strings.Contains(lower, "sign in - google") ||
		strings.Contains(lower, "google account") ||
		strings.Contains(lower, "google 账号") ||
		strings.Contains(lower, "登录 - google")
}
