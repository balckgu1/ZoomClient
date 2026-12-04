//go:build desktop

// desktop_main.go
//
// 构建（Windows，需 WebView2 运行时）：
//
//	go build -tags "desktop production" -ldflags "-H windowsgui" -o zoomclient-desktop.exe .
package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// DesktopBridge 通过 Wails Bind 把桌面原生能力暴露给前端（window.go.main.DesktopBridge）。
// 仅桌面构建存在该绑定；纯 Web 浏览器环境没有 window.go，前端据此降级为手动输入。
type DesktopBridge struct {
	ctx context.Context
}

// BrowseDirectory 弹出原生目录选择对话框，返回用户选中的目录绝对路径。
// defaultDir 作为对话框初始目录；用户取消选择时返回空字符串，不视为错误。
func (b *DesktopBridge) BrowseDirectory(defaultDir string) (string, error) {
	return runtime.OpenDirectoryDialog(b.ctx, runtime.OpenDialogOptions{
		Title:                "选择工作目录",
		DefaultDirectory:     defaultDir,
		CanCreateDirectories: true,
	})
}

// freePort 向 OS 申请一个空闲回环端口，避免与浏览器版默认 8080 冲突。
func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 8090
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// waitBackendReady 轮询 /api/status 直到后端就绪，保证窗口首帧即可用。
func waitBackendReady(base string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 500 * time.Millisecond}
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/api/status")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// watchBackendExit 在后端服务退出（如前端 /exit 命令）后关闭桌面窗口。
// 否则窗口会停留在"未连接"状态无限重连，用户只能手动关窗。
// 要求至少成功探测过一次才武装判定，且连续两次失败才退出，避开启动期与瞬时抖动。
func watchBackendExit(ctx context.Context, base string) {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	ready := false
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ok := probeBackend(client, base)
		if ok {
			ready = true
			continue
		}
		if !ready {
			continue
		}
		// 二次确认，避免一次网络抖动就关窗
		time.Sleep(500 * time.Millisecond)
		if probeBackend(client, base) {
			continue
		}
		runtime.Quit(ctx)
		return
	}
}

// probeBackend 探测后端 /api/status 是否健康。
func probeBackend(client *http.Client, base string) bool {
	resp, err := client.Get(base + "/api/status")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func main() {
	port := freePort()
	backend := fmt.Sprintf("http://127.0.0.1:%d", port)
	target, err := url.Parse(backend)
	if err != nil {
		fmt.Fprintln(os.Stderr, "invalid backend url:", err)
		os.Exit(1)
	}
	// 反向代理承载全部 HTTP 与 SSE；FlushInterval=-1 保证事件流逐帧下发
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1

	// WebView2 的请求拦截会缓冲完整响应，SSE 无限流无法穿过 assetserver。
	// 因此 index.html 注入后端地址，前端 API/SSE 直连后端 origin（CORS 已放行），
	// 静态资源仍走代理保持同源加载。
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" && r.URL.Path != "/index.html" {
			proxy.ServeHTTP(w, r)
			return
		}
		resp, err := http.Get(backend + "/")
		if err != nil {
			http.Error(w, "backend unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			http.Error(w, "read index failed", http.StatusBadGateway)
			return
		}
		inject := fmt.Sprintf(`<script>window.__ZC_BACKEND__=%q;</script>`, backend)
		html := strings.Replace(string(body), "</head>", inject+"</head>", 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(html))
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 复用 CLI 标志解析（-m / -config-dir / -workdir 等），强制 web + 无浏览器
	flags := parseFlagsFrom(os.Args[1:])
	flags.OutputMode = "web"
	flags.NoBrowser = true
	flags.WebPort = port
	// 桌面快捷方式启动时 cwd 不可控：config 默认回退到 exe 同级的 config/，
	// 保证"二进制 + config 目录"放在一起即可双击运行
	if flags.ConfigDir == "" {
		if exe, err := os.Executable(); err == nil {
			candidate := filepath.Join(filepath.Dir(exe), "config")
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				flags.ConfigDir = candidate
			}
		}
	}
	// 工作目录同样回退到 exe 同级目录：桌面双击/快捷方式启动时 os.Getwd() 不可控
	// （可能是 System32 或快捷方式目标），直接用 exe 所在目录作为初始沙箱根更可靠
	if flags.WorkDir == "" {
		if exe, err := os.Executable(); err == nil {
			flags.WorkDir = filepath.Dir(exe)
		}
	}
	// 用户可写数据根目录（Windows 为 %LOCALAPPDATA%\ZoomClient）：
	// 日志/会话/记忆/任务等全部落到这里，exe 目录不再需要写权限
	dataRoot := ""
	if cacheDir, err := os.UserCacheDir(); err == nil {
		dataRoot = filepath.Join(cacheDir, "ZoomClient")
		if err := os.MkdirAll(dataRoot, 0o755); err != nil {
			dataRoot = ""
		}
	}
	// WebView2 用户数据目录：缺省会在 exe 同级创建 <exe>.WebView2，
	// exe 目录无写权限时环境创建失败导致双击无声退出，必须显式指向用户目录
	webviewDataPath := filepath.Join(dataRoot, "webview2")
	_ = os.MkdirAll(webviewDataPath, 0o755)

	desktopDataDir = dataRoot
	// 启动期致命错误弹原生对话框：windowsgui 构建没有控制台，stderr 不可见
	fatalHandler = func(msg string) {
		desktopFatalDialog("ZoomClient 启动失败", msg)
		os.Exit(1)
	}
	go func() {
		// 兜底：runApp 内任何未预期 panic 都弹窗而不是无声崩溃
		defer func() {
			if r := recover(); r != nil {
				desktopFatalDialog("ZoomClient 运行错误", fmt.Sprintf("%v", r))
				os.Exit(1)
			}
		}()
		runApp(ctx, flags)
	}()

	var startupCtx context.Context
	// 绑定桌面原生能力，前端经 window.go.main.DesktopBridge 调用
	bridge := &DesktopBridge{}
	err = wails.Run(&options.App{
		Title:            "ZoomClient",
		Width:            1440,
		Height:           900,
		MinWidth:         1024,
		MinHeight:        680,
		BackgroundColour: &options.RGBA{R: 11, G: 11, B: 16, A: 255},
		AssetServer:      &assetserver.Options{Handler: http.HandlerFunc(serveIndex)},
		Bind:             []interface{}{bridge},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "zoomclient-desktop",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				if startupCtx != nil {
					runtime.WindowShow(startupCtx)
				}
			},
		},
		OnStartup: func(c context.Context) {
			startupCtx = c
			// 对话框调用依赖窗口 context，启动时注入桥接
			bridge.ctx = c
			waitBackendReady(backend, 20*time.Second)
			go watchBackendExit(c, backend)
		},
		OnBeforeClose: func(_ context.Context) bool {
			// 关窗即退出：取消 ctx 触发 web server 与 REPL 优雅关闭
			cancel()
			return false
		},
		OnShutdown: func(_ context.Context) { cancel() },
		Windows: &windows.Options{
			Theme:               windows.Dark,
			WebviewUserDataPath: webviewDataPath,
		},
	})
	if err != nil {
		desktopFatalDialog("ZoomClient 启动失败", err.Error())
		os.Exit(1)
	}
}
