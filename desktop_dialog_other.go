//go:build desktop && !windows

// desktop_dialog_other.go
//
// 非 Windows 平台的错误提示回退：直接写 stderr。
package main

import (
	"fmt"
	"os"
)

// desktopFatalDialog 非 Windows 平台无原生弹窗，回退到 stderr。
func desktopFatalDialog(title, message string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
}
