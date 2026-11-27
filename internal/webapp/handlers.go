package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"sokit-go/network"
	"sokit-go/utils"
)

// flexString 兼容 JSON 中的字符串或数字（端口常以数字形式提交）
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	if string(b) == "null" {
		*f = ""
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

type handlerFunc func(c *wsClient, raw json.RawMessage) (interface{}, error)

type route struct {
	feature string // 需要启用的功能模块；为空表示总是可用
	async   bool   // 可能长时间阻塞（如拨号），放到独立协程执行，不阻塞该浏览器的其他请求
	fn      handlerFunc
}

func (a *App) routeTable() map[string]route {
	return map[string]route{
		"get_state":     {fn: a.hGetState},
		"get_local_ips": {fn: a.hLocalIPs},
		"data_clear":    {fn: a.hDataClear},

		"client_connect":    {feature: "client", async: true, fn: a.hClientConnect},
		"client_disconnect": {feature: "client", fn: a.hClientDisconnect},
		"client_send":       {feature: "client", async: true, fn: a.hClientSend},

		"server_start":      {feature: "server", fn: a.hServerStart},
		"server_stop":       {feature: "server", fn: a.hServerStop},
		"server_send":       {feature: "server", async: true, fn: a.hServerSend},
		"server_disconnect": {feature: "server", fn: a.hServerDisconnect},

		"transfer_list":      {feature: "transfer", fn: a.hTransferList},
		"transfer_create":    {feature: "transfer", fn: a.hTransferCreate},
		"transfer_update":    {feature: "transfer", fn: a.hTransferUpdate},
		"transfer_start":     {feature: "transfer", fn: a.hTransferStart},
		"transfer_stop":      {feature: "transfer", fn: a.hTransferStop},
		"transfer_delete":    {feature: "transfer", fn: a.hTransferDelete},
		"transfer_start_all": {feature: "transfer", fn: a.hTransferStartAll},
		"transfer_stop_all":  {feature: "transfer", fn: a.hTransferStopAll},

		"convert_ascii_to_hex": {feature: "tools", fn: a.hConvertToHex},
		"convert_hex_to_ascii": {feature: "tools", fn: a.hConvertToText},
		"get_statistics":       {feature: "tools", fn: a.hStatistics},
		"reset_statistics":     {feature: "tools", fn: a.hResetStatistics},
	}
}

// dispatch 处理一条请求；带 req_id 时回 ack，否则出错时推送一条提示
func (a *App) dispatch(c *wsClient, msg *inMessage) {
	r, ok := a.routes[msg.Type]
	if !ok {
		a.reply(c, msg, nil, fmt.Errorf("未知的请求类型: %s", msg.Type))
		return
	}
	if r.feature != "" && !a.config.GetEnabledFeatures()[r.feature] {
		a.reply(c, msg, nil, fmt.Errorf("功能未启用: %s（可在 config.ini 的 [features] 中开启）", r.feature))
		return
	}
	run := func() {
		data, err := r.fn(c, msg.Data)
		a.reply(c, msg, data, err)
	}
	if r.async {
		go run()
	} else {
		run()
	}
}

func (a *App) reply(c *wsClient, msg *inMessage, data interface{}, err error) {
	if msg.ReqID == 0 {
		if err != nil {
			c.sendJSON(outMessage{Type: "notice", Data: notice{Level: "error", Source: msg.Type, Message: err.Error()}})
		}
		return
	}
	ok := err == nil
	out := outMessage{Type: "ack", ReqID: msg.ReqID, OK: &ok, Data: data}
	if err != nil {
		out.Error = err.Error()
	}
	c.sendJSON(out)
}

func decode(raw json.RawMessage, v interface{}) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("请求数据格式错误: %v", err)
	}
	return nil
}

func validatePort(p flexString) (string, error) {
	s := strings.TrimSpace(string(p))
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("端口必须是 1-65535 之间的整数: %q", s)
	}
	return strconv.Itoa(n), nil
}

