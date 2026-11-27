//go:build windows

package ports

import (
	"os/exec"
	"syscall"
)

func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func listSockets() ([]sock, []string, error) {
	out, err := hidden(exec.Command("netstat", "-ano")).Output()
	if err != nil {
		return nil, nil, err
	}
	return parseWindowsNetstat(out), nil, nil
}

func processInfo(pids map[int]bool) map[int]procInfo {
	if len(pids) == 0 {
		return nil
	}
	out, _ := hidden(exec.Command("tasklist", "/fo", "csv", "/nh")).Output()
	all := parseTasklist(out)
	res := map[int]procInfo{}
	for pid := range pids {
		if info, ok := all[pid]; ok {
			res[pid] = info
		}
	}
	if pids[4] {
		res[4] = procInfo{name: "System（系统内核，如 HTTP.sys / SMB）"}
	}
	return res
}
