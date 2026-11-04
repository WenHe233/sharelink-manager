//go:build windows

package tray

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32              = windows.NewLazySystemDLL("user32.dll")
	shell32             = windows.NewLazySystemDLL("shell32.dll")
	kernel32            = windows.NewLazySystemDLL("kernel32.dll")
	registerClass       = user32.NewProc("RegisterClassExW")
	unregisterClass     = user32.NewProc("UnregisterClassW")
	createWindow        = user32.NewProc("CreateWindowExW")
	destroyWindow       = user32.NewProc("DestroyWindow")
	defWindowProc       = user32.NewProc("DefWindowProcW")
	getMessage          = user32.NewProc("GetMessageW")
	translateMessage    = user32.NewProc("TranslateMessage")
	dispatchMessage     = user32.NewProc("DispatchMessageW")
	postMessage         = user32.NewProc("PostMessageW")
	postQuitMessage     = user32.NewProc("PostQuitMessage")
	registerMessage     = user32.NewProc("RegisterWindowMessageW")
	notifyIcon          = shell32.NewProc("Shell_NotifyIconW")
	loadIcon            = user32.NewProc("LoadIconW")
	destroyIcon         = user32.NewProc("DestroyIcon")
	extractIcon         = shell32.NewProc("ExtractIconExW")
	getModuleHandle     = kernel32.NewProc("GetModuleHandleW")
	createMenu          = user32.NewProc("CreatePopupMenu")
	destroyMenu         = user32.NewProc("DestroyMenu")
	appendMenu          = user32.NewProc("AppendMenuW")
	trackMenu           = user32.NewProc("TrackPopupMenu")
	getCursorPos        = user32.NewProc("GetCursorPos")
	setForegroundWindow = user32.NewProc("SetForegroundWindow")
	windowsByHandle     sync.Map
	classSequence       atomic.Uint32
	windowCallback      = syscall.NewCallback(trayWindowProc)
)

const trayMessage = 0x8001

type point struct{ X, Y int32 }
type message struct {
	Window         uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Point          point
	Private        uint32
}
type windowClass struct {
	Size, Style                        uint32
	Procedure                          uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
	SmallIcon                          uintptr
}
type iconData struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                windows.GUID
	BalloonIcon         uintptr
}

type Tray struct {
	callbacks      Callbacks
	window         atomic.Uintptr
	available      atomic.Bool
	closeOnce      sync.Once
	done           chan struct{}
	taskbarCreated uint32
	icon           uintptr
}

func New(callbacks Callbacks) (*Tray, error) {
	t := &Tray{callbacks: callbacks, done: make(chan struct{})}
	ready := make(chan error, 1)
	go t.loop(ready)
	if err := <-ready; err != nil {
		<-t.done
		return nil, err
	}
	return t, nil
}

func (t *Tray) Available() bool { return t != nil && t.available.Load() }
func (t *Tray) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		if hwnd := t.window.Load(); hwnd != 0 {
			_, _, _ = postMessage.Call(hwnd, 0x0010, 0, 0)
		}
		<-t.done
	})
}

