package ports

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"net"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// 平台无关的输出解析函数，便于用样例数据在任意系统上测试。

var (
	userCache sync.Map
	pidTok    = regexp.MustCompile(`^(.*):(\d+)$`)
	numTok    = regexp.MustCompile(`^\d+$`)
)

func lookupUser(uid int) string {
	if v, ok := userCache.Load(uid); ok {
		return v.(string)
	}
	name := "uid " + strconv.Itoa(uid)
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		name = u.Username
	}
	userCache.Store(uid, name)
	return name
}

// splitHostPortLoose 解析 "1.2.3.4:80"、"[::]:80"、"*:80"
func splitHostPortLoose(s string) (string, int, bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return "", 0, false
	}
	port, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return "", 0, false
	}
	host := strings.TrimSuffix(strings.TrimPrefix(s[:i], "["), "]")
	if host == "*" {
		host = "0.0.0.0"
	}
	return host, port, true
}

// ---------- macOS: netstat -anv ----------

// parseDarwinNetstat 解析 `netstat -anv -p tcp|udp`。地址形如 192.168.1.2.80、*.5353、::1.631，端口在最后一个点之后。
// 较新的系统在若干数字列之后有 process:pid 列（进程名可能含空格）。
func parseDarwinNetstat(out []byte, proto string) []sock {
	var socks []sock
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 5 || !strings.HasPrefix(strings.ToLower(f[0]), strings.ToLower(proto)) {
			continue
		}
		local, foreign := f[3], f[4]
		rest := f[5:]
		if proto == "TCP" {
			if len(f) < 6 || f[5] != "LISTEN" {
				continue
			}
			rest = f[6:]
		} else if foreign != "*.*" {
			continue // 已连接的 UDP socket 不算监听
		}
		dot := strings.LastIndexByte(local, '.')
		if dot < 0 {
			continue
		}
		port, err := strconv.Atoi(local[dot+1:])
		if err != nil {
			continue
		}
		host := local[:dot]
		if host == "*" {
			host = "0.0.0.0"
			if strings.HasSuffix(f[0], "6") && !strings.HasSuffix(f[0], "46") {
				host = "::"
			}
		}
		if i := strings.IndexByte(host, '%'); i >= 0 {
			host = host[:i]
		}
		s := sock{proto: proto, addr: host, port: port, uid: -1}
		// 跳过数字列，拼接进程名直到出现 name:pid
		i := 0
		for i < len(rest) && numTok.MatchString(rest[i]) {
			i++
		}
		var parts []string
		for ; i < len(rest) && i < 12; i++ {
			parts = append(parts, rest[i])
			if m := pidTok.FindStringSubmatch(rest[i]); m != nil {
				s.pid, _ = strconv.Atoi(m[2])
				parts[len(parts)-1] = m[1]
				s.name = strings.Join(parts, " ")
				break
			}
		}
		socks = append(socks, s)
	}
	return socks
}

// parseLsofF 解析 `lsof -F pcPn` 的字段输出（只保留监听/未连接的 socket）
func parseLsofF(out []byte) []sock {
	var res []sock
	var pid int
	var cmd, proto string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		v := line[1:]
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(v)
		case 'c':
			cmd = v
		case 'P':
			proto = strings.ToUpper(v)
		case 'n':
			if strings.Contains(v, "->") {
				continue
			}
			if host, port, ok := splitHostPortLoose(v); ok {
				res = append(res, sock{proto: proto, addr: host, port: port, pid: pid, name: cmd, uid: -1})
			}
		}
	}
	return res
}

// parsePS 解析 `ps -o pid=,user=,comm=`（comm 可能是含空格的完整路径）
func parsePS(out []byte) map[int]procInfo {
	res := map[int]procInfo{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		path := strings.Join(f[2:], " ")
		res[pid] = procInfo{name: displayName(path), path: path, user: f[1]}
	}
	return res
}

// parsePSArgs 解析 `ps -o pid=,args=`
func parsePSArgs(out []byte) map[int]string {
	res := map[int]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		sp := strings.IndexByte(line, ' ')
		if sp < 0 {
			continue
		}
		if pid, err := strconv.Atoi(line[:sp]); err == nil {
			res[pid] = strings.TrimSpace(line[sp+1:])
		}
	}
	return res
}

