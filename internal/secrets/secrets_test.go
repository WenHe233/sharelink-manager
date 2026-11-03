package secrets

import (
	"runtime"
	"testing"
)

func TestPasswordsAreBoundToWindowsUser(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows DPAPI")
	}
	value, err := Protect("密码 test")
	if err != nil || value == "密码 test" || value == "" {
		t.Fatal(err)
	}
	plain, err := Unprotect(value)
	if err != nil || plain != "密码 test" {
		t.Fatal("roundtrip", err)
	}
	if _, err = Unprotect("invalid-data"); err == nil {
		t.Fatal("invalid ciphertext accepted")
	}
	if empty, err := Protect(""); err != nil || empty != "" {
		t.Fatal(err)
	}
}