func validateHost(h string, allowEmpty bool) (string, error) {
	h = strings.TrimSpace(h)
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]") // 兼容 [::1] 写法
	if h == "" && !allowEmpty {
		return "", errors.New("主机地址不能为空")
	}
	if strings.ContainsAny(h, " \t/") {
		return "", fmt.Errorf("主机地址格式不正确: %q", h)
	}
	return h, nil
}

func validateProtocol(p string) (string, error) {
	p = strings.ToUpper(strings.TrimSpace(p))
	if p == "" {
		p = "TCP"
	}
	if p != "TCP" && p != "UDP" {
		return "", fmt.Errorf("不支持的协议: %s", p)
	}
	return p, nil
}

// encodePayload 按发送模式把输入转换为字节：text 原样（UTF-8），hex 解析十六进制
func encodePayload(message, mode string) ([]byte, error) {
	switch mode {
	case "hex":
		data, err := utils.ParseHex(message)
		if err != nil {
			return nil, fmt.Errorf("HEX 格式错误: %v", err)
		}
		return data, nil
	case "", "text":
		return []byte(message), nil
	default:
		return nil, fmt.Errorf("不支持的发送模式: %s", mode)
	}
}

// ===================== 状态 =====================

func (a *App) hGetState(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	client, _ := a.manager.GetClient(webClientID)
	server, _ := a.manager.GetServer(webServerID)
	return map[string]interface{}{
		"version":        a.opts.Version,
		"features":       a.config.GetEnabledFeatures(),
		"stats_interval": a.config.GetPerformanceConfig().StatsUpdateInterval,
		"data_dir":       utils.DataDir(),
		"client":         client,
		"server":         server,
		"transfers":      a.transferViews(),
		"client_history": a.batch.history("client_data"),
		"server_history": a.batch.history("server_data"),
	}, nil
}

func (a *App) hDataClear(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		Kind string `json:"kind"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	if req.Kind != "client" && req.Kind != "server" {
		return nil, fmt.Errorf("未知的面板: %s", req.Kind)
	}
	a.batch.clearHistory(req.Kind + "_data")
	return nil, nil
}

func (a *App) hLocalIPs(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	return map[string]interface{}{"ips": utils.GetLocalIPv4Addresses()}, nil
}

// ===================== 客户端 =====================

type sendReq struct {
	Message string `json:"message"`
	Mode    string `json:"mode"`
	Target  string `json:"target"`
}

func (a *App) hClientConnect(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		Host     string     `json:"host"`
		Port     flexString `json:"port"`
		Protocol string     `json:"protocol"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	host, err := validateHost(req.Host, false)
	if err != nil {
		return nil, err
	}
	port, err := validatePort(req.Port)
	if err != nil {
		return nil, err
	}
	proto, err := validateProtocol(req.Protocol)
	if err != nil {
		return nil, err
	}
	if err := a.manager.UpdateClient(webClientID, host, port, proto); err != nil {
		return nil, err
	}
	return nil, a.manager.StartClient(webClientID)
}

func (a *App) hClientDisconnect(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	return nil, a.manager.StopClient(webClientID)
}

func (a *App) hClientSend(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req sendReq
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	data, err := encodePayload(req.Message, req.Mode)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("发送内容为空")
	}
	if err := a.manager.SendToClient(webClientID, data); err != nil {
		return nil, err
	}
	a.stats.RecordSent(int64(len(data)))
	a.batch.add("client_data", dataItem{Dir: "tx", Data: data})
	return map[string]int{"bytes": len(data)}, nil
}

// ===================== 服务端 =====================

