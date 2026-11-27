// sokit-go：TCP/UDP 调试与端口转发工具。
//
//	sokit-go [web]            启动 Web 界面（默认）
//	sokit-go client ...       命令行客户端
//	sokit-go server ...       命令行服务端
//	sokit-go forward ...      命令行端口转发
//	sokit-go tui              终端交互界面
package main

import (
	"os"

	"sokit-go/cli"
)

// version 发布构建时通过 -ldflags "-X main.version=v1.2.3" 注入
var version = "dev"

func main() {
	os.Exit(cli.Main(os.Args[1:], version))
}