func (t *Tray) loop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)
	instance, _, _ := getModuleHandle.Call(0)
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf("sharelink-manager-tray-%d-%d", windows.GetCurrentProcessId(), classSequence.Add(1)))
	wc := windowClass{Procedure: windowCallback, Instance: instance, ClassName: name}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if ok, _, err := registerClass.Call(uintptr(unsafe.Pointer(&wc))); ok == 0 {
		ready <- fmt.Errorf("无法创建托盘窗口：%w", err)
		return
	}
	defer unregisterClass.Call(uintptr(unsafe.Pointer(name)), instance)
	// A hidden top-level tool window receives TaskbarCreated broadcasts. A
	// message-only window would miss Explorer restarts and DPI notifications.
	hwnd, _, err := createWindow.Call(0x80, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0x80000000, 0, 0, 0, 0, 0, 0, instance, 0)
	runtime.KeepAlive(name)
	if hwnd == 0 {
		ready <- fmt.Errorf("无法创建托盘窗口：%w", err)
		return
	}
	t.window.Store(hwnd)
	windowsByHandle.Store(hwnd, t)
	defer func() { windowsByHandle.Delete(hwnd); t.window.Store(0); _, _, _ = destroyWindow.Call(hwnd) }()
	taskbar, _ := windows.UTF16PtrFromString("TaskbarCreated")
	id, _, _ := registerMessage.Call(uintptr(unsafe.Pointer(taskbar)))
	t.taskbarCreated = uint32(id)
	path, pathErr := os.Executable()
	if pathErr == nil {
		exe, _ := windows.UTF16PtrFromString(path)
		_, _, _ = extractIcon.Call(uintptr(unsafe.Pointer(exe)), 0, 0, uintptr(unsafe.Pointer(&t.icon)), 1)
	}
	ownedIcon := t.icon != 0
	if t.icon == 0 {
		t.icon, _, _ = loadIcon.Call(0, 32512)
	}
	if ownedIcon {
		defer destroyIcon.Call(t.icon)
	}
	if err = t.addIcon(); err != nil {
		ready <- err
		return
	}
	defer func() {
		t.available.Store(false)
		data := t.data()
		_, _, _ = notifyIcon.Call(2, uintptr(unsafe.Pointer(&data)))
	}()
	ready <- nil
	for {
		var msg message
		result, _, err := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) == -1 {
			t.report(fmt.Errorf("托盘消息处理失败：%w", err))
			return
		}
		if result == 0 {
			return
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (t *Tray) data() iconData {
	d := iconData{Window: t.window.Load(), ID: 1, Flags: 1 | 2 | 4 | 0x80, Callback: trayMessage, Icon: t.icon, Version: 4}
	d.Size = uint32(unsafe.Sizeof(d))
	label, _ := windows.UTF16FromString("sharelink-manager")
	copy(d.Tip[:], label)
	return d
}

func (t *Tray) addIcon() error {
	data := t.data()
	if ok, _, _ := notifyIcon.Call(0, uintptr(unsafe.Pointer(&data))); ok == 0 {
		t.available.Store(false)
		return errors.New("无法显示托盘图标，请通过主窗口操作或退出")
	}
	_, _, _ = notifyIcon.Call(4, uintptr(unsafe.Pointer(&data)))
	t.available.Store(true)
	return nil
}

func (t *Tray) report(err error) {
	if t.callbacks.StateChanged != nil {
		go t.callbacks.StateChanged(err)
	}
}

func invoke(callback func()) {
	if callback != nil {
		go callback()
	}
}

func trayWindowProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	value, exists := windowsByHandle.Load(hwnd)
	if exists {
		t := value.(*Tray)
		switch {
		case msg == trayMessage:
			switch uint32(lParam & 0xffff) {
			case 0x0202, 0x0400, 0x0401:
				invoke(t.callbacks.Show)
			case 0x0205, 0x007b:
				t.menu()
			}
			return 0
		case t.taskbarCreated != 0 && msg == t.taskbarCreated:
			t.report(t.addIcon())
			return 0
		case msg == 0x0011:
			return 1 // WM_QUERYENDSESSION
		case msg == 0x0016 && wParam != 0:
			invoke(t.callbacks.Exit)
			return 0
		case msg == 0x0010:
			_, _, _ = destroyWindow.Call(hwnd)
			return 0
		case msg == 0x0002:
			_, _, _ = postQuitMessage.Call(0)
			return 0
		}
	}
	result, _, _ := defWindowProc.Call(hwnd, uintptr(msg), wParam, lParam)
	return result
}

func (t *Tray) menu() {
	menu, _, _ := createMenu.Call()
	if menu == 0 {
		return
	}
	defer destroyMenu.Call(menu)
	for i, label := range []string{"显示窗口", "打开下载目录", "退出"} {
		if i == 2 {
			_, _, _ = appendMenu.Call(menu, 0x800, 0, 0)
		}
		text, _ := windows.UTF16PtrFromString(label)
		_, _, _ = appendMenu.Call(menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(text)))
	}
	var position point
	_, _, _ = getCursorPos.Call(uintptr(unsafe.Pointer(&position)))
	_, _, _ = setForegroundWindow.Call(t.window.Load())
	choice, _, _ := trackMenu.Call(menu, 0x0100|0x0080|0x0002, uintptr(position.X), uintptr(position.Y), 0, t.window.Load(), 0)
	_, _, _ = postMessage.Call(t.window.Load(), 0, 0, 0)
	switch choice {
	case 1:
		invoke(t.callbacks.Show)
	case 2:
		invoke(t.callbacks.OpenDownloads)
	case 3:
		invoke(t.callbacks.Exit)
	}
}
