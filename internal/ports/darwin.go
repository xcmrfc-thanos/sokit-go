//go:build darwin

package ports

import (
	"os/exec"
	"strconv"
	"strings"
)

// listSockets 合并两路数据：
//   - netstat -anv：包含所有用户的 socket 与 process:pid（新系统）；某些启动环境下系统会限制其读取 inet socket
//   - lsof：当前用户可见的进程，补全 PID 并补充 netstat 未列出的条目
func listSockets() ([]sock, []string, error) {
	nsOut, nsErr := exec.Command("netstat", "-anv").Output()
	socks := append(parseDarwinNetstat(nsOut, "TCP"), parseDarwinNetstat(nsOut, "UDP")...)
	fromNetstat := len(socks)

	lsOut, lsErr := exec.Command("lsof", "+c", "0", "-nP", "-iTCP", "-sTCP:LISTEN", "-iUDP", "-FpcPn").Output()
	extra := parseLsofF(lsOut)
	if nsErr != nil && lsErr != nil {
		return nil, nil, nsErr
	}

	key := func(s sock) string { return s.proto + "|" + strconv.Itoa(s.port) + "|" + strconv.Itoa(s.pid) }
	byPort := map[string][]sock{}
	for _, l := range extra {
		k := l.proto + "|" + strconv.Itoa(l.port)
		byPort[k] = append(byPort[k], l)
	}
	covered := map[string]bool{}
	for i := range socks {
		if socks[i].pid == 0 {
			if c := byPort[socks[i].proto+"|"+strconv.Itoa(socks[i].port)]; len(c) > 0 {
				socks[i].pid, socks[i].name = c[0].pid, c[0].name
			}
		}
		covered[key(socks[i])] = true
	}
	for _, l := range extra {
		if !covered[key(l)] {
			socks = append(socks, l)
			covered[key(l)] = true
		}
	}

	var notes []string
	unresolved := 0
	for _, s := range socks {
		if s.pid == 0 {
			unresolved++
		}
	}
	if fromNetstat == 0 && len(extra) > 0 {
		notes = append(notes, "系统限制了读取完整的端口列表，当前只显示本用户进程占用的端口；完整列表可在终端执行 sudo lsof -nP -iTCP -sTCP:LISTEN")
	} else if unresolved > 0 {
		notes = append(notes, "部分端口属于其他用户的进程，需要管理员权限才能查看（sudo lsof -nP -i）")
	}
	return socks, notes, nil
}

func processInfo(pids map[int]bool) map[int]procInfo {
	if len(pids) == 0 {
		return nil
	}
	list := make([]string, 0, len(pids))
	for pid := range pids {
		list = append(list, strconv.Itoa(pid))
	}
	arg := strings.Join(list, ",")
	out, _ := exec.Command("ps", "-o", "pid=,user=,comm=", "-p", arg).Output()
	infos := parsePS(out)
	args, _ := exec.Command("ps", "-ww", "-o", "pid=,args=", "-p", arg).Output()
	for pid, cmd := range parsePSArgs(args) {
		info := infos[pid]
		info.cmd = cmd
		infos[pid] = info
	}
	return infos
}
