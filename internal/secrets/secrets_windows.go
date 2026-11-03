// SPDX-License-Identifier: AGPL-3.0-only
package secrets

import (
	"encoding/base64"
	"errors"
	"golang.org/x/sys/windows"
	"runtime"
	"unsafe"
)

func Protect(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	data := []byte(value)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", errors.New("无法保存分享密码")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	runtime.KeepAlive(data)
	return base64.StdEncoding.EncodeToString(unsafe.Slice(out.Data, out.Size)), nil
}
func Unprotect(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) == 0 {
		return "", errors.New("分享密码无法读取，请重新填写")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return "", errors.New("分享密码无法在当前 Windows 用户下读取，请重新填写")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	runtime.KeepAlive(data)
	return string(unsafe.Slice(out.Data, out.Size)), nil
}
