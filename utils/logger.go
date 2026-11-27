package utils

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// LogLevel 日志级别
type LogLevel int

const (
	LogLevelInfo LogLevel = iota
	LogLevelWarn
	LogLevelError
)

var levelNames = [...]string{"INFO", "WARN", "ERROR"}

// LoggerOptions 日志配置
type LoggerOptions struct {
	// Dir 日志文件目录；为空表示不写文件
	Dir string
	// Console 控制台输出（nil 表示不输出）；Error 级别同样写到这里
	Console io.Writer
	// MinLevel 低于该级别的日志直接丢弃
	MinLevel LogLevel
}

// Logger 日志管理器：按级别写入 logs/{info,warn,error}-YYYY-MM-DD.log，跨天自动轮转。
type Logger struct {
	mutex    sync.Mutex
	opts     LoggerOptions
	minLevel atomic.Int32 // 热路径无锁判断级别
	date     string
	files    [3]*os.File
}

var (
	globalLogger *Logger
	loggerOnce   sync.Once
	loggerOpts   *LoggerOptions
)

// ConfigureLogger 设置全局日志选项。应在首次 GetLogger 之前调用（如 CLI 模式关闭文件日志）；
// 若全局日志已创建，则立即按新选项重新配置。
func ConfigureLogger(opts LoggerOptions) {
	loggerOpts = &opts
	if globalLogger != nil {
		globalLogger.reconfigure(opts)
	}
}

// GetLogger 获取全局日志实例。默认写到 <数据目录>/logs 并同时输出到标准输出。
func GetLogger() *Logger {
	loggerOnce.Do(func() {
		opts := LoggerOptions{Dir: DataPath("logs"), Console: os.Stdout}
		if loggerOpts != nil {
			opts = *loggerOpts
		}
		globalLogger = NewLogger(opts)
	})
	return globalLogger
}

// NewLogger 创建独立的日志实例
func NewLogger(opts LoggerOptions) *Logger {
	l := &Logger{}
	l.reconfigure(opts)
	return l
}

func (l *Logger) reconfigure(opts LoggerOptions) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.closeFilesLocked()
	l.opts = opts
	l.minLevel.Store(int32(opts.MinLevel))
	l.date = ""
}

func (l *Logger) closeFilesLocked() {
	for i, f := range l.files {
		if f != nil {
			f.Close()
			l.files[i] = nil
		}
	}
}

// rotateLocked 日期变化时（含首次写入）重新打开当天的日志文件
func (l *Logger) rotateLocked(now time.Time) {
	date := now.Format("2006-01-02")
	if date == l.date || l.opts.Dir == "" {
		return
	}
	l.closeFilesLocked()
	l.date = date
	if err := os.MkdirAll(l.opts.Dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "创建日志目录失败: %v\n", err)
		return
	}
	for i, name := range []string{"info", "warn", "error"} {
		path := filepath.Join(l.opts.Dir, fmt.Sprintf("%s-%s.log", name, date))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			fmt.Fprintf(os.Stderr, "打开日志文件失败: %v\n", err)
			continue
		}
		l.files[i] = f
	}
}

func (l *Logger) write(level LogLevel, msg string) {
	if int32(level) < l.minLevel.Load() {
		return
	}
	now := time.Now()
	caller := "???"
	if _, file, line, ok := runtime.Caller(3); ok {
		caller = fmt.Sprintf("%s:%d", filepath.Base(file), line)
	}
	text := fmt.Sprintf("%s [%s] %s: %s\n", now.Format("2006/01/02 15:04:05"), levelNames[level], caller, msg)

	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.rotateLocked(now)
	if f := l.files[level]; f != nil {
		f.WriteString(text)
	}
	if l.opts.Console != nil {
		io.WriteString(l.opts.Console, text)
	}
}

func (l *Logger) logf(level LogLevel, format string, args ...interface{}) {
	if int32(level) < l.minLevel.Load() {
		return
	}
	l.write(level, fmt.Sprintf(format, args...))
}

func (l *Logger) logln(level LogLevel, args ...interface{}) {
	if int32(level) < l.minLevel.Load() {
		return
	}
	s := fmt.Sprintln(args...)
	l.write(level, s[:len(s)-1])
}

// Info 记录信息级别日志
func (l *Logger) Info(format string, args ...interface{}) { l.logf(LogLevelInfo, format, args...) }

// Warn 记录警告级别日志
func (l *Logger) Warn(format string, args ...interface{}) { l.logf(LogLevelWarn, format, args...) }

// Error 记录错误级别日志
func (l *Logger) Error(format string, args ...interface{}) { l.logf(LogLevelError, format, args...) }

// InfoLn 记录信息级别日志（换行）
func (l *Logger) InfoLn(args ...interface{}) { l.logln(LogLevelInfo, args...) }

// WarnLn 记录警告级别日志（换行）
func (l *Logger) WarnLn(args ...interface{}) { l.logln(LogLevelWarn, args...) }

// ErrorLn 记录错误级别日志（换行）
func (l *Logger) ErrorLn(args ...interface{}) { l.logln(LogLevelError, args...) }

// Close 关闭日志文件；之后的日志只输出到控制台
func (l *Logger) Close() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.closeFilesLocked()
	l.opts.Dir = ""
}

// RotateLogFiles 强制按当前日期重新打开日志文件（写入时也会自动检测跨天）
func (l *Logger) RotateLogFiles() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.date = ""
	l.rotateLocked(time.Now())
}

// 便捷函数
func LogInfo(format string, args ...interface{})  { GetLogger().logf(LogLevelInfo, format, args...) }
func LogWarn(format string, args ...interface{})  { GetLogger().logf(LogLevelWarn, format, args...) }
func LogError(format string, args ...interface{}) { GetLogger().logf(LogLevelError, format, args...) }
func LogInfoLn(args ...interface{})               { GetLogger().logln(LogLevelInfo, args...) }
func LogWarnLn(args ...interface{})               { GetLogger().logln(LogLevelWarn, args...) }
func LogErrorLn(args ...interface{})              { GetLogger().logln(LogLevelError, args...) }
