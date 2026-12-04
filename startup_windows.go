//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	startupRunKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	startupValueName  = "ShareLinkManager"
)

type startupRegistryStore interface {
	get(name string) (value string, exists bool, err error)
	set(name, value string) error
	del(name string) error
}

type windowsRunRegistryStore struct{}

func (windowsRunRegistryStore) get(name string) (string, bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, startupRunKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	defer key.Close()

	val, _, err := key.GetStringValue(name)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	return val, true, nil
}

func (windowsRunRegistryStore) set(name, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, startupRunKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue(name, value)
}

func (windowsRunRegistryStore) del(name string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, startupRunKeyPath, registry.SET_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	defer key.Close()

	if err := key.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

var (
	startupStore          startupRegistryStore = windowsRunRegistryStore{}
	startupExePath                             = os.Executable
	startupDefaultDataDir                      = defaultAppDataDir
)

func defaultAppDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "sharelink-manager")
}

func quoteWinStartupArg(raw string) (string, error) {
	if strings.ContainsAny(raw, "\"\r\n\x00") {
		return "", errors.New("启动参数包含无效字符")
	}
	// Escape any trailing backslashes so they do not escape the closing quote
	// when parsed by Windows CommandLineToArgvW.
	trailing := 0
	for i := len(raw) - 1; i >= 0 && raw[i] == '\\'; i-- {
		trailing++
	}
	if trailing > 0 {
		return `"` + raw + strings.Repeat(`\`, trailing) + `"`, nil
	}
	return `"` + raw + `"`, nil
}

func formatStartupCommand(exePath, dataDir, defaultDir string) (string, error) {
	trimmedExe := strings.TrimSpace(exePath)
	if trimmedExe == "" || !filepath.IsAbs(trimmedExe) {
		return "", errors.New("无法确定程序路径")
	}
	cleanExe := filepath.Clean(trimmedExe)
	quotedExe, err := quoteWinStartupArg(cleanExe)
	if err != nil {
		return "", err
	}

	cmd := quotedExe + " --minimized"
	trimmedDataDir := strings.TrimSpace(dataDir)
	if trimmedDataDir == "" {
		return cmd, nil
	}
	if strings.ContainsAny(trimmedDataDir, "\"\r\n\x00") {
		return "", errors.New("数据目录路径包含无效字符")
	}
	absDataDir, err := filepath.Abs(trimmedDataDir)
	if err != nil {
		return "", fmt.Errorf("无法解析数据目录路径：%w", err)
	}
	cleanDataDir := filepath.Clean(absDataDir)

	if strings.TrimSpace(defaultDir) != "" {
		if absDefault, defErr := filepath.Abs(defaultDir); defErr == nil {
			if strings.EqualFold(cleanDataDir, filepath.Clean(absDefault)) {
				return cmd, nil
			}
		}
	}

	quotedDataDir, err := quoteWinStartupArg(cleanDataDir)
	if err != nil {
		return "", err
	}
	return cmd + " --data-dir " + quotedDataDir, nil
}

// GetLaunchAtStartup reports whether ShareLinkManager is registered in
// HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
func GetLaunchAtStartup() (bool, error) {
	val, exists, err := startupStore.get(startupValueName)
	if err != nil {
		return false, fmt.Errorf("无法读取开机自启动设置：%w", err)
	}
	return exists && strings.TrimSpace(val) != "", nil
}

// SetLaunchAtStartup registers or removes ShareLinkManager in
// HKCU\Software\Microsoft\Windows\CurrentVersion\Run.
// When enabled, the app launches with --minimized (and --data-dir "<dataDir>"
// if a non-default data directory is provided).
func SetLaunchAtStartup(enabled bool, dataDir string) error {
	if !enabled {
		if err := startupStore.del(startupValueName); err != nil {
			return fmt.Errorf("无法关闭开机自启动：%w", err)
		}
		return nil
	}
	exePath, err := startupExePath()
	if err != nil {
		return fmt.Errorf("无法获取程序可执行文件路径：%w", err)
	}
	cmdLine, err := formatStartupCommand(exePath, dataDir, startupDefaultDataDir())
	if err != nil {
		return err
	}
	if err := startupStore.set(startupValueName, cmdLine); err != nil {
		return fmt.Errorf("无法写入开机自启动设置：%w", err)
	}
	return nil
}
