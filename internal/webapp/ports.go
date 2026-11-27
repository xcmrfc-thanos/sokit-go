package webapp

import (
	"encoding/json"
	"strconv"
	"time"

	"sokit-go/internal/ports"
)

func (a *App) portRoutes() map[string]route {
	return map[string]route{
		"ports_list":  {feature: "ports", async: true, fn: a.hPortsList},
		"ports_query": {feature: "ports", async: true, fn: a.hPortsQuery},
		"ports_kill":  {feature: "ports", async: true, fn: a.hPortsKill},
	}
}

func (a *App) hPortsList(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	return ports.List()
}

func (a *App) hPortsQuery(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		Port flexString `json:"port"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	p, err := validatePort(req.Port)
	if err != nil {
		return nil, err
	}
	n, _ := strconv.Atoi(p)
	return ports.Query(n)
}

func (a *App) hPortsKill(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		Port  flexString `json:"port"`
		PID   int        `json:"pid"`
		Force bool       `json:"force"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	p, err := validatePort(req.Port)
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(p)
	// 结束前重新确认该 PID 仍占用此端口，避免误杀已复用该 PID 的其他进程
	e, err := ports.Find(port, req.PID)
	if err != nil {
		return nil, err
	}
	if err := ports.Kill(e.PID, req.Force); err != nil {
		return nil, err
	}
	how := "结束"
	if req.Force {
		how = "强制结束"
	}
	a.logger.Warn("通过 Web 界面%s进程 %s (PID %d)，端口 %s %d", how, e.Process, e.PID, e.Proto, port)
	freed := ports.WaitReleased(port, e.PID, 2*time.Second)
	return map[string]interface{}{"freed": freed, "process": e.Process, "pid": e.PID}, nil
}
