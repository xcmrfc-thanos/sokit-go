// Package cli 实现 sokit-go 的命令行入口与子命令。
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"sokit-go/internal/webapp"
	"sokit-go/tui"
	"sokit-go/utils"
)

const usage = `sokit-go —— TCP/UDP 调试与端口转发工具

用法:
  sokit-go [web] [选项]                    启动 Web 界面（默认，自动打开浏览器）
  sokit-go client [选项] HOST:PORT         连接服务器，键盘/标准输入发送，收到的数据打印到标准输出
  sokit-go server [选项] [HOST:]PORT       启动服务器，标准输入的每一行发送给所有客户端
  sokit-go forward [选项] LOCAL TARGET...  端口转发，例如 forward :9000 10.0.0.5:3306
  sokit-go forward -saved                  运行 Web 界面中保存的全部转发（无界面常驻）
  sokit-go ports [端口|关键字]             查看端口占用；ports -k 8080 结束占用 8080 的进程
  sokit-go tui                             终端交互界面
  sokit-go version                         显示版本

通用选项:
  -data DIR   数据目录（config.ini、sokit.db、logs/），默认见 README

各子命令的详细选项: sokit-go <子命令> -h
`

// Main 解析命令行并运行，返回进程退出码
func Main(args []string, version string) int {
	if len(args) == 0 {
		return runWeb(nil, version)
	}
	cmd, rest := args[0], args[1:]
	var err error
	switch cmd {
	case "web":
		return runWeb(rest, version)
	case "client", "c":
		err = runClient(rest)
	case "server", "s":
		err = runServer(rest)
	case "forward", "f":
		err = runForward(rest)
	case "ports", "port", "p":
		err = runPorts(rest)
	case "tui":
		err = runTUI(rest, version)
	case "version", "-version", "--version", "-v":
		fmt.Printf("sokit-go %s (%s/%s, %s)\n", webapp.DisplayVersion(version), runtime.GOOS, runtime.GOARCH, runtime.Version())
		return 0
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
		return 0
	default:
		if strings.HasPrefix(cmd, "-") { // sokit-go -addr :9999 等价于 sokit-go web -addr :9999
			return runWeb(args, version)
		}
		fmt.Fprintf(os.Stderr, "未知的子命令: %s\n\n%s", cmd, usage)
		return 2
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	return 0
}

func newFlagSet(name, synopsis string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "用法: sokit-go %s\n\n选项:\n", synopsis)
		fs.PrintDefaults()
	}
	return fs
}

// quietLogger 命令行模式：不写日志文件，内部日志仅在 -v 时输出到标准错误，避免混入数据输出
func quietLogger(verbose bool) {
	opts := utils.LoggerOptions{Console: io.Discard, MinLevel: utils.LogLevelError}
	if verbose {
		opts = utils.LoggerOptions{Console: os.Stderr, MinLevel: utils.LogLevelInfo}
	}
	utils.ConfigureLogger(opts)
}

func runWeb(args []string, version string) int {
	fs := newFlagSet("web", "[web] [选项]")
	addr := fs.String("addr", "", "监听地址，如 127.0.0.1:18088 或 0.0.0.0:18088（默认取 config.ini 的 listen_host/default_port）")
	noBrowser := fs.Bool("no-browser", false, "启动后不自动打开浏览器")
	dev := fs.String("dev", "", "开发模式：从指定目录（如 web）读取前端资源并禁用缓存")
	dataDir := fs.String("data", "", "数据目录")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *dataDir != "" {
		utils.SetDataDir(*dataDir)
	}

	app, err := webapp.New(webapp.Options{
		Addr:        *addr,
		OpenBrowser: !*noBrowser,
		DevAssets:   *dev,
		Version:     version,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	if err := app.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	return 0
}

func runTUI(args []string, version string) error {
	fs := newFlagSet("tui", "tui [选项]")
	dataDir := fs.String("data", "", "数据目录（与 Web 界面共用保存的转发配置）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir != "" {
		utils.SetDataDir(*dataDir)
	}
	// TUI 占用终端，日志只写文件
	utils.ConfigureLogger(utils.LoggerOptions{Dir: utils.DataPath("logs"), MinLevel: utils.LogLevelWarn})
	return tui.Run(version)
}
