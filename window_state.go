package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	windowStateFile     = "window-state.json"
	maxWindowStateBytes = 64 * 1024

	DefaultWindowWidth  = 1320
	DefaultWindowHeight = 880
	MinWindowWidth      = 1000
	MinWindowHeight     = 680
	MaxWindowWidth      = 7680
	MaxWindowHeight     = 4320

	DefaultSidebarWidth = 232
	MinSidebarWidth     = 190
	MaxSidebarWidth     = 340

	minSaneWindowCoord = -10000
	maxSaneWindowCoord = 10000
)

var (
	windowStateMu        sync.RWMutex
	detectSystemDarkMode = systemPrefersDark
)

// WindowState stores lightweight desktop UI geometry and startup theme preferences
// in <dataDir>/window-state.json so main.go can read it before acquiring the
// single-instance lock without touching library.db.
type WindowState struct {
	Theme        string `json:"theme"`
	Density      string `json:"density"`
	SidebarWidth int    `json:"sidebarWidth"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	X            int    `json:"x"`
	Y            int    `json:"y"`
	HasPos       bool   `json:"hasPos"`
	Maximized    bool   `json:"maximized"`
}

func DefaultWindowState() WindowState {
	return WindowState{
		Theme:        "system",
		Density:      "comfortable",
		SidebarWidth: DefaultSidebarWidth,
		Width:        DefaultWindowWidth,
		Height:       DefaultWindowHeight,
	}
}

func SanitizeWindowState(s WindowState) WindowState {
	switch strings.ToLower(strings.TrimSpace(s.Theme)) {
	case "light":
		s.Theme = "light"
	case "dark":
		s.Theme = "dark"
	default:
		s.Theme = "system"
	}

	switch strings.ToLower(strings.TrimSpace(s.Density)) {
	case "compact":
		s.Density = "compact"
	default:
		s.Density = "comfortable"
	}

	if s.SidebarWidth <= 0 {
		s.SidebarWidth = DefaultSidebarWidth
	} else {
		s.SidebarWidth = clampInt(s.SidebarWidth, MinSidebarWidth, MaxSidebarWidth)
	}

	if s.Width <= 0 {
		s.Width = DefaultWindowWidth
	} else {
		s.Width = clampInt(s.Width, MinWindowWidth, MaxWindowWidth)
	}

	if s.Height <= 0 {
		s.Height = DefaultWindowHeight
	} else {
		s.Height = clampInt(s.Height, MinWindowHeight, MaxWindowHeight)
	}

	if !s.HasPos || s.X < minSaneWindowCoord || s.X > maxSaneWindowCoord || s.Y < minSaneWindowCoord || s.Y > maxSaneWindowCoord {
		s.HasPos = false
		s.X = 0
		s.Y = 0
	}

	return s
}

// LoadWindowState reads and sanitizes <dataDir>/window-state.json without touching library.db.
// Missing or corrupted files gracefully fall back to DefaultWindowState().
func LoadWindowState(dataDir string) WindowState {
	windowStateMu.RLock()
	defer windowStateMu.RUnlock()
	return loadWindowStateUnlocked(dataDir)
}

func loadWindowStateUnlocked(dataDir string) WindowState {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return DefaultWindowState()
	}
	f, err := os.Open(filepath.Join(dir, windowStateFile))
	if err != nil {
		return DefaultWindowState()
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxWindowStateBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxWindowStateBytes {
		return DefaultWindowState()
	}
	var state WindowState
	if err := json.Unmarshal(data, &state); err != nil {
		return DefaultWindowState()
	}
	return SanitizeWindowState(state)
}

// SaveWindowState atomically writes sanitized state to <dataDir>/window-state.json
// using a temp file and rename in the same directory.
func SaveWindowState(dataDir string, state WindowState) error {
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	_, err := saveWindowStateUnlocked(dataDir, state)
	return err
}

// UpdateWindowState loads the current window state, applies mutate, sanitizes, and
// saves it atomically while holding the process-local window state lock.
func UpdateWindowState(dataDir string, mutate func(*WindowState)) (WindowState, error) {
	windowStateMu.Lock()
	defer windowStateMu.Unlock()
	state := loadWindowStateUnlocked(dataDir)
	if mutate != nil {
		mutate(&state)
	}
	return saveWindowStateUnlocked(dataDir, state)
}

func saveWindowStateUnlocked(dataDir string, state WindowState) (WindowState, error) {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		return DefaultWindowState(), errors.New("数据目录不能为空")
	}
	sanitized := SanitizeWindowState(state)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return sanitized, fmt.Errorf("无法创建数据目录：%w", err)
	}
	payload, err := json.MarshalIndent(sanitized, "", "  ")
	if err != nil {
		return sanitized, err
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, "window-state-*.tmp")
	if err != nil {
		return sanitized, fmt.Errorf("无法创建窗口状态临时文件：%w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return sanitized, fmt.Errorf("无法写入窗口状态：%w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return sanitized, fmt.Errorf("无法刷新窗口状态到磁盘：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return sanitized, fmt.Errorf("无法关闭窗口状态临时文件：%w", err)
	}

	target := filepath.Join(dir, windowStateFile)
	if err := os.Rename(tmpPath, target); err != nil {
		return sanitized, fmt.Errorf("无法保存窗口状态：%w", err)
	}
	cleanup = false
	return sanitized, nil
}

// StartupBackgroundColor resolves the initial native Wails window background RGB
// so dark mode launches without a white flash.
func StartupBackgroundColor(state WindowState) (r, g, b uint8, dark bool) {
	switch strings.ToLower(strings.TrimSpace(state.Theme)) {
	case "dark":
		dark = true
	case "light":
		dark = false
	default:
		dark = detectSystemDarkMode()
	}
	if dark {
		return 24, 31, 26, true // #181f1a dark canvas
	}
	return 250, 250, 248, false // #fafaf8 light canvas/titlebar
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
