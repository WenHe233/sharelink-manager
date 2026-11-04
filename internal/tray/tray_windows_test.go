//go:build windows

package tray

import (
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"
)

func TestWindowsTrayStructLayout(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("Windows x64 release")
	}
	if unsafe.Sizeof(iconData{}) != 976 || unsafe.Sizeof(windowClass{}) != 80 || unsafe.Sizeof(message{}) != 48 {
		t.Fatal("Win32 structure layout mismatch")
	}
}

func TestNativeTrayRestoresAfterTaskbarCreated(t *testing.T) {
	if os.Getenv("SHARELINK_TEST_TRAY") != "1" {
		t.Skip("set SHARELINK_TEST_TRAY=1 in a Windows desktop session")
	}
	states := make(chan error, 1)
	shown := make(chan struct{}, 1)
	taskTray, err := New(Callbacks{StateChanged: func(err error) { states <- err }, Show: func() { shown <- struct{}{} }})
	if err != nil {
		t.Fatal(err)
	}
	defer taskTray.Close()
	if !taskTray.Available() {
		t.Fatal("tray not registered")
	}
	// Remove only this test's icon, then send the broadcast Explorer uses. Other
	// applications and the user's Explorer windows are left untouched.
	data := taskTray.data()
	_, _, _ = notifyIcon.Call(2, uintptr(unsafe.Pointer(&data)))
	_, _, _ = postMessage.Call(taskTray.window.Load(), uintptr(taskTray.taskbarCreated), 0, 0)
	select {
	case err = <-states:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tray did not handle TaskbarCreated")
	}
	if !taskTray.Available() {
		t.Fatal("tray icon was not restored")
	}
	_, _, _ = postMessage.Call(taskTray.window.Load(), trayMessage, 0, 1<<16|0x0400)
	select {
	case <-shown:
	case <-time.After(3 * time.Second):
		t.Fatal("tray activation did not request the main window")
	}
	taskTray.Close()
	if taskTray.Available() || taskTray.window.Load() != 0 {
		t.Fatal("tray resources were not released")
	}
}
