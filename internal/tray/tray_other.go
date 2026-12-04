//go:build !windows

package tray

import "errors"

type Tray struct{}

func New(Callbacks) (*Tray, error)              { return nil, errors.New("托盘功能仅支持 Windows") }
func (*Tray) Available() bool                   { return false }
func (*Tray) SetTooltip(string)                 {}
func (*Tray) ShowNotification(string, string, bool) {}
func (*Tray) Close()                            {}
