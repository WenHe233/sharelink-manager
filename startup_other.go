//go:build !windows

package main

import "errors"

func GetLaunchAtStartup() (bool, error)   { return false, nil }
func SetLaunchAtStartup(bool, string) error { return errors.New("当前发行版仅支持 Windows") }
