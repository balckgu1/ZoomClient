//go:build !desktop

// main.go
//
// CLI / Web 模式的进程入口：解析标志、注册中断信号，然后交给 runApp。
// 桌面壳入口见 desktop_main.go（build tag: desktop），二者共享 runApp。
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	flags := parseFlags()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	runApp(ctx, flags)
}
