//go:build desktop && windows

// desktop_dialog_windows.go
//
// Windows 原生错误弹窗：桌面壳在 windowsgui 模式下没有控制台，
// 启动失败/panic 时通过 user32 MessageBoxW 把原因直接展示给用户。
package main

import (
	"syscall"
	"unsafe"
)

// desktopFatalDialog 弹出模态错误框（MB_OK | MB_ICONERROR）。
func desktopFatalDialog(title, message string) {
	titlePtr, _ := syscall.UTF16PtrFromString(title)
	msgPtr, _ := syscall.UTF16PtrFromString(message)
	user32 := syscall.NewLazyDLL("user32.dll")
	messageBox := user32.NewProc("MessageBoxW")
	// hwnd=0（无属主），uType=0x10（MB_ICONERROR）
	messageBox.Call(0, uintptr(unsafe.Pointer(msgPtr)), uintptr(unsafe.Pointer(titlePtr)), 0x10)
}
