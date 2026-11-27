// Package ports 检测本机监听的端口及占用它们的进程，并提供结束进程的能力。
//
// 各平台实现：
//   - macOS：netstat -anv（含所有用户的 socket 与 PID）+ ps（进程名/用户/命令行），老系统回退 lsof
//   - Linux：/proc/net/{tcp,tcp6,udp,udp6} + /proc/<pid>/fd（非 root 时无法看到其他用户的进程，按 uid 与常见端口推测）
//   - Windows：netstat -ano + tasklist
package ports

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Entry 一个监听中的端口及其进程（同一进程在 IPv4/IPv6 上的监听合并为一条）
type Entry struct {
	Proto   string   `json:"proto"` // TCP / UDP
	Port    int      `json:"port"`
	Addrs   []string `json:"addrs"`
	PID     int      `json:"pid"` // 0 表示无法获取
	Process string   `json:"process"`
	Path    string   `json:"path,omitempty"`
	Command string   `json:"command,omitempty"`
	User    string   `json:"user,omitempty"`
	Guess   string   `json:"guess,omitempty"` // 按常见端口推测的服务
	Self    bool     `json:"self,omitempty"`  // 本程序

	// 以下仅在 Query 结果中填充
	KillCmd  string `json:"kill_cmd,omitempty"`
	ForceCmd string `json:"force_cmd,omitempty"`
}

// Snapshot 一次扫描结果
type Snapshot struct {
	Entries []Entry   `json:"entries"`
	OS      string    `json:"os"`
	Notes   []string  `json:"notes,omitempty"`
	At      time.Time `json:"at"`
}

// Command 可复制执行的命令
type Command struct {
	Label string `json:"label"`
	Cmd   string `json:"cmd"`
}

// Detail 某个端口的占用详情
type Detail struct {
	Port     int               `json:"port"`
	Entries  []Entry           `json:"entries"`
	Guess    string            `json:"guess,omitempty"`
	Bind     map[string]string `json:"bind,omitempty"` // 未发现监听进程时的绑定测试结果
	Commands []Command         `json:"commands"`
	Notes    []string          `json:"notes,omitempty"`
}

// sock 平台层返回的原始 socket
type sock struct {
	proto string
	addr  string
	port  int
	pid   int
	uid   int // -1 未知
	inode uint64
	name  string // 平台层直接给出的进程名（如 netstat 的 process 列）
}

// procInfo 进程信息
type procInfo struct {
	name, path, cmd, user string
}

// List 扫描本机所有监听中的 TCP 端口与已绑定的 UDP 端口
func List() (*Snapshot, error) {
	socks, notes, err := listSockets()
	if err != nil {
		return nil, err
	}
	pids := map[int]bool{}
	for _, s := range socks {
		if s.pid > 0 {
			pids[s.pid] = true
		}
	}
	infos := processInfo(pids)
	self := os.Getpid()

	merged := map[string]*Entry{}
	var order []string
	for _, s := range socks {
		key := fmt.Sprintf("%s|%d|%d", s.proto, s.port, s.pid)
		if s.pid == 0 {
			key += "|" + strconv.Itoa(s.uid) // 未知进程按用户区分
		}
		e := merged[key]
		if e == nil {
			e = &Entry{Proto: s.proto, Port: s.port, PID: s.pid, Self: s.pid == self, Guess: GuessService(s.proto, s.port)}
			if info, ok := infos[s.pid]; ok {
				e.Process, e.Path, e.Command, e.User = info.name, info.path, info.cmd, info.user
			}
			if e.Process == "" {
				e.Process = s.name
			}
			if e.User == "" && s.uid >= 0 {
				e.User = lookupUser(s.uid)
			}
			merged[key] = e
			order = append(order, key)
		}
		if !contains(e.Addrs, s.addr) {
			e.Addrs = append(e.Addrs, s.addr)
		}
	}

	entries := make([]Entry, 0, len(order))
	for _, k := range order {
		e := merged[k]
		sort.Slice(e.Addrs, func(i, j int) bool { return addrRank(e.Addrs[i]) < addrRank(e.Addrs[j]) })
		entries = append(entries, *e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Port != entries[j].Port {
			return entries[i].Port < entries[j].Port
		}
		if entries[i].Proto != entries[j].Proto {
			return entries[i].Proto < entries[j].Proto
		}
		return entries[i].PID < entries[j].PID
	})
	return &Snapshot{Entries: entries, OS: runtime.GOOS, Notes: notes, At: time.Now()}, nil
}

