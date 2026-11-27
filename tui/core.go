package tui

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"sokit-go/network"
	"sokit-go/utils"
)

const (
	tuiClientID = "tui-client"
	tuiServerID = "tui-server"
	maxEntries  = 3000
)

// entry 一条收发/事件记录
type entry struct {
	at   time.Time
	kind byte // '<' 收到, '>' 发出, '*' 事件, '!' 警告
	tag  string
	data []byte
	text string
}

// dataLog 带上限的记录缓冲。网络回调只做加锁追加，界面按版本号判断是否需要重绘。
type dataLog struct {
	mu      sync.Mutex
	entries []entry
	version uint64
}

func (l *dataLog) add(e entry) {
	if e.at.IsZero() {
		e.at = time.Now()
	}
	l.mu.Lock()
	l.entries = append(l.entries, e)
	if len(l.entries) > maxEntries {
		// 一次裁掉 1/3，避免每条都搬移切片
		l.entries = append(l.entries[:0:0], l.entries[len(l.entries)-maxEntries*2/3:]...)
	}
	l.version++
	l.mu.Unlock()
}

func (l *dataLog) event(kind byte, format string, args ...interface{}) {
	l.add(entry{kind: kind, text: fmt.Sprintf(format, args...)})
}

func (l *dataLog) snapshot() ([]entry, uint64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]entry(nil), l.entries...), l.version
}

func (l *dataLog) ver() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.version
}

func (l *dataLog) clear() {
	l.mu.Lock()
	l.entries = nil
	l.version++
	l.mu.Unlock()
}

// core 封装网络管理器、数据库与各面板的记录
type core struct {
	mgr       *network.NetworkManager
	db        *utils.Database
	clientLog dataLog
	serverLog dataLog
	notices   dataLog

	connMu  sync.Mutex
	connNum map[string]int
	nextNum int
}

func newCore() (*core, error) {
	c := &core{
		mgr:     network.NewNetworkManager(),
		db:      utils.GetDatabase(),
		connNum: map[string]int{},
	}
	c.mgr.ServerMaxClients = utils.GetConfig().GetServerConfig().MaxClients
	c.setupCallbacks()
	if _, err := c.mgr.CreateClientWithID(tuiClientID, "客户端", "127.0.0.1", "9000", "TCP"); err != nil {
		return nil, err
	}
	if _, err := c.mgr.CreateServerWithID(tuiServerID, "服务端", "9000", "TCP"); err != nil {
		return nil, err
	}
	c.loadTransfers()
	return c, nil
}

func (c *core) num(connID string) int {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if n, ok := c.connNum[connID]; ok {
		return n
	}
	c.nextNum++
	c.connNum[connID] = c.nextNum
	return c.nextNum
}

func (c *core) setupCallbacks() {
	c.mgr.OnClientEvent = func(inst *network.ClientInstance, event string, data interface{}) {
		switch event {
		case "data_received":
			payload, _ := data.([]byte)
			c.clientLog.add(entry{kind: '<', data: payload})
		case "connected":
			c.clientLog.event('*', "已连接 %s:%s (%s)，本地 %s", inst.Host, inst.Port, inst.Protocol, inst.LocalAddr)
		case "disconnected":
			if inst.Error != "" {
				c.clientLog.event('*', "连接已断开：%s", inst.Error)
			} else {
				c.clientLog.event('*', "连接已断开")
			}
		case "error":
			c.clientLog.event('!', "%v", data)
		}
	}
	c.mgr.OnServerEvent = func(inst *network.ServerInstance, event string, data interface{}) {
		switch event {
		case "data_received":
			d, _ := data.(network.ServerData)
			c.serverLog.add(entry{kind: '<', tag: fmt.Sprintf("#%d %s", c.num(d.ConnID), d.Address), data: d.Data})
		case "client_connected":
			ci := data.(network.ConnectionInfo)
			c.serverLog.event('*', "#%d %s 已连接", c.num(ci.ID), ci.Address)
		case "client_disconnected":
			ci := data.(network.ConnectionInfo)
			c.serverLog.event('*', "#%d %s 已断开", c.num(ci.ID), ci.Address)
		case "started":
			c.serverLog.event('*', "%s 服务器已在端口 %s 启动", inst.Protocol, inst.Port)
		case "stopped":
			c.serverLog.event('*', "服务器已停止")
		case "notice", "error":
			c.serverLog.event('!', "%v", data)
		}
	}
	c.mgr.OnTransferEvent = func(inst *network.TransferInstance, event string, data interface{}) {
		switch event {
		case "conn_error":
			c.notices.event('!', "[%s] %v", inst.ID, data)
		case "error":
			c.notices.event('!', "转发「%s」出错：%v", inst.Name, data)
		case "started":
			c.notices.event('*', "转发「%s」已启动", inst.Name)
		case "stopped":
			c.notices.event('*', "转发「%s」已停止", inst.Name)
		}
	}
}

