//go:build !darwin && !linux && !windows

package ports

import (
	"errors"
	"runtime"
)

func listSockets() ([]sock, []string, error) {
	return nil, nil, errors.New("端口检测暂不支持当前系统: " + runtime.GOOS)
}

func processInfo(map[int]bool) map[int]procInfo { return nil }
