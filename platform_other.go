//go:build !windows

package main

import (
	"errors"
	"log"
)

func openExternal(string) error  { return errors.New("当前发行版仅支持 Windows") }
func openFolder(string) error    { return errors.New("当前发行版仅支持 Windows") }
func showStartupError(err error) { log.Print(err) }
