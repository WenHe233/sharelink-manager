//go:build windows

package main

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func shellOpen(target string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, 1)
}
func openExternal(target string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return errors.New("分享链接无效")
	}
	host := strings.ToLower(u.Hostname())
	if host != "mega.nz" && host != "mega.co.nz" && !(strings.HasSuffix(host, ".sharepoint.com") && strings.HasPrefix(u.Path, "/:f:/")) {
		return errors.New("只允许打开支持的分享链接")
	}
	return shellOpen(target)
}
func openFolder(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("无效的文件夹路径")
	}
	return shellOpen(path)
}
func showStartupError(err error) {
	message, _ := syscall.UTF16PtrFromString("sharelink-manager 无法启动：\n" + err.Error())
	title, _ := syscall.UTF16PtrFromString("sharelink-manager")
	proc := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")
	_, _, _ = proc.Call(0, uintptrPointer(message), uintptrPointer(title), 0x10)
}
