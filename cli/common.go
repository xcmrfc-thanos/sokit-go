package cli

import (
	"flag"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"sokit-go/utils"
)

// splitAddr 解析 HOST:PORT、:PORT 或 PORT
func splitAddr(s string, defaultHost string) (string, string, error) {
	if _, err := strconv.Atoi(s); err == nil {
		s = ":" + s
	}
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return "", "", fmt.Errorf("地址格式应为 HOST:PORT 或 :PORT，得到 %q", s)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return "", "", fmt.Errorf("端口无效: %q", port)
	}
	if host == "" {
		host = defaultHost
	}
	return host, port, nil
}

// isTerminal 判断是否为交互终端（/dev/null 等字符设备不算）
func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// parseArgs 允许选项与位置参数交错，例如 forward :9000 host:3306 -stats 0
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

// lineEnding 解析 -eol 参数
func lineEnding(name string) (string, error) {
	switch strings.ToLower(name) {
	case "lf", "\\n":
		return "\n", nil
	case "crlf", "\\r\\n":
		return "\r\n", nil
	case "cr", "\\r":
		return "\r", nil
	case "none", "":
		return "", nil
	}
	return "", fmt.Errorf("-eol 只能是 lf / crlf / cr / none，得到 %q", name)
}

// encodeLine 把终端输入的一行转换为待发送的字节
func encodeLine(line string, hexMode bool, eol string) ([]byte, error) {
	if hexMode {
		return utils.ParseHex(line)
	}
	return []byte(line + eol), nil
}

// displayData 终端显示收发的数据
func displayData(data []byte, hexMode bool) string {
	if hexMode {
		return utils.FormatHex(data)
	}
	return utils.DisplayText(data)
}

func stamp() string { return time.Now().Format("15:04:05.000") }

// printer 终端模式打印带时间戳的行；管道模式（标准输出不是终端）原样输出数据，便于重定向保存
type printer struct {
	tty     bool
	hexMode bool
}

func (p printer) data(prefix string, data []byte) {
	if !p.tty && !p.hexMode {
		os.Stdout.Write(data)
		return
	}
	if !p.tty {
		fmt.Println(utils.FormatHex(data))
		return
	}
	text := displayData(data, p.hexMode)
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if i == 0 {
			fmt.Printf("\x1b[2m[%s]\x1b[0m %s %s\n", stamp(), prefix, l)
		} else {
			fmt.Printf("%*s %s\n", len(stamp())+2+len([]rune(prefix)), "", l)
		}
	}
}

var stderrTTY = isTerminal(os.Stderr)

// info 状态信息一律写到标准错误，不混入数据
func info(format string, args ...interface{}) {
	mark := "*"
	if stderrTTY {
		mark = "\x1b[36m*\x1b[0m"
	}
	fmt.Fprintf(os.Stderr, mark+" "+format+"\n", args...)
}

func warn(format string, args ...interface{}) {
	mark := "!"
	if stderrTTY {
		mark = "\x1b[33m!\x1b[0m"
	}
	fmt.Fprintf(os.Stderr, mark+" "+format+"\n", args...)
}
