package ports

import (
	"net"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestParseDarwinNetstat(t *testing.T) {
	tcp := []byte(`Active Internet connections (including servers)
Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)          rxbytes      txbytes  rhiwat  shiwat          process:pid    state  options           gencnt    flags   flags1 usecnt rtncnt fltrs
tcp4       0      0  192.168.1.2.59787      104.16.9.34.443        ESTABLISHED          346          967  131776  131860           goland:11888  00102 00000000 00000000004e5f1a 00000080 04000900      2      0 000000
tcp46      0      0  *.8080                 *.*                    LISTEN                 0            0  131072  131072      Lark Helper:25566  00100 00000006 0000000000001234 00000000 00000900      1      0 000000
tcp4       0      0  127.0.0.1.4224         *.*                    LISTEN                 0            0  131072  131072              dbx:6520  00100 00000006 0000000000001235 00000000 00000900      1      0 000000
tcp6       0      0  ::1.631                *.*                    LISTEN                 0            0  131072  131072        cupsd:400     00100 00000006 0000000000001236 00000000 00000900      1      0 000000
tcp6       0      0  *.22                   *.*                    LISTEN
`)
	got := parseDarwinNetstat(tcp, "TCP")
	if len(got) != 4 {
		t.Fatalf("应解析出 4 个监听，实际 %d: %+v", len(got), got)
	}
	want := []sock{
		{proto: "TCP", addr: "0.0.0.0", port: 8080, pid: 25566, name: "Lark Helper"},
		{proto: "TCP", addr: "127.0.0.1", port: 4224, pid: 6520, name: "dbx"},
		{proto: "TCP", addr: "::1", port: 631, pid: 400, name: "cupsd"},
		{proto: "TCP", addr: "::", port: 22, pid: 0},
	}
	for i, w := range want {
		g := got[i]
		if g.addr != w.addr || g.port != w.port || g.pid != w.pid || g.name != w.name {
			t.Errorf("#%d = %+v, want %+v", i, g, w)
		}
	}
	udp := []byte(`Proto Recv-Q Send-Q  Local Address          Foreign Address        rxbytes      txbytes  rhiwat  shiwat          process:pid    state  options
udp4       0      0  192.168.1.2.64794      110.249.199.78.443         5738         3528 1048576   29040        DoubaoIme:23142  00102 00000000
udp4       0      0  *.5353                 *.*                           0            0  786896    9216    mDNSResponder:312  00000 00000000
`)
	u := parseDarwinNetstat(udp, "UDP")
	if len(u) != 1 || u[0].port != 5353 || u[0].pid != 312 || u[0].name != "mDNSResponder" {
		t.Fatalf("UDP 解析不符: %+v", u)
	}
}

func TestParseProcNet(t *testing.T) {
	tcp := []byte(`  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0
   1: 0100007F:1F90 0100007F:D2F0 01 00000000:00000000 00:00000000 00000000  1000        0 12346 1 0000000000000000 100 0 0 10 0
   2: 00000000:0016 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 999 1 0000000000000000 100 0 0 10 0
`)
	s := parseProcNet(tcp, "TCP", false)
	if len(s) != 2 || s[0].addr != "127.0.0.1" || s[0].port != 8080 || s[0].inode != 12345 || s[0].uid != 1000 ||
		s[1].addr != "0.0.0.0" || s[1].port != 22 || s[1].uid != 0 {
		t.Fatalf("tcp 解析不符: %+v", s)
	}
	tcp6 := []byte(`  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 777 1
   1: 00000000000000000000000001000000:0277 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 778 1
`)
	s6 := parseProcNet(tcp6, "TCP", true)
	if len(s6) != 2 || s6[0].addr != "::" || s6[0].port != 8080 || s6[1].addr != "::1" || s6[1].port != 631 {
		t.Fatalf("tcp6 解析不符: %+v", s6)
	}
	udp := []byte(`  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode ref pointer drops
  1: 00000000:14E9 00000000:0000 07 00000000:00000000 00:00000000 00000000   101        0 555 2 0000000000000000 0
  2: 0100007F:9C40 0100007F:0035 01 00000000:00000000 00:00000000 00000000  1000        0 556 2 0000000000000000 0
`)
	su := parseProcNet(udp, "UDP", false)
	if len(su) != 1 || su[0].port != 5353 || su[0].uid != 101 {
		t.Fatalf("udp 解析不符（已连接的应被忽略）: %+v", su)
	}
}

func TestParseWindows(t *testing.T) {
	ns := []byte(`
活动连接

  协议  本地地址          外部地址        状态           PID
  TCP    0.0.0.0:135            0.0.0.0:0              LISTENING       1012
  TCP    0.0.0.0:445            0.0.0.0:0              LISTENING       4
  TCP    127.0.0.1:5939         127.0.0.1:49710        ESTABLISHED     3880
  TCP    [::]:135               [::]:0                 LISTENING       1012
  TCP    [fe80::1%12]:2869      [::]:0                 LISTENING       4
  UDP    0.0.0.0:500            *:*                                    3456
  UDP    [::]:5353              *:*                                    2288
`)
	s := parseWindowsNetstat(ns)
	if len(s) != 6 {
		t.Fatalf("应解析出 6 个监听，实际 %d: %+v", len(s), s)
	}
	if s[0].port != 135 || s[0].pid != 1012 || s[2].addr != "::" || s[3].addr != "fe80::1" || s[4].proto != "UDP" || s[4].pid != 3456 {
		t.Fatalf("解析不符: %+v", s)
	}
	tl := []byte("\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n\"svchost.exe\",\"1012\",\"Services\",\"0\",\"12,345 K\"\r\n")
	m := parseTasklist(tl)
	if m[1012].name != "svchost.exe" {
		t.Fatalf("tasklist 解析不符: %+v", m)
	}
}

func TestParsePSAndLsof(t *testing.T) {
	ps := parsePS([]byte("  400 root     /usr/sbin/cupsd\n25566 alice /Applications/Lark.app/Contents/Frameworks/Lark Helper.app/Contents/MacOS/Lark Helper\n"))
	if ps[400].name != "cupsd" || ps[400].user != "root" || ps[25566].name != "Lark (Lark Helper)" {
		t.Fatalf("ps 解析不符: %+v", ps)
	}
	args := parsePSArgs([]byte("  400 /usr/sbin/cupsd -l\n"))
	if args[400] != "/usr/sbin/cupsd -l" {
		t.Fatalf("ps args 解析不符: %q", args[400])
	}
	l := parseLsofF([]byte("p6520\ncdbx\nf20\nPTCP\nn127.0.0.1:4224\np99\ncnode\nf3\nPUDP\nn*:5353\nf4\nPTCP\nn127.0.0.1:1->127.0.0.1:2\nf5\nPTCP\nn[::1]:631\n"))
	if len(l) != 3 || l[0].pid != 6520 || l[0].addr != "127.0.0.1" || l[0].port != 4224 ||
		l[1].name != "node" || l[1].addr != "0.0.0.0" || l[1].proto != "UDP" || l[2].addr != "::1" || l[2].port != 631 {
		t.Fatalf("lsof 解析不符: %+v", l)
	}
}

func TestGuess(t *testing.T) {
	if GuessService("TCP", 3306) != "MySQL" || GuessService("UDP", 53) != "DNS" || GuessService("", 5353) == "" || GuessService("TCP", 54321) != "" {
		t.Fatal("常见端口推测不符")
	}
}

// 真实环境：开一个监听，应能识别出是本进程
func TestListFindsOwnListener(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip()
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	d, err := Query(port)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Entries) != 1 {
		t.Fatalf("应找到 1 个监听，实际 %+v", d.Entries)
	}
	e := d.Entries[0]
	if e.PID != os.Getpid() || !e.Self || e.Proto != "TCP" || e.Process == "" || e.KillCmd == "" {
		t.Fatalf("条目不符: %+v", e)
	}
	if err := Kill(e.PID, false); err == nil {
		t.Fatal("应拒绝结束自身进程")
	}
	l.Close()
	if !WaitReleased(port, os.Getpid(), 3*time.Second) {
		t.Fatal("关闭监听后应检测到端口已释放")
	}
	free, _ := Query(port)
	if len(free.Entries) != 0 || free.Bind["TCP"] != "可用" {
		t.Fatalf("空闲端口详情不符: %+v", free)
	}
}

// 真实环境：结束一个子进程占用的端口
func TestKillChildProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 上未在此环境验证")
	}
	if os.Getenv("SOKIT_PORTS_CHILD") != "" {
		l, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("SOKIT_PORTS_CHILD"))
		if err != nil {
			os.Exit(3)
		}
		defer l.Close()
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	probe, _ := net.Listen("tcp", "127.0.0.1:0")
	port := probe.Addr().(*net.TCPAddr).Port
	probe.Close()

	cmd := execSelf(t, "-test.run=TestKillChildProcess")
	cmd.Env = append(os.Environ(), "SOKIT_PORTS_CHILD="+strconv.Itoa(port))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	var e *Entry
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if e, _ = Find(port, cmd.Process.Pid); e != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if e == nil {
		t.Fatal("未检测到子进程的监听")
	}
	if err := Kill(e.PID, false); err != nil {
		t.Fatal(err)
	}
	if !WaitReleased(port, e.PID, 3*time.Second) {
		t.Fatal("结束后端口应释放")
	}
	cmd.Wait()
}
