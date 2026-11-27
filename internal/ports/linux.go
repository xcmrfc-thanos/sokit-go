//go:build linux

package ports

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func listSockets() ([]sock, []string, error) {
	var socks []sock
	files := []struct {
		path  string
		proto string
		v6    bool
	}{
		{"/proc/net/tcp", "TCP", false}, {"/proc/net/tcp6", "TCP", true},
		{"/proc/net/udp", "UDP", false}, {"/proc/net/udp6", "UDP", true},
	}
	var firstErr error
	for _, f := range files {
		data, err := os.ReadFile(f.path)
		if err != nil {
			if firstErr == nil && !os.IsNotExist(err) {
				firstErr = err
			}
			continue
		}
		socks = append(socks, parseProcNet(data, f.proto, f.v6)...)
	}
	if len(socks) == 0 && firstErr != nil {
		return nil, nil, firstErr
	}

	// socket inode -> pid：扫描 /proc/<pid>/fd。非 root 时只能读到自己的进程
	need := map[uint64]bool{}
	for _, s := range socks {
		if s.inode != 0 {
			need[s.inode] = true
		}
	}
	owner := map[uint64]int{}
	procs, _ := os.ReadDir("/proc")
	for _, p := range procs {
		if len(owner) == len(need) {
			break
		}
		pid, err := strconv.Atoi(p.Name())
		if err != nil {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", p.Name(), "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join("/proc", p.Name(), "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(link, "socket:[") {
				continue
			}
			inode, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]"), 10, 64)
			if err == nil && need[inode] {
				if _, ok := owner[inode]; !ok {
					owner[inode] = pid
				}
			}
		}
	}
	unresolved := 0
	for i := range socks {
		if pid, ok := owner[socks[i].inode]; ok {
			socks[i].pid = pid
		} else {
			unresolved++
		}
	}
	var notes []string
	if unresolved > 0 && os.Geteuid() != 0 {
		notes = append(notes, "部分端口属于其他用户的进程，需要 root 权限才能看到进程信息（已按用户与常见端口推测）")
	}
	return socks, notes, nil
}

func processInfo(pids map[int]bool) map[int]procInfo {
	res := map[int]procInfo{}
	for pid := range pids {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		var info procInfo
		if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
			info.name = strings.TrimSpace(string(b))
		}
		if p, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
			info.path = p
		}
		if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
			info.cmd = strings.TrimSpace(strings.ReplaceAll(string(b), "\x00", " "))
		}
		if st, err := os.Stat(dir); err == nil {
			if uid, ok := fileUID(st); ok {
				info.user = lookupUser(uid)
			}
		}
		res[pid] = info
	}
	return res
}
