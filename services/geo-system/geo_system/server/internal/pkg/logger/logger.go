// Package logger 封装 zap + lumberjack 的日志初始化。
//
// 设计：
//   - 控制台始终输出（启动期排障）
//   - 文件输出走 lumberjack 滚动（按大小切片 + 保留 N 份 + 保留 N 天）
//   - filename 为空时降级为只输出到 stdout（开发调试用）
package logger

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	lumberjack "gopkg.in/natefinch/lumberjack.v2"
)

// New 构造带文件滚动的 zap.Logger。
//
// level：debug / info / warn / error，大小写不敏感；未识别时按 info 处理。
// filename：日志落盘路径（相对路径会基于 cwd 解析）；空字符串表示仅输出到 stdout。
// maxSizeMB / maxBackups / maxAgeDays：lumberjack 滚动参数，<=0 时使用默认。
func New(level, filename string, maxSizeMB, maxBackups, maxAgeDays int) (*zap.Logger, error) {
	lvl := parseLevel(level)

	encCfg := zap.NewProductionEncoderConfig()
	encCfg.EncodeTime = zapcore.ISO8601TimeEncoder
	encCfg.EncodeLevel = zapcore.CapitalLevelEncoder
	consoleEnc := zapcore.NewConsoleEncoder(encCfg)
	jsonEnc := zapcore.NewJSONEncoder(encCfg)

	cores := []zapcore.Core{
		zapcore.NewCore(consoleEnc, zapcore.Lock(os.Stdout), lvl),
	}

	if strings.TrimSpace(filename) != "" {
		if err := ensureParentDir(filename); err != nil {
			return nil, err
		}
		if maxSizeMB <= 0 {
			maxSizeMB = 100
		}
		if maxBackups < 0 {
			maxBackups = 0
		}
		if maxAgeDays < 0 {
			maxAgeDays = 0
		}
		fileWriter := &lumberjack.Logger{
			Filename:   filename,
			MaxSize:    maxSizeMB,
			MaxBackups: maxBackups,
			MaxAge:     maxAgeDays,
			Compress:   true,
			LocalTime:  true,
		}
		cores = append(cores, zapcore.NewCore(jsonEnc, zapcore.AddSync(fileWriter), lvl))
	}

	core := zapcore.NewTee(cores...)
	return zap.New(core, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel)), nil
}

func parseLevel(s string) zapcore.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return zapcore.DebugLevel
	case "warn", "warning":
		return zapcore.WarnLevel
	case "error":
		return zapcore.ErrorLevel
	default:
		return zapcore.InfoLevel
	}
}

func ensureParentDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}
