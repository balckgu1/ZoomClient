package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"zoomClient/eval"
)

// evalProgressReporter 是 eval.ProgressFunc 的 CLI 实现。
// dynamic 模式下用 \r 原地刷新当前 attempt 的耗时与 ETA；
// 非动态模式（重定向到文件/管道）退化为纯行式输出，避免控制字符污染日志。
// disabled 时 Handle 为空操作，用于 -eval-progress=off。
type evalProgressReporter struct {
	mu        sync.Mutex
	out       io.Writer
	jsonl     io.Writer
	jsonlFile *os.File
	dynamic   bool
	disabled  bool

	start        time.Time
	total        int
	done         int
	current      eval.ProgressEvent
	currentStart time.Time
	statusLen    int

	ticker *time.Ticker
	stop   chan struct{}
	wg     sync.WaitGroup

	writeErr error // 记录首个输出错误，Close 时统一报告
}

// newEvalProgressReporter 按 mode（auto/on/off）创建进度显示器。
// off 返回禁用的 reporter（Handle 为空操作）；auto 仅当 out 是字符设备时启用动态刷新。
// runDir 非空时在其中创建 progress.jsonl 记录全部事件。
func newEvalProgressReporter(out io.Writer, runDir, mode string) (*evalProgressReporter, error) {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "off" {
		return &evalProgressReporter{out: out, disabled: true}, nil
	}
	r := &evalProgressReporter{out: out}
	switch normalized {
	case "", "auto":
		if f, ok := out.(*os.File); ok {
			if info, err := f.Stat(); err == nil {
				r.dynamic = info.Mode()&os.ModeCharDevice != 0
			}
		}
	case "on":
		r.dynamic = true
	default:
		return nil, fmt.Errorf("invalid -eval-progress %q (expected auto|on|off)", mode)
	}
	if runDir != "" {
		if err := os.MkdirAll(runDir, 0o755); err != nil {
			return nil, fmt.Errorf("create run dir for progress log: %w", err)
		}
		f, err := os.Create(filepath.Join(runDir, "progress.jsonl"))
		if err != nil {
			return nil, fmt.Errorf("create progress log: %w", err)
		}
		r.jsonlFile = f
		r.jsonl = f
	}
	return r, nil
}

// Handle 实现 eval.ProgressFunc；先落 JSONL 再渲染终端。
func (r *evalProgressReporter) Handle(ev eval.ProgressEvent) {
	if r.disabled {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jsonl != nil {
		if data, err := json.Marshal(ev); err == nil {
			if _, err := r.jsonl.Write(append(data, '\n')); err != nil {
				r.recordWriteErrLocked(err)
			}
		}
	}
	switch ev.Kind {
	case eval.ProgressRunStart:
		r.total = ev.TotalAttempts
		r.start = time.Now()
		r.printf("Run %s · models=%d · attempts=%d\n", ev.RunID, ev.ModelTotal, ev.TotalAttempts)
		if r.jsonlFile != nil {
			r.printf("Progress log: %s\n", r.jsonlFile.Name())
		}
	case eval.ProgressModelStart:
		r.printf("\n== Model %d/%d: %s ==\n", ev.ModelIndex, ev.ModelTotal, ev.ModelID)
	case eval.ProgressAttemptStart:
		r.current = ev
		r.currentStart = time.Now()
		if r.dynamic {
			r.renderCurrentLocked()
			r.startTickerLocked()
		} else {
			r.printf("  [%s] >> %s attempt %d/%d\n",
				progressCounter(ev.DoneAttempts+1, ev.TotalAttempts), ev.CaseID, ev.Attempt, ev.Repeat)
		}
	case eval.ProgressAttemptEnd:
		r.done = ev.DoneAttempts
		r.current = eval.ProgressEvent{}
		line := fmt.Sprintf("  [%s] %-4s %s #%d/%d · %s",
			progressCounter(ev.DoneAttempts, ev.TotalAttempts),
			evalStatusLabel(ev.Status), ev.CaseID, ev.Attempt, ev.Repeat,
			formatEvalDuration(time.Duration(ev.DurationMS)*time.Millisecond))
		if ev.Turns > 0 {
			line += fmt.Sprintf(" · turns=%d", ev.Turns)
		}
		if ev.Tokens > 0 {
			line += fmt.Sprintf(" · tokens=%d", ev.Tokens)
		}
		r.writeResultLocked(line)
		if ev.Error != "" && ev.Status != string(eval.AttemptPass) && ev.Status != "completed" {
			r.printf("        %s\n", truncateEvalError(ev.Error, 200))
		}
	case eval.ProgressModelEnd:
		r.printf("-- Model %s: ok=%d fail=%d infra=%d skip=%d\n",
			ev.ModelID, ev.Passed, ev.Failed, ev.Infra, ev.Skipped)
	case eval.ProgressRunEnd:
		r.stopTickerLocked()
		r.current = eval.ProgressEvent{}
		if r.dynamic && r.statusLen > 0 {
			// 取消场景下可能残留正在运行的状态行，先清空再输出总结。
			r.printf("\r%s\r", strings.Repeat(" ", r.statusLen))
			r.statusLen = 0
		}
		r.printf("\nRun finished · status=%s · done=%d/%d · elapsed %s · ok=%d fail=%d infra=%d skip=%d\n",
			ev.Status, ev.DoneAttempts, ev.TotalAttempts,
			formatEvalDuration(time.Since(r.start)), ev.Passed, ev.Failed, ev.Infra, ev.Skipped)
	}
}

// Close 停止后台刷新并关闭 progress.jsonl。
func (r *evalProgressReporter) Close() {
	r.mu.Lock()
	r.stopTickerLocked()
	r.mu.Unlock()
	r.wg.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jsonlFile != nil {
		if err := r.jsonlFile.Close(); err != nil {
			r.recordWriteErrLocked(err)
		}
	}
	if r.writeErr != nil {
		// 进度输出失败不影响评测结果，仅提示一次。
		fmt.Printf("eval progress output error: %v\n", r.writeErr)
	}
}

// printf 输出终端文本；进度显示失败不阻断评测，记录首个错误。
func (r *evalProgressReporter) printf(format string, args ...any) {
	if _, err := fmt.Fprintf(r.out, format, args...); err != nil {
		r.recordWriteErrLocked(err)
	}
}

// recordWriteErrLocked 保存首个写错误；调用方须持有锁。
func (r *evalProgressReporter) recordWriteErrLocked(err error) {
	if r.writeErr == nil {
		r.writeErr = err
	}
}

// startTickerLocked 启动每秒一次的状态行刷新；调用方须持有锁。
func (r *evalProgressReporter) startTickerLocked() {
	if r.ticker != nil {
		return
	}
	r.ticker = time.NewTicker(time.Second)
	r.stop = make(chan struct{})
	// goroutine 使用局部引用，避免 stopTickerLocked 置 nil 后解引用 panic。
	ticker := r.ticker
	stop := r.stop
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				r.mu.Lock()
				r.renderCurrentLocked()
				r.mu.Unlock()
			}
		}
	}()
}