func (a *App) hServerStart(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		Port     flexString `json:"port"`
		Protocol string     `json:"protocol"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	port, err := validatePort(req.Port)
	if err != nil {
		return nil, err
	}
	proto, err := validateProtocol(req.Protocol)
	if err != nil {
		return nil, err
	}
	if err := a.manager.UpdateServer(webServerID, port, proto); err != nil {
		return nil, err
	}
	return nil, a.manager.StartServer(webServerID)
}

func (a *App) hServerStop(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	return nil, a.manager.StopServer(webServerID)
}

func (a *App) hServerSend(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req sendReq
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	data, err := encodePayload(req.Message, req.Mode)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("发送内容为空")
	}

	if req.Target != "" {
		if err := a.manager.SendToServerClient(webServerID, req.Target, data); err != nil {
			return nil, err
		}
		addr := req.Target
		if srv, ok := a.manager.GetServer(webServerID); ok {
			for _, ci := range srv.Connections {
				if ci.ID == req.Target {
					addr = ci.Address
				}
			}
		}
		a.stats.RecordSent(int64(len(data)))
		a.batch.add("server_data", dataItem{Dir: "tx", Conn: req.Target, Addr: addr, Data: data})
		return map[string]int{"bytes": len(data), "clients": 1}, nil
	}

	n, err := a.manager.SendToServer(webServerID, data)
	if n > 0 {
		a.stats.RecordSent(int64(len(data) * n))
		a.batch.add("server_data", dataItem{Dir: "tx", Addr: fmt.Sprintf("全部(%d)", n), Data: data})
	}
	if err != nil {
		if n > 0 {
			return nil, fmt.Errorf("已发送到 %d 个客户端，部分失败: %v", n, err)
		}
		return nil, err
	}
	return map[string]int{"bytes": len(data), "clients": n}, nil
}

func (a *App) hServerDisconnect(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	if req.ID == "" {
		return nil, errors.New("缺少连接 ID")
	}
	return nil, a.manager.DisconnectServerClient(webServerID, req.ID)
}

// ===================== 转发 =====================

type transferReq struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	LocalHost  string     `json:"local_host"`
	LocalPort  flexString `json:"local_port"`
	TargetHost string     `json:"target_host"`
	TargetPort flexString `json:"target_port"`
	Protocol   string     `json:"protocol"`
	AutoStart  bool       `json:"auto_start"`
}

func (req *transferReq) normalize() (*utils.TransferRecord, error) {
	var err error
	r := &utils.TransferRecord{AutoStart: req.AutoStart}
	if r.LocalHost, err = validateHost(req.LocalHost, true); err != nil {
		return nil, fmt.Errorf("本地%v", err)
	}
	if r.LocalHost == "" {
		r.LocalHost = "0.0.0.0"
	}
	if r.LocalPort, err = validatePort(req.LocalPort); err != nil {
		return nil, fmt.Errorf("本地%v", err)
	}
	if r.TargetHost, err = validateHost(req.TargetHost, false); err != nil {
		return nil, fmt.Errorf("目标%v", err)
	}
	if r.TargetPort, err = validatePort(req.TargetPort); err != nil {
		return nil, fmt.Errorf("目标%v", err)
	}
	if r.Protocol, err = validateProtocol(req.Protocol); err != nil {
		return nil, err
	}
	r.Name = strings.TrimSpace(req.Name)
	if r.Name == "" {
		r.Name = fmt.Sprintf("%s:%s → %s:%s", r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort)
	}
	return r, nil
}

func (a *App) transferListReply() interface{} {
	return map[string]interface{}{"transfers": a.transferViews()}
}

func (a *App) hTransferList(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	return a.transferListReply(), nil
}

func (a *App) hTransferCreate(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req transferReq
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	record, err := req.normalize()
	if err != nil {
		return nil, err
	}
	// 先持久化，再用 DB ID 创建内存实例（重启后 ID 一致）
	if err := a.db.SaveTransferRecord(record); err != nil {
		return nil, fmt.Errorf("保存配置失败: %v", err)
	}
	inst, err := a.manager.CreateTransferWithID(transferID(record.ID), record.Name,
		record.LocalHost, record.LocalPort, record.TargetHost, record.TargetPort, record.Protocol)
	if err != nil {
		_ = a.db.DeleteTransferRecord(record.ID)
		return nil, err
	}
	if record.AutoStart {
		_ = a.manager.SetTransferAutoStart(inst.ID, true)
	}
	return map[string]interface{}{"id": inst.ID, "name": inst.Name}, nil
}

func (a *App) hTransferUpdate(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	var req transferReq
	if err := decode(raw, &req); err != nil {
		return nil, err
	}
	dbID, ok := transferDBID(req.ID)
	if !ok {
		return nil, fmt.Errorf("无效的转发 ID: %s", req.ID)
	}
	record, err := req.normalize()
	if err != nil {
		return nil, err
	}
	existing, err := a.db.GetTransferRecordByID(dbID)
	if err != nil {
		return nil, fmt.Errorf("转发配置不存在: %v", err)
	}
	if err := a.manager.UpdateTransfer(req.ID, record.Name, record.LocalHost, record.LocalPort,
		record.TargetHost, record.TargetPort, record.Protocol); err != nil {
		return nil, err
	}
	record.ID, record.CreatedAt = existing.ID, existing.CreatedAt
	if err := a.db.UpdateTransferRecord(record); err != nil {
		return nil, fmt.Errorf("保存配置失败: %v", err)
	}
	_ = a.manager.SetTransferAutoStart(req.ID, record.AutoStart)
	return nil, nil
}

func idReq(raw json.RawMessage) (string, error) {
	var req struct {
		ID string `json:"id"`
	}
	if err := decode(raw, &req); err != nil {
		return "", err
	}
	if req.ID == "" {
		return "", errors.New("缺少 ID")
	}
	return req.ID, nil
}

func (a *App) hTransferStart(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	id, err := idReq(raw)
	if err != nil {
		return nil, err
	}
	return nil, a.manager.StartTransfer(id)
}

func (a *App) hTransferStop(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	id, err := idReq(raw)
	if err != nil {
		return nil, err
	}
	return nil, a.manager.StopTransfer(id)
}

func (a *App) hTransferDelete(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	id, err := idReq(raw)
	if err != nil {
		return nil, err
	}
	if err := a.manager.DeleteTransfer(id); err != nil {
		return nil, err
	}
	if dbID, ok := transferDBID(id); ok {
		if err := a.db.DeleteTransferRecord(dbID); err != nil {
			return nil, fmt.Errorf("已停止并移除，但删除配置失败: %v", err)
		}
	}
	return nil, nil
}

func (a *App) hTransferStartAll(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	var failed []string
	started := 0
	for _, t := range a.manager.ListTransfers() {
		if t.Status == network.StatusRunning {
			continue
		}
		if err := a.manager.StartTransfer(t.ID); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", t.Name, err))
		} else {
			started++
		}
	}
	if len(failed) > 0 {
		return nil, fmt.Errorf("已启动 %d 个，失败 %d 个：%s", started, len(failed), strings.Join(failed, "；"))
	}
	return map[string]int{"started": started}, nil
}

func (a *App) hTransferStopAll(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	stopped := 0
	for _, id := range a.manager.GetRunningTransferIDs() {
		if err := a.manager.StopTransfer(id); err == nil {
			stopped++
		}
	}
	return map[string]int{"stopped": stopped}, nil
}

// ===================== 工具 =====================

func inputReq(raw json.RawMessage) (string, error) {
	var req struct {
		Input string `json:"input"`
	}
	err := decode(raw, &req)
	return req.Input, err
}

func (a *App) hConvertToHex(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	in, err := inputReq(raw)
	if err != nil {
		return nil, err
	}
	out, err := a.df.ASCII2Hex(in)
	return map[string]string{"result": out}, err
}

func (a *App) hConvertToText(_ *wsClient, raw json.RawMessage) (interface{}, error) {
	in, err := inputReq(raw)
	if err != nil {
		return nil, err
	}
	out, err := a.df.Hex2ASCII(in)
	return map[string]string{"result": out}, err
}

func (a *App) hStatistics(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	cur := a.stats.GetCurrentStats()
	tot := a.stats.GetTotals()
	return map[string]interface{}{
		"current": map[string]interface{}{
			"send_rate":    cur.SendRate,
			"receive_rate": cur.ReceiveRate,
		},
		"total":  tot,
		"uptime": tot.Uptime.Seconds(),
		"at":     time.Now().UnixMilli(),
	}, nil
}

func (a *App) hResetStatistics(_ *wsClient, _ json.RawMessage) (interface{}, error) {
	a.stats.Reset()
	return nil, nil
}
