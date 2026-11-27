package utils

import (
	"os"
	"path/filepath"
	"sync"
)

var (
	dataDirMu       sync.Mutex
	dataDirOverride string
	dataDirResolved string
)

// SetDataDir 指定数据目录（config.ini、sokit.db、logs/ 所在目录）。须在首次使用配置/日志/数据库之前调用。
func SetDataDir(dir string) {
	dataDirMu.Lock()
	defer dataDirMu.Unlock()
	dataDirOverride = dir
	dataDirResolved = ""
}

// DataDir 返回数据目录，解析顺序：
//  1. SetDataDir 指定的目录，或环境变量 SOKIT_DATA_DIR
//  2. 当前目录（已存在 config.ini 或 sokit.db 时，兼容在仓库目录里直接运行的用法）
//  3. 程序所在目录（已存在 config.ini 或 sokit.db 时，即「便携模式」）
//  4. 用户配置目录下的 sokit-go（如 macOS 的 ~/Library/Application Support/sokit-go）
func DataDir() string {
	dataDirMu.Lock()
	defer dataDirMu.Unlock()
	if dataDirResolved != "" {
		return dataDirResolved
	}

	dir := dataDirOverride
	if dir == "" {
		dir = os.Getenv("SOKIT_DATA_DIR")
	}
	if dir == "" && (fileExists("config.ini") || fileExists("sokit.db")) {
		dir = "."
	}
	if dir == "" {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exe = real
			}
			exeDir := filepath.Dir(exe)
			if fileExists(filepath.Join(exeDir, "config.ini")) || fileExists(filepath.Join(exeDir, "sokit.db")) {
				dir = exeDir
			}
		}
	}
	if dir == "" {
		if base, err := os.UserConfigDir(); err == nil {
			dir = filepath.Join(base, "sokit-go")
		} else {
			dir = "."
		}
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	_ = os.MkdirAll(dir, 0o755)
	dataDirResolved = dir
	return dir
}

// DataPath 返回数据目录下的文件路径
func DataPath(name string) string {
	return filepath.Join(DataDir(), name)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