// Query 查询某个端口的占用详情
func Query(port int) (*Detail, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("端口必须是 1-65535: %d", port)
	}
	snap, err := List()
	if err != nil {
		return nil, err
	}
	d := &Detail{Port: port, Entries: []Entry{}, Notes: snap.Notes}
	unknown := false
	for _, e := range snap.Entries {
		if e.Port != port {
			continue
		}
		if e.PID > 0 {
			e.KillCmd, e.ForceCmd = killCommands(e.PID)
		} else {
			unknown = true
		}
		d.Entries = append(d.Entries, e)
	}
	d.Guess = GuessService("", port)
	if len(d.Entries) == 0 {
		d.Bind = map[string]string{"TCP": bindTest("tcp", port), "UDP": bindTest("udp", port)}
	}
	d.Commands = lookupCommands(port, unknown)
	return d, nil
}

// Kill 结束进程。force=false 时先礼后兵（Unix 发 SIGTERM，Windows 不带 /F）
func Kill(pid int, force bool) error {
	if pid <= 1 || (runtime.GOOS == "windows" && pid == 4) {
		return fmt.Errorf("拒绝结束系统进程（PID %d）", pid)
	}
	if pid == os.Getpid() {
		return errors.New("这是 sokit-go 自身的进程，不能在这里结束")
	}
	if runtime.GOOS == "windows" {
		args := []string{"/PID", strconv.Itoa(pid)}
		if force {
			args = append([]string{"/F"}, args...)
		}
		out, err := exec.Command("taskkill", args...).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if !utf8.ValidString(msg) || msg == "" {
				msg = err.Error()
			}
			return fmt.Errorf("taskkill 失败（可能需要以管理员身份运行）：%s", msg)
		}
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := p.Signal(sig); err != nil {
		switch {
		case errors.Is(err, os.ErrProcessDone), errors.Is(err, syscall.ESRCH):
			return fmt.Errorf("进程 %d 已经退出", pid)
		case errors.Is(err, os.ErrPermission), errors.Is(err, syscall.EPERM):
			k, f := killCommands(pid)
			cmd := k
			if force {
				cmd = f
			}
			return fmt.Errorf("权限不足：该进程属于其他用户，请在终端执行 sudo %s", cmd)
		}
		return err
	}
	return nil
}

// Find 返回当前监听 port 的 pid 对应条目（用于结束前校验，避免 PID 已被复用）
func Find(port, pid int) (*Entry, error) {
	snap, err := List()
	if err != nil {
		return nil, err
	}
	for _, e := range snap.Entries {
		if e.Port == port && e.PID == pid {
			e := e
			return &e, nil
		}
	}
	return nil, fmt.Errorf("PID %d 已不再占用端口 %d，请刷新后重试", pid, port)
}