// loadTransfers 加载与 Web 界面共用的转发配置
func (c *core) loadTransfers() {
	records, err := c.db.GetTransferRecords()
	if err != nil {
		c.notices.event('!', "读取保存的转发失败：%v", err)
		return
	}
	for i := len(records) - 1; i >= 0; i-- {
		r := records[i]
		inst, err := c.mgr.CreateTransferWithID(fmt.Sprintf("transfer_%d", r.ID), r.Name,
			r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, r.Protocol)
		if err != nil {
			continue
		}
		if r.AutoStart {
			_ = c.mgr.SetTransferAutoStart(inst.ID, true)
			if err := c.mgr.StartTransfer(inst.ID); err != nil {
				c.notices.event('!', "自动启动「%s」失败：%v", r.Name, err)
			}
		}
	}
}

// transferForm 新建/编辑转发的表单数据
type transferForm struct {
	id                               string
	name, localHost, localPort       string
	targetHost, targetPort, protocol string
	autoStart                        bool
}

func validPort(p string) (string, error) {
	n, err := strconv.Atoi(strings.TrimSpace(p))
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("端口必须是 1-65535：%q", p)
	}
	return strconv.Itoa(n), nil
}

func (c *core) saveTransfer(f transferForm) error {
	var err error
	r := utils.TransferRecord{
		Name: strings.TrimSpace(f.name), LocalHost: strings.TrimSpace(f.localHost),
		TargetHost: strings.TrimSpace(f.targetHost), Protocol: f.protocol, AutoStart: f.autoStart,
	}
	if r.LocalHost == "" {
		r.LocalHost = "0.0.0.0"
	}
	if r.TargetHost == "" {
		return fmt.Errorf("目标主机不能为空")
	}
	if r.LocalPort, err = validPort(f.localPort); err != nil {
		return fmt.Errorf("本地%v", err)
	}
	if r.TargetPort, err = validPort(f.targetPort); err != nil {
		return fmt.Errorf("目标%v", err)
	}
	if r.Name == "" {
		r.Name = fmt.Sprintf("%s:%s → %s:%s", r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort)
	}

	if f.id == "" {
		if err := c.db.SaveTransferRecord(&r); err != nil {
			return err
		}
		inst, err := c.mgr.CreateTransferWithID(fmt.Sprintf("transfer_%d", r.ID), r.Name,
			r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, r.Protocol)
		if err != nil {
			_ = c.db.DeleteTransferRecord(r.ID)
			return err
		}
		return c.mgr.SetTransferAutoStart(inst.ID, r.AutoStart)
	}

	dbID, err := strconv.ParseUint(strings.TrimPrefix(f.id, "transfer_"), 10, 64)
	if err != nil {
		return fmt.Errorf("无效的转发 ID：%s", f.id)
	}
	existing, err := c.db.GetTransferRecordByID(uint(dbID))
	if err != nil {
		return err
	}
	if err := c.mgr.UpdateTransfer(f.id, r.Name, r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, r.Protocol); err != nil {
		return err
	}
	r.ID, r.CreatedAt = existing.ID, existing.CreatedAt
	if err := c.db.UpdateTransferRecord(&r); err != nil {
		return err
	}
	return c.mgr.SetTransferAutoStart(f.id, r.AutoStart)
}

func (c *core) deleteTransfer(id string) error {
	if err := c.mgr.DeleteTransfer(id); err != nil {
		return err
	}
	if dbID, err := strconv.ParseUint(strings.TrimPrefix(id, "transfer_"), 10, 64); err == nil {
		return c.db.DeleteTransferRecord(uint(dbID))
	}
	return nil
}

func (c *core) shutdown() {
	for _, id := range c.mgr.GetRunningTransferIDs() {
		_ = c.mgr.StopTransfer(id)
	}
	_ = c.mgr.StopServer(tuiServerID)
	_ = c.mgr.StopClient(tuiClientID)
	_ = c.db.Close()
}
