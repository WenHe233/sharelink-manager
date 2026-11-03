//go:build !windows

// SPDX-License-Identifier: AGPL-3.0-only
package secrets

import "errors"

func Protect(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return "", errors.New("分享密码保存需要 Windows DPAPI")
}
func Unprotect(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return "", errors.New("分享密码读取需要 Windows DPAPI")
}
