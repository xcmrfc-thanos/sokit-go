package cli

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"

	"sokit-go/internal/ports"
)

func runPorts(args []string) error {
	fs := newFlagSet("ports", "ports [选项] [端口|关键字]\n\n例如:\n  sokit-go ports              列出所有监听中的端口\n  sokit-go ports mysql        按进程名/命令行过滤\n  sokit-go ports 8080         查看 8080 被谁占用\n  sokit-go ports -k 8080      结束占用 8080 的进程（会先确认）")
	tcpOnly := fs.Bool("t", false, "只显示 TCP")
	udpOnly := fs.Bool("u", false, "只显示 UDP")
	kill := fs.Bool("k", false, "结束占用指定端口的进程")
	force := fs.Bool("9", false, "与 -k 一起使用：强制结束（SIGKILL / taskkill /F）")
	yes := fs.Bool("y", false, "与 -k 一起使用：不询问直接结束")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	quietLogger(false)
	if len(pos) > 1 {
		fs.Usage()
		return errors.New("最多指定一个端口或关键字")
	}
	arg := ""
	if len(pos) == 1 {
		arg = pos[0]
	}
	port, isPort := 0, false
	if n, err := strconv.Atoi(arg); err == nil {
		port, isPort = n, true
	}
	if *kill && !isPort {
		return errors.New("-k 需要指定端口号，例如 sokit-go ports -k 8080")
	}

	if !isPort {
		snap, err := ports.List()
		if err != nil {
			return err
		}
		var rows []ports.Entry
		kw := strings.ToLower(arg)
		for _, e := range snap.Entries {
			if (*tcpOnly && e.Proto != "TCP") || (*udpOnly && e.Proto != "UDP") {
				continue
			}
			if kw != "" && !strings.Contains(strings.ToLower(e.Process+" "+e.Command+" "+e.User), kw) {
				continue
			}
			rows = append(rows, e)
		}
		printPortTable(rows)
		for _, n := range snap.Notes {
			warn("%s", n)
		}
		return nil
	}

	d, err := ports.Query(port)
	if err != nil {
		return err
	}
	var entries []ports.Entry
	for _, e := range d.Entries {
		if (*tcpOnly && e.Proto != "TCP") || (*udpOnly && e.Proto != "UDP") {
			continue
		}
		entries = append(entries, e)
	}
	printPortDetail(d, entries)
	if !*kill {
		return nil
	}

	var targets []ports.Entry
	seen := map[int]bool{}
	for _, e := range entries {
		if e.PID > 0 && !e.Self && !seen[e.PID] {
			seen[e.PID] = true
			targets = append(targets, e)
		}
	}
	if len(targets) == 0 {
		return errors.New("没有可以结束的进程（进程信息未知时请按上面的命令以管理员身份执行）")
	}
	how := "结束"
	if *force {
		how = "强制结束"
	}
	if !*yes {
		if !isTerminal(os.Stdin) {
			return errors.New("非交互环境下请加 -y 确认")
		}
		fmt.Fprintf(os.Stderr, "确认%s以上 %d 个进程？[y/N] ", how, len(targets))
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			info("已取消")
			return nil
		}
	}
	failed := 0
	for _, e := range targets {
		if err := ports.Kill(e.PID, *force); err != nil {
			warn("PID %d (%s): %v", e.PID, e.Process, err)
			failed++
			continue
		}
		if ports.WaitReleased(port, e.PID, 2*time.Second) {
			info("已%s PID %d (%s)，端口已释放", how, e.PID, e.Process)
		} else {
			warn("已向 PID %d 发送信号，但端口仍被占用%s", e.PID, map[bool]string{false: "，可加 -9 强制结束", true: ""}[*force])
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d 个进程结束失败", failed)
	}
	return nil
}

func pad(s string, w int) string {
	s = runewidth.Truncate(s, w, "…")
	return s + strings.Repeat(" ", w-runewidth.StringWidth(s))
}

func printPortTable(rows []ports.Entry) {
	if len(rows) == 0 {
		info("没有找到监听中的端口")
		return
	}
	fmt.Printf("%s %s %s %s %s %s\n", pad("协议", 4), pad("端口", 6), pad("PID", 7), pad("用户", 12), pad("进程", 28), "监听地址")
	for _, e := range rows {
		pid, proc := "-", e.Process
		if e.PID > 0 {
			pid = strconv.Itoa(e.PID)
		}
		if proc == "" {
			proc = "?"
			if e.Guess != "" {
				proc = "?（可能是 " + e.Guess + "）"
			}
		}
		if e.Self {
			proc += "（本程序）"
		}
		fmt.Printf("%s %s %s %s %s %s\n", pad(e.Proto, 4), pad(strconv.Itoa(e.Port), 6), pad(pid, 7), pad(e.User, 12), pad(proc, 28), strings.Join(e.Addrs, ", "))
	}
	fmt.Fprintf(os.Stderr, "共 %d 条；查看详情：sokit-go ports <端口>\n", len(rows))
}

func printPortDetail(d *ports.Detail, entries []ports.Entry) {
	title := fmt.Sprintf("端口 %d", d.Port)
	if d.Guess != "" {
		title += "（常见用途：" + d.Guess + "）"
	}
	fmt.Println(title)
	if len(entries) == 0 {
		fmt.Println("  未发现监听该端口的进程")
		for _, k := range []string{"TCP", "UDP"} {
			if v, ok := d.Bind[k]; ok {
				fmt.Printf("  %s 绑定测试：%s\n", k, v)
			}
		}
	}
	for _, e := range entries {
		name := e.Process
		if name == "" {
			name = "未知进程"
		}
		fmt.Printf("\n  %s  [%s]%s\n", name, e.Proto, map[bool]string{true: " 本程序", false: ""}[e.Self])
		line := func(k, v string) {
			if v != "" {
				fmt.Printf("    %s %s\n", pad(k, 8), v)
			}
		}
		if e.PID > 0 {
			line("PID", strconv.Itoa(e.PID))
		} else {
			line("PID", "无法获取（需要管理员权限）")
			if e.Guess != "" {
				line("推测", "可能是 "+e.Guess)
			}
		}
		line("用户", e.User)
		line("监听地址", strings.Join(e.Addrs, ", "))
		line("程序", e.Path)
		line("命令行", e.Command)
		if e.KillCmd != "" {
			line("结束", e.KillCmd+"    （强制："+e.ForceCmd+"）")
		}
	}
	if len(d.Commands) > 0 {
		fmt.Println()
		for _, c := range d.Commands {
			fmt.Printf("  %s  %s\n", pad(c.Label, 18), c.Cmd)
		}
	}
	for _, n := range d.Notes {
		warn("%s", n)
	}
}
