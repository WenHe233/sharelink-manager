//go:build windows

package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	internetSettingsKeyPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`
	personalizeKeyPath      = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`
)

var (
	shellOpenFunc       = shellOpen
	openLocalFileFunc   = shellExecuteFile
	startCommandFunc    = startDetachedCommand
	readSystemProxyFunc = readWindowsProxyRegistry
)

func shellOpen(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

func shellExecuteFile(cleanPath string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(cleanPath)
	if err != nil {
		return err
	}
	dir, err := windows.UTF16PtrFromString(filepath.Dir(cleanPath))
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, dir, windows.SW_SHOWNORMAL)
}

func startDetachedCommand(exePath, cmdLine string) error {
	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: cmdLine}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func resolveExplorerExe() string {
	if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
		candidate := filepath.Join(root, "explorer.exe")
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return "explorer.exe"
}

func buildExplorerSelectCmdLine(explorerExe, cleanPath string) (string, error) {
	if strings.ContainsAny(cleanPath, "\"\r\n\x00") {
		return "", errors.New("文件路径包含无效字符")
	}
	if strings.ContainsAny(explorerExe, "\"\r\n\x00") {
		return "", errors.New("资源管理器路径无效")
	}
	return fmt.Sprintf("\"%s\" /select,\"%s\"", explorerExe, cleanPath), nil
}

func validateExternalURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\"\r\n\t\x00") {
		return "", errors.New("分享链接无效")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", errors.New("分享链接无效")
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Opaque != "" || u.User != nil {
		return "", errors.New("分享链接无效")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("仅允许打开 http 或 https 链接")
	}
	host := u.Hostname()
	if host == "" || strings.ContainsAny(host, " \t\r\n\"\\") {
		return "", errors.New("分享链接缺少有效主机名")
	}
	if portStr := u.Port(); portStr != "" {
		port, portErr := strconv.Atoi(portStr)
		if portErr != nil || port < 1 || port > 65535 {
			return "", errors.New("分享链接端口无效")
		}
	}
	return trimmed, nil
}

func openExternal(raw string) error {
	validated, err := validateExternalURL(raw)
	if err != nil {
		return err
	}
	return shellOpenFunc(validated)
}

func openFolder(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || !filepath.IsAbs(trimmed) || strings.ContainsAny(trimmed, "\r\n\x00") {
		return errors.New("无效的文件夹路径")
	}
	return shellOpenFunc(filepath.Clean(trimmed))
}

// RevealInExplorer opens Windows Explorer and highlights fullPath.
// If fullPath does not exist, it falls back to opening its parent folder if present.
func RevealInExplorer(fullPath string) error {
	trimmed := strings.TrimSpace(fullPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) || strings.ContainsAny(trimmed, "\"\r\n\x00") {
		return errors.New("无效的文件路径")
	}
	cleanPath := filepath.Clean(trimmed)
	if _, err := os.Stat(cleanPath); err == nil {
		if filepath.Dir(cleanPath) == cleanPath {
			return openFolder(cleanPath)
		}
		explorerExe := resolveExplorerExe()
		cmdLine, err := buildExplorerSelectCmdLine(explorerExe, cleanPath)
		if err != nil {
			return err
		}
		return startCommandFunc(explorerExe, cmdLine)
	} else {
		parent := filepath.Dir(cleanPath)
		if parent != cleanPath {
			if info, statErr := os.Stat(parent); statErr == nil && info.IsDir() {
				return openFolder(parent)
			}
		}
		return fmt.Errorf("文件或所在目录不存在：%w", err)
	}
}

// OpenLocalFile opens an existing local file with its default Windows application.
// Callers are responsible for verifying the path is within an authorized download root.
func OpenLocalFile(fullPath string) error {
	trimmed := strings.TrimSpace(fullPath)
	if trimmed == "" || !filepath.IsAbs(trimmed) || strings.ContainsAny(trimmed, "\r\n\x00") {
		return errors.New("无效的文件路径")
	}
	cleanPath := filepath.Clean(trimmed)
	info, err := os.Stat(cleanPath)
	if err != nil {
		return fmt.Errorf("文件不存在或无法访问：%w", err)
	}
	if info.IsDir() {
		return errors.New("目标路径是目录而非文件")
	}
	return openLocalFileFunc(cleanPath)
}

