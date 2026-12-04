//go:build !windows

package main

import (
	"errors"
	"log"
)

func openExternal(string) error         { return errors.New("当前发行版仅支持 Windows") }
func openFolder(string) error           { return errors.New("当前发行版仅支持 Windows") }
func RevealInExplorer(string) error     { return errors.New("当前发行版仅支持 Windows") }
func OpenLocalFile(string) error        { return errors.New("当前发行版仅支持 Windows") }
func DiskFreeSpace(string) (uint64, error) {
	return 0, errors.New("当前发行版仅支持 Windows")
}
func DetectSystemProxy() (string, error) { return "", nil }
func systemPrefersDark() bool            { return false }
func showStartupError(err error)         { log.Print(err) }