// displayName 从可执行文件路径得到显示名；macOS 应用包内的程序显示为「应用名 (程序名)」
func displayName(path string) string {
	base := filepath.Base(path)
	if i := strings.Index(path, ".app/"); i >= 0 {
		app := filepath.Base(path[:i])
		if app != base {
			return app + " (" + base + ")"
		}
	}
	return base
}

// ---------- Linux: /proc/net ----------

// parseProcNet 解析 /proc/net/tcp|tcp6|udp|udp6
func parseProcNet(out []byte, proto string, v6 bool) []sock {
	var socks []sock
	sc := bufio.NewScanner(bytes.NewReader(out))
	first := true
	for sc.Scan() {
		if first { // 表头
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 10 {
			continue
		}
		if proto == "TCP" && f[3] != "0A" { // 0A = LISTEN
			continue
		}
		if proto == "UDP" && !isZeroRemote(f[2]) {
			continue
		}
		host, port, ok := decodeProcAddr(f[1], v6)
		if !ok {
			continue
		}
		uid, _ := strconv.Atoi(f[7])
		inode, _ := strconv.ParseUint(f[9], 10, 64)
		socks = append(socks, sock{proto: proto, addr: host, port: port, uid: uid, inode: inode})
	}
	return socks
}

func isZeroRemote(s string) bool {
	return strings.Trim(strings.Replace(s, ":", "", 1), "0") == ""
}

// decodeProcAddr 解析 "0100007F:1F90"（IPv4，小端）或 32 位十六进制的 IPv6（每 4 字节一组小端）
func decodeProcAddr(s string, v6 bool) (string, int, bool) {
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return "", 0, false
	}
	port, err := strconv.ParseUint(s[i+1:], 16, 16)
	if err != nil {
		return "", 0, false
	}
	raw, err := hex.DecodeString(s[:i])
	if err != nil || (len(raw) != 4 && len(raw) != 16) {
		return "", 0, false
	}
	ip := make(net.IP, len(raw))
	for w := 0; w < len(raw); w += 4 {
		ip[w], ip[w+1], ip[w+2], ip[w+3] = raw[w+3], raw[w+2], raw[w+1], raw[w]
	}
	if v4 := ip.To4(); v4 != nil && !v6 {
		ip = v4
	}
	host := ip.String()
	if ip.IsUnspecified() && len(raw) == 16 {
		host = "::"
	}
	return host, int(port), true
}

// ---------- Windows: netstat -ano / tasklist ----------

// parseWindowsNetstat 解析 `netstat -ano`。不依赖本地化的状态文字：
// TCP 监听的远端地址为 0.0.0.0:0 或 [::]:0；UDP 远端为 *:*。
func parseWindowsNetstat(out []byte) []sock {
	var socks []sock
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		proto := strings.ToUpper(f[0])
		var remote, pidStr string
		switch {
		case proto == "TCP" && len(f) >= 5:
			remote, pidStr = f[2], f[4]
			if remote != "0.0.0.0:0" && remote != "[::]:0" {
				continue
			}
		case proto == "UDP":
			remote, pidStr = f[2], f[len(f)-1]
			if remote != "*:*" {
				continue
			}
		default:
			continue
		}
		host, port, ok := splitHostPortLoose(f[1])
		if !ok {
			continue
		}
		if i := strings.IndexByte(host, '%'); i >= 0 {
			host = host[:i]
		}
		pid, _ := strconv.Atoi(pidStr)
		socks = append(socks, sock{proto: proto, addr: host, port: port, pid: pid, uid: -1})
	}
	return socks
}

// parseTasklist 解析 `tasklist /fo csv /nh`
func parseTasklist(out []byte) map[int]procInfo {
	res := map[int]procInfo{}
	r := csv.NewReader(bytes.NewReader(out))
	r.FieldsPerRecord = -1
	records, _ := r.ReadAll()
	for _, rec := range records {
		if len(rec) < 2 {
			continue
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(rec[1])); err == nil {
			res[pid] = procInfo{name: rec[0]}
		}
	}
	return res
}
