package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"sokit-go/network"
)

const serverHelp = `命令（以 / 开头，其余输入发送给所有客户端）:
  /list              列出连接
  /to N 内容         只发送给第 N 个连接
  /kick N            断开第 N 个连接
  /help              显示帮助
  /quit              退出`

func runServer(args []string) error {
	fs := newFlagSet("server", "server [选项] [HOST:]PORT")
	udp := fs.Bool("u", false, "使用 UDP（默认 TCP）")
	hexMode := fs.Bool("hex", false, "HEX 模式：输入按十六进制解析，收到的数据以十六进制显示")
	echo := fs.Bool("echo", false, "回显模式：把收到的数据原样发回给发送方")
	eolName := fs.String("eol", "lf", "终端逐行发送时追加的换行符: lf / crlf / cr / none")
	maxClients := fs.Int("max", 0, "最大客户端数（0 不限制）")
	idle := fs.Duration("udp-idle", network.DefaultUDPIdleTimeout, "UDP 对端无数据多久后视为断开")
	verbose := fs.Bool("v", false, "输出内部日志")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		fs.Usage()
		return errors.New("需要指定监听端口，例如 server :9000")
	}
	quietLogger(*verbose)
	eol, err := lineEnding(*eolName)
	if err != nil {
		return err
	}
	host, port, err := splitAddr(pos[0], "")
	if err != nil {
		return err
	}

	out := printer{tty: isTerminal(os.Stdout), hexMode: *hexMode}
	srv := network.NewServer()
	srv.MaxClients = *maxClients
	srv.UDPIdleTimeout = *idle

	// 连接编号：便于在终端里用 /to N、/kick N 指定连接
	var mu sync.Mutex
	numbers := map[string]int{}
	next := 0
	num := func(c *network.Connection) int {
		mu.Lock()
		defer mu.Unlock()
		if n, ok := numbers[c.ID]; ok {
			return n
		}
		next++
		numbers[c.ID] = next
		return next
	}

	srv.OnClientConnected = func(c *network.Connection) { info("#%d %s 已连接", num(c), c.Address) }
	srv.OnClientDisconnected = func(c *network.Connection) {
		info("#%d %s 已断开", num(c), c.Address)
		mu.Lock()
		delete(numbers, c.ID)
		mu.Unlock()
	}
	srv.OnNotice = func(msg string) { warn("%s", msg) }
	srv.OnDataReceived = func(c *network.Connection, data []byte) {
		out.data(fmt.Sprintf("#%d %s ←", num(c), c.Address), data)
		if *echo {
			c.Send(data)
		}
	}

	proto := "TCP"
	if *udp {
		proto = "UDP"
	}
	if err := srv.StartOn(host, port, proto); err != nil {
		return err
	}
	defer srv.Stop()

	tty := isTerminal(os.Stdin)
	info("%s 服务器已在 %s 监听%s", proto, srv.Addr(), map[bool]string{true: "，输入 /help 查看命令，Ctrl+C 退出", false: ""}[tty])

	byNumber := func(arg string) (*network.Connection, error) {
		n, err := strconv.Atoi(strings.TrimPrefix(arg, "#"))
		if err != nil {
			return nil, fmt.Errorf("连接编号无效: %s", arg)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, c := range srv.GetConnections() {
			if numbers[c.ID] == n {
				return c, nil
			}
		}
		return nil, fmt.Errorf("没有编号为 %d 的连接", n)
	}

	// 标准输入结束（如管道输入发完或后台运行）不退出服务器；只有 /quit 或 Ctrl+C 才退出
	quit := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		sc.Buffer(make([]byte, 64*1024), 4<<20)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			if strings.HasPrefix(line, "/") {
				if serverCommand(srv, line, byNumber, num, *hexMode, eol) {
					close(quit)
					return
				}
				continue
			}
			data, err := encodeLine(line, *hexMode, eol)
			if err != nil {
				warn("%v", err)
				continue
			}
			if len(data) == 0 {
				continue
			}
			n, err := srv.SendToAll(data)
			if err != nil {
				warn("发送失败: %v", err)
			}
			if n == 0 && err == nil {
				warn("当前没有客户端连接")
			}
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
	case <-quit:
	}
	info("服务器已停止")
	return nil
}

// serverCommand 执行终端命令，返回是否退出
func serverCommand(srv *network.Server, line string, byNumber func(string) (*network.Connection, error),
	num func(*network.Connection) int, hexMode bool, eol string) bool {
	fields := strings.SplitN(line, " ", 3)
	switch fields[0] {
	case "/quit", "/q", "/exit":
		return true
	case "/help", "/h":
		fmt.Fprintln(os.Stderr, serverHelp)
	case "/list", "/ls":
		conns := srv.GetConnectionInfos()
		if len(conns) == 0 {
			info("当前没有客户端连接")
		}
		for _, ci := range conns {
			c, _ := byID(srv, ci.ID)
			n := 0
			if c != nil {
				n = num(c)
			}
			info("#%d %-22s %s  收 %d B / 发 %d B  已连接 %s", n, ci.Address, ci.Protocol, ci.RxBytes, ci.TxBytes,
				time.Since(ci.ConnectedAt).Round(time.Second))
		}
	case "/to":
		if len(fields) < 3 {
			warn("用法: /to N 内容")
			return false
		}
		c, err := byNumber(fields[1])
		if err != nil {
			warn("%v", err)
			return false
		}
		data, err := encodeLine(fields[2], hexMode, eol)
		if err != nil {
			warn("%v", err)
			return false
		}
		if err := c.Send(data); err != nil {
			warn("%v", err)
		}
	case "/kick":
		if len(fields) < 2 {
			warn("用法: /kick N")
			return false
		}
		c, err := byNumber(fields[1])
		if err != nil {
			warn("%v", err)
			return false
		}
		c.Close()
	default:
		warn("未知命令 %s，输入 /help 查看帮助", fields[0])
	}
	return false
}

func byID(srv *network.Server, id string) (*network.Connection, error) {
	for _, c := range srv.GetConnections() {
		if c.ID == id {
			return c, nil
		}
	}
	return nil, errors.New("not found")
}
