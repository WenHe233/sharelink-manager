package tray

import (
	"strings"
	"unicode/utf16"
)

const (
	defaultTooltip  = "sharelink-manager"
	maxTooltipUnits = 127 // [128]uint16 minus NUL terminator
	maxTitleUnits   = 63  // [64]uint16 minus NUL terminator
	maxInfoUnits    = 255 // [256]uint16 minus NUL terminator
)

const (
	menuIDShow          = 1
	menuIDPauseAll      = 2
	menuIDResumeAll     = 3
	menuIDCheckWatches  = 4
	menuIDOpenDownloads = 5
	menuIDExit          = 6
)

// Callbacks configures native tray event handlers.
// Existing fields (Show, OpenDownloads, Exit, StateChanged) remain supported
// alongside the extended v1.2.0 On* fields so older callers continue compiling.
type Callbacks struct {
	Show          func()
	OpenDownloads func()
	Exit          func()
	StateChanged  func(error)

	OnShow          func()
	OnOpenDownloads func()
	OnExit          func()
	OnPauseAll      func()
	OnResumeAll     func()
	OnCheckWatches  func()
}

// Start creates and starts the system tray icon. It is an alias for New.
func Start(callbacks Callbacks) (*Tray, error) {
	return New(callbacks)
}

func (c Callbacks) show() func() {
	if c.OnShow != nil {
		return c.OnShow
	}
	return c.Show
}

func (c Callbacks) openDownloads() func() {
	if c.OnOpenDownloads != nil {
		return c.OnOpenDownloads
	}
	return c.OpenDownloads
}

func (c Callbacks) exit() func() {
	if c.OnExit != nil {
		return c.OnExit
	}
	return c.Exit
}

func (c Callbacks) pauseAll() func() {
	return c.OnPauseAll
}

func (c Callbacks) resumeAll() func() {
	return c.OnResumeAll
}

func (c Callbacks) checkWatches() func() {
	return c.OnCheckWatches
}

type menuEntry struct {
	id        uintptr
	label     string
	separator bool
	enabled   bool
}

func buildMenuEntries(cb Callbacks) []menuEntry {
	return []menuEntry{
		{id: menuIDShow, label: "显示窗口", enabled: cb.show() != nil},
		{separator: true},
		{id: menuIDPauseAll, label: "全部暂停", enabled: cb.pauseAll() != nil},
		{id: menuIDResumeAll, label: "全部继续", enabled: cb.resumeAll() != nil},
		{id: menuIDCheckWatches, label: "立即检查监控", enabled: cb.checkWatches() != nil},
		{separator: true},
		{id: menuIDOpenDownloads, label: "打开下载目录", enabled: cb.openDownloads() != nil},
		{separator: true},
		{id: menuIDExit, label: "退出", enabled: cb.exit() != nil},
	}
}

// encodeUTF16Truncated converts s to UTF-16 code units with embedded NULs removed,
// truncating cleanly to at most maxUnits code units without leaving an unpaired surrogate.
func encodeUTF16Truncated(s string, maxUnits int) []uint16 {
	if maxUnits <= 0 || s == "" {
		return nil
	}
	clean := strings.ReplaceAll(s, "\x00", "")
	if clean == "" {
		return nil
	}
	units := utf16.Encode([]rune(clean))
	if len(units) > maxUnits {
		units = units[:maxUnits]
		if len(units) > 0 && units[len(units)-1] >= 0xD800 && units[len(units)-1] <= 0xDBFF {
			units = units[:len(units)-1]
		}
	}
	return units
}

func copyUTF16Into(dst []uint16, s string) int {
	for i := range dst {
		dst[i] = 0
	}
	if len(dst) <= 1 {
		return 0
	}
	units := encodeUTF16Truncated(s, len(dst)-1)
	return copy(dst, units)
}