// DiskFreeSpace returns the free bytes available to the caller on the volume
// containing dir, walking up to the nearest existing ancestor if dir does not yet exist.
func DiskFreeSpace(dir string) (uint64, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return 0, errors.New("无效的目录路径")
	}
	absDir, err := filepath.Abs(trimmed)
	if err != nil {
		return 0, fmt.Errorf("无法解析目录路径：%w", err)
	}
	probe := filepath.Clean(absDir)
	for {
		info, statErr := os.Stat(probe)
		if statErr == nil {
			if !info.IsDir() {
				probe = filepath.Dir(probe)
			}
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return 0, fmt.Errorf("无法访问目标磁盘目录：%w", statErr)
		}
		probe = parent
	}
	ptr, err := windows.UTF16PtrFromString(probe)
	if err != nil {
		return 0, err
	}
	var freeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytes, nil, nil); err != nil {
		return 0, fmt.Errorf("无法读取磁盘剩余空间：%w", err)
	}
	return freeBytes, nil
}

func readWindowsProxyRegistry() (enabled bool, server string, err error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKeyPath, registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	defer key.Close()

	val, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	if val == 0 {
		return false, "", nil
	}
	server, _, err = key.GetStringValue("ProxyServer")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return true, "", nil
		}
		return true, "", err
	}
	return true, server, nil
}

func normalizeWindowsProxyServer(raw string) (string, error) {
	trimmed := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), ";"))
	if trimmed == "" {
		return "", nil
	}

	// Detect per-protocol format such as "http=127.0.0.1:7890;https=127.0.0.1:7890"
	// or "socks=127.0.0.1:1080".
	entries := map[string]string{}
	isPerProtocol := false
	for _, part := range strings.Split(trimmed, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if key, val, ok := strings.Cut(part, "="); ok {
			key = strings.ToLower(strings.TrimSpace(key))
			val = strings.TrimSpace(val)
			if key != "" && !strings.ContainsAny(key, ":/") {
				isPerProtocol = true
				if val != "" {
					entries[key] = val
				}
			}
		}
	}

	var candidate, defaultScheme string
	if isPerProtocol {
		// In WinINET settings, "https=host:port" specifies the plain HTTP CONNECT
		// proxy used for HTTPS traffic (not a TLS proxy unless val specifies https://).
		switch {
		case entries["https"] != "":
			candidate, defaultScheme = entries["https"], "http"
		case entries["http"] != "":
			candidate, defaultScheme = entries["http"], "http"
		case entries["socks5"] != "":
			candidate, defaultScheme = entries["socks5"], "socks5"
		case entries["socks5h"] != "":
			candidate, defaultScheme = entries["socks5h"], "socks5h"
		case entries["socks"] != "":
			candidate, defaultScheme = entries["socks"], "socks5"
		default:
			return "", nil
		}
	} else {
		candidate, defaultScheme = trimmed, "http"
	}

	return formatValidatedProxyURL(candidate, defaultScheme)
}

func formatValidatedProxyURL(candidate, defaultScheme string) (string, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", nil
	}
	if !strings.Contains(candidate, "://") {
		candidate = defaultScheme + "://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Opaque != "" {
		return "", fmt.Errorf("系统代理地址无效：%s", candidate)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "socks5", "socks5h":
		u.Scheme = scheme
	case "socks":
		u.Scheme = "socks5"
	default:
		return "", fmt.Errorf("不支持的系统代理协议：%s", u.Scheme)
	}
	host := u.Hostname()
	if host == "" || strings.ContainsAny(host, " \t\r\n\"\\") {
		return "", fmt.Errorf("系统代理缺少有效主机名：%s", candidate)
	}
	if portStr := u.Port(); portStr != "" {
		port, portErr := strconv.Atoi(portStr)
		if portErr != nil || port < 1 || port > 65535 {
			return "", fmt.Errorf("系统代理端口无效：%s", candidate)
		}
	}
	return u.String(), nil
}

// DetectSystemProxy reads the Windows user proxy settings from HKCU Internet Settings
// and normalizes them to an http/https/socks5 proxy URL. Returns "", nil when disabled.
func DetectSystemProxy() (string, error) {
	enabled, server, err := readSystemProxyFunc()
	if err != nil {
		return "", fmt.Errorf("无法读取系统代理设置：%w", err)
	}
	if !enabled {
		return "", nil
	}
	return normalizeWindowsProxyServer(server)
}

func systemPrefersDark() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, personalizeKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()

	val, _, err := key.GetIntegerValue("AppsUseLightTheme")
	if err != nil {
		return false
	}
	return val == 0
}

func showStartupError(err error) {
	message, _ := syscall.UTF16PtrFromString("sharelink-manager 无法启动：\n" + err.Error())
	title, _ := syscall.UTF16PtrFromString("sharelink-manager")
	proc := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = proc.Call(0, uintptrPointer(message), uintptrPointer(title), 0x10)
}