// stopTickerLocked 发出停止信号；调用方须持有锁。
// 等待 goroutine 退出由 Close 在释放锁后执行，避免与渲染用的锁互等死锁。
func (r *evalProgressReporter) stopTickerLocked() {
	if r.ticker == nil {
		return
	}
	r.ticker.Stop()
	close(r.stop)
	r.ticker = nil
}

// renderCurrentLocked 原地刷新当前 attempt 状态行；调用方须持有锁。
func (r *evalProgressReporter) renderCurrentLocked() {
	if r.current.Kind == "" {
		return
	}
	elapsed := time.Since(r.start)
	line := fmt.Sprintf("  [%s] >> %s attempt %d/%d · %s · elapsed %s · eta %s",
		progressCounter(r.current.DoneAttempts+1, r.current.TotalAttempts),
		r.current.CaseID, r.current.Attempt, r.current.Repeat,
		formatEvalDuration(time.Since(r.currentStart)),
		formatEvalDuration(elapsed), r.etaLocked(elapsed))
	r.printf("\r%s%s", line, strings.Repeat(" ", maxInt(0, r.statusLen-len(line))))
	r.statusLen = len(line)
}

// writeResultLocked 输出一行固化结果，动态模式下先覆盖当前状态行。
func (r *evalProgressReporter) writeResultLocked(line string) {
	if r.dynamic && r.statusLen > 0 {
		r.printf("\r%s%s\n", line, strings.Repeat(" ", maxInt(0, r.statusLen-len(line))))
		r.statusLen = 0
		return
	}
	r.printf("%s\n", line)
}

// etaLocked 按已完成 attempt 的平均耗时估算剩余时间；调用方须持有锁。
func (r *evalProgressReporter) etaLocked(elapsed time.Duration) string {
	if r.done == 0 {
		return "--:--"
	}
	remaining := r.total - r.done
	if remaining < 0 {
		remaining = 0
	}
	avg := elapsed / time.Duration(r.done)
	return formatEvalDuration(avg * time.Duration(remaining))
}

// progressCounter 格式化右对齐的 当前/总数 计数器。
func progressCounter(done, total int) string {
	width := len(fmt.Sprintf("%d", total))
	return fmt.Sprintf("%*d/%d", width, done, total)
}

// evalStatusLabel 把 attempt 状态映射为等宽终端标签。
func evalStatusLabel(status string) string {
	switch status {
	case string(eval.AttemptPass):
		return "PASS"
	case "completed":
		return "DONE"
	case string(eval.AttemptFail):
		return "FAIL"
	case string(eval.AttemptInfraError):
		return "ERR"
	case string(eval.AttemptSkipped):
		return "SKIP"
	default:
		return strings.ToUpper(status)
	}
}

// formatEvalDuration 输出 mm:ss 或 h:mm:ss 形式的耗时。
func formatEvalDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	h := int(d / time.Hour)
	m := int(d/time.Minute) % 60
	s := int(d/time.Second) % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// truncateEvalError 截断超长错误并压缩为单行，避免刷屏。
func truncateEvalError(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "..."
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
