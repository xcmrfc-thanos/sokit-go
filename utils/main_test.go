package utils

import (
	"io"
	"os"
	"testing"
)

var testDataDir string

func TestMain(m *testing.M) {
	testDataDir, _ = os.MkdirTemp("", "sokit-utils-test")
	SetDataDir(testDataDir)
	ConfigureLogger(LoggerOptions{Console: io.Discard})
	code := m.Run()
	os.RemoveAll(testDataDir)
	os.Exit(code)
}