// WaitReleased 等待 pid 不再占用 port，返回是否已释放
func WaitReleased(port, pid int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := Find(port, pid); err != nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func killCommands(pid int) (string, string) {
	p := strconv.Itoa(pid)
	if runtime.GOOS == "windows" {
		return "taskkill /PID " + p, "taskkill /F /PID " + p
	}
	return "kill " + p, "kill -9 " + p
}

func lookupCommands(port int, unknownPID bool) []Command {
	p := strconv.Itoa(port)
	switch runtime.GOOS {
	case "windows":
		return []Command{{"查看占用", "netstat -ano | findstr :" + p}}
	case "darwin":
		cmds := []Command{{"查看占用", "lsof -nP -i :" + p}}
		if unknownPID {
			cmds = append(cmds, Command{"以管理员查看", "sudo lsof -nP -i :" + p})
		}
		return append(cmds, Command{"按端口结束全部进程", "lsof -t -i :" + p + " | xargs kill"})
	default:
		cmds := []Command{{"查看占用", "ss -lntup 'sport = :" + p + "'"}}
		if unknownPID {
			cmds = append(cmds, Command{"以 root 查看", "sudo ss -lntup 'sport = :" + p + "'"})
		}
		return append(cmds, Command{"按端口结束全部进程", "sudo fuser -k " + p + "/tcp"})
	}
}

// bindTest 尝试在所有网卡上绑定该端口，作为「未发现监听进程」时的补充判断
func bindTest(network string, port int) string {
	addr := net.JoinHostPort("", strconv.Itoa(port))
	var err error
	if network == "tcp" {
		var l net.Listener
		if l, err = net.Listen("tcp", addr); err == nil {
			l.Close()
		}
	} else {
		var c net.PacketConn
		if c, err = net.ListenPacket("udp", addr); err == nil {
			c.Close()
		}
	}
	switch {
	case err == nil:
		return "可用"
	case errors.Is(err, syscall.EACCES) || strings.Contains(err.Error(), "permission denied"):
		return "无权限（1024 以下端口需要管理员权限）"
	case errors.Is(err, syscall.EADDRINUSE) || strings.Contains(err.Error(), "address already in use") ||
		strings.Contains(err.Error(), "Only one usage"):
		return "被占用（未能识别占用进程）"
	default:
		return "不可用：" + err.Error()
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// addrRank 让通配地址排在前面
func addrRank(a string) int {
	switch a {
	case "0.0.0.0", "*":
		return 0
	case "::":
		return 1
	}
	if strings.Contains(a, ":") {
		return 3
	}
	return 2
}

// GuessService 按常见端口推测服务（proto 为空表示不区分协议）
func GuessService(proto string, port int) string {
	if proto == "UDP" {
		if s, ok := udpServices[port]; ok {
			return s
		}
	}
	if s, ok := wellKnown[port]; ok {
		return s
	}
	if proto == "" {
		if s, ok := udpServices[port]; ok {
			return s
		}
	}
	return ""
}

var udpServices = map[int]string{
	53: "DNS", 67: "DHCP 服务端", 68: "DHCP 客户端", 69: "TFTP", 123: "NTP", 137: "NetBIOS 名称服务", 138: "NetBIOS 数据报",
	161: "SNMP", 162: "SNMP Trap", 500: "IPsec IKE", 514: "Syslog", 1900: "SSDP/UPnP", 4500: "IPsec NAT-T",
	5353: "mDNS / Bonjour", 5355: "LLMNR",
}

var wellKnown = map[int]string{
	20: "FTP 数据", 21: "FTP", 22: "SSH", 23: "Telnet", 25: "SMTP", 53: "DNS", 80: "HTTP", 110: "POP3",
	111: "RPC portmapper", 135: "Windows RPC", 139: "NetBIOS/SMB", 143: "IMAP", 389: "LDAP", 443: "HTTPS",
	445: "SMB 文件共享", 465: "SMTPS", 587: "SMTP 提交", 631: "CUPS 打印", 636: "LDAPS", 873: "rsync",
	993: "IMAPS", 995: "POP3S", 1080: "SOCKS 代理", 1433: "SQL Server", 1521: "Oracle", 1883: "MQTT",
	2049: "NFS", 2181: "ZooKeeper", 2375: "Docker API", 2376: "Docker API (TLS)", 2379: "etcd",
	3000: "开发服务器（Node/Grafana 等）", 3306: "MySQL", 3389: "远程桌面 RDP", 4200: "Angular 开发服务器",
	5000: "Flask / macOS 隔空播放", 5173: "Vite 开发服务器", 5432: "PostgreSQL", 5672: "RabbitMQ",
	5900: "VNC / 屏幕共享", 6379: "Redis", 6443: "Kubernetes API", 7000: "macOS 隔空播放 / Cassandra",
	8000: "HTTP 备用", 8080: "HTTP 备用 / 代理", 8081: "HTTP 备用", 8443: "HTTPS 备用", 8888: "HTTP 备用 / Jupyter",
	9000: "PHP-FPM / MinIO", 9090: "Prometheus", 9092: "Kafka", 9200: "Elasticsearch", 9300: "Elasticsearch 集群",
	11211: "Memcached", 15672: "RabbitMQ 管理界面", 18088: "sokit-go Web 界面", 27017: "MongoDB",
}
