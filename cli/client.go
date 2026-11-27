package cli

import (
	"bufio"
	"errors"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func runClient(args []string) error {
	fs := newFlagSet("client", "client [选项] HOST:PORT")
	udp := fs.Bool("u", false, "使用 UDP（默认 TCP）")
	hexMode := fs.Bool("hex", false, "HEX 模式：输入的每一行按十六进制解析发送，收到的数据以十六进制显示")
	eolName := fs.String("eol", "lf", "终端逐行发送时追加的换行符: lf / crlf / cr / none")
	timeout := fs.Duration("timeout", 10*time.Second, "连接超时")
	verbose := fs.Bool("v", false, "输出内部日志")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		fs.Usage()
		return errors.New("需要且只需要一个目标地址")
	}
	quietLogger(*verbose)
	eol, err := lineEnding(*eolName)
	if err != nil {
		return err
	}
	host, port, err := splitAddr(pos[0], "127.0.0.1")
	if err != nil {
		return err
	}

	network := "tcp"
	if *udp {
		network = "udp"
	}
	conn, err := net.DialTimeout(network, net.JoinHostPort(host, port), *timeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	stdinTTY := isTerminal(os.Stdin)
	out := printer{tty: isTerminal(os.Stdout), hexMode: *hexMode}
	info("已连接 %s://%s（本地 %s）%s", network, conn.RemoteAddr(), conn.LocalAddr(), map[bool]string{true: "，输入内容回车发送，Ctrl+C 退出", false: ""}[stdinTTY])

	recvDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 65535)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				out.data("←", buf[:n])
			}
			if err != nil {
				recvDone <- err
				return
			}
		}
	}()

	sendDone := make(chan error, 1)
	go func() { sendDone <- clientSendLoop(conn, *udp, stdinTTY, *hexMode, eol) }()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	for {
		select {
		case <-sig:
			info("已断开")
			return nil
		case err := <-recvDone:
			if errors.Is(err, io.EOF) {
				info("服务器关闭了连接")
				return nil
			}
			return err
		case err := <-sendDone:
			if err != nil {
				return err
			}
			// 标准输入结束：TCP 半关闭写方向，继续接收直到对端关闭（与 nc 行为一致）；UDP 等待片刻后退出
			if tc, ok := conn.(*net.TCPConn); ok {
				tc.CloseWrite()
			} else {
				select {
				case <-recvDone:
				case <-time.After(time.Second):
				}
				return nil
			}
			sendDone = nil
		}
	}
}

// clientSendLoop 终端输入按行发送；管道输入在文本模式下原样透传字节
func clientSendLoop(conn net.Conn, udp, tty, hexMode bool, eol string) error {
	if !tty && !hexMode {
		if udp {
			buf := make([]byte, 65507)
			for {
				n, err := os.Stdin.Read(buf)
				if n > 0 {
					if _, werr := conn.Write(buf[:n]); werr != nil {
						return werr
					}
				}
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		_, err := io.Copy(conn, os.Stdin)
		return err
	}

	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if !tty {
			line = strings.TrimRight(line, "\r")
		}
		data, err := encodeLine(line, hexMode, eol)
		if err != nil {
			warn("%v", err)
			continue
		}
		if len(data) == 0 {
			continue
		}
		if _, err := conn.Write(data); err != nil {
			return err
		}
	}
	return sc.Err()
}
