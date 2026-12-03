package logger

import (
	"os"
	"path/filepath"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Log 全局 Zap 日志实例
var Log *zap.Logger

// LogFilePath 日志文件路径，CLI 前端用它在会话开始时提示用户。
// Init/InitWithDir 会按实际落盘位置更新；文件不可写时置空表示仅 stderr 输出。
var LogFilePath = "./logs/backend.log"

// Init 初始化全局日志记录器，日志写入 cwd 下的 ./logs。
func Init() {
	initWithDir("./logs")
}

// InitWithDir 初始化全局日志记录器，日志写入指定目录（桌面端用于用户可写目录）。
func InitWithDir(dir string) {
	initWithDir(dir)
}

// initWithDir 组装文件 + stderr 双 sink 的 logger。
// 文件不可写时降级为仅 stderr，而不是 panic：
// 桌面端双击启动时 cwd/exe 目录可能无写权限，panic 会让进程无声崩溃。
func initWithDir(dir string) {
	encoderCfg := zap.NewDevelopmentEncoderConfig()
	encoderCfg.EncodeLevel = zapcore.CapitalLevelEncoder // 文件无颜色
	encoderCfg.EncodeTime = zapcore.TimeEncoderOfLayout("2006-01-02 15:04:05.000")
	encoder := zapcore.NewConsoleEncoder(encoderCfg)

	// stderr 兜底 sink（始终可用）
	stderrEncoderCfg := zap.NewDevelopmentEncoderConfig()
	stderrEncoderCfg.EncodeLevel = zapcore.CapitalColorLevelEncoder
	stderrEncoderCfg.EncodeTime = zapcore.TimeEncoderOfLayout("15:04:05.000")
	stderrEncoder := zapcore.NewConsoleEncoder(stderrEncoderCfg)
	stderrCore := zapcore.NewCore(stderrEncoder, zapcore.AddSync(os.Stderr), zap.ErrorLevel)

	// 文件 sink：目录或文件不可写时降级，不致命
	LogFilePath = ""
	var cores []zapcore.Core
	if err := os.MkdirAll(dir, 0o755); err == nil {
		path := filepath.Join(dir, "backend.log")
		if file, ferr := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
			cores = append(cores, zapcore.NewCore(encoder, zapcore.AddSync(file), zap.DebugLevel))
			LogFilePath = path
		}
	}
	cores = append(cores, stderrCore)

	core := zapcore.NewTee(cores...)
	Log = zap.New(core, zap.AddCaller(), zap.AddCallerSkip(0))
}

// Sync 刷新日志缓冲区，程序退出前调用
func Sync() {
	if Log != nil {
		_ = Log.Sync()
	}
}
