package network

import (
	"io"
	"os"
	"testing"

	"sokit-go/utils"
)

// 测试使用临时数据目录，不写用户目录，也不在包目录生成日志
func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "sokit-network-test")
	utils.SetDataDir(dir)
	utils.ConfigureLogger(utils.LoggerOptions{Console: io.Discard})
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
