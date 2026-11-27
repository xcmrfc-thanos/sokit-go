package network

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// InstanceStatus 实例状态
type InstanceStatus int

const (
	StatusStopped InstanceStatus = iota
	StatusRunning
	StatusError
)

func (s InstanceStatus) String() string {
	switch s {
	case StatusStopped:
		return "已停止"
	case StatusRunning:
		return "运行中"
	case StatusError:
		return "错误"
	default:
		return "未知"
	}
}

// MarshalJSON 实现JSON序列化
func (s InstanceStatus) MarshalJSON() ([]byte, error) {
	switch s {
	case StatusStopped:
		return []byte(`"stopped"`), nil
	case StatusRunning:
		return []byte(`"running"`), nil
	case StatusError:
		return []byte(`"error"`), nil
	default:
		return []byte(`"unknown"`), nil
	}
}

// ClientInstance 客户端实例
type ClientInstance struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Host      string         `json:"host"`
	Port      string         `json:"port"`
	Protocol  string         `json:"protocol"`
	Status    InstanceStatus `json:"status"`
	LocalAddr string         `json:"local_addr"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	Client    *Client        `json:"-"`
	Error     string         `json:"error"`
}

// ServerInstance 服务端实例
type ServerInstance struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Port      string         `json:"port"`
	Protocol  string         `json:"protocol"`
	Status    InstanceStatus `json:"status"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	Server    *Server        `json:"-"`
	Error     string         `json:"error"`
	// Connections 仅在 GetServer/ListServers 返回的快照中填充
	Connections []ConnectionInfo `json:"connections"`
}

// TransferInstance 转发实例
type TransferInstance struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	LocalHost  string         `json:"local_host"`
	LocalPort  string         `json:"local_port"`
	TargetHost string         `json:"target_host"`
	TargetPort string         `json:"target_port"`
	Protocol   string         `json:"protocol"`
	AutoStart  bool           `json:"auto_start"`
	Status     InstanceStatus `json:"status"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	Transfer   *Transfer      `json:"-"`
	Error      string         `json:"error"`
	// 统计信息（仅在快照中填充）
	Connections      int64 `json:"connections"`
	BytesTransferred int64 `json:"bytes_transferred"`
}

// ServerData 服务端收到的一块数据
type ServerData struct {
	ConnID  string
	Address string
	Data    []byte
}

// NetworkManager 网络管理器。
//
// 并发约定：持有 m.mutex 时绝不调用 Client/Server/Transfer 的方法（它们的回调会重新获取 m.mutex）。
// 事件回调收到的 instance：状态类事件为快照副本，可任意读取；
// data_received / client_connected / conn_* 等高频事件为实时指针，只保证 ID 字段可安全读取。
type NetworkManager struct {
	mutex sync.RWMutex

	clients   map[string]*ClientInstance
	servers   map[string]*ServerInstance
	transfers map[string]*TransferInstance

	// ServerMaxClients 新建服务端的最大客户端数（<=0 不限制）
	ServerMaxClients int

	// 事件回调
	OnClientEvent   func(instance *ClientInstance, event string, data interface{})
	OnServerEvent   func(instance *ServerInstance, event string, data interface{})
	OnTransferEvent func(instance *TransferInstance, event string, data interface{})
	// OnTransferBytes 转发每个数据块调用一次（热路径，实现必须轻量）
	OnTransferBytes func(instance *TransferInstance, n int64)
}

// NewNetworkManager 创建新的网络管理器
func NewNetworkManager() *NetworkManager {
	return &NetworkManager{
		clients:   make(map[string]*ClientInstance),
		servers:   make(map[string]*ServerInstance),
		transfers: make(map[string]*TransferInstance),
	}
}

func newID(prefix string) string { return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano()) }

func normalizeProtocol(p string) (string, error) {
	p = strings.ToUpper(strings.TrimSpace(p))
	if p != "TCP" && p != "UDP" {
		return "", fmt.Errorf("不支持的协议: %s", p)
	}
	return p, nil
}

// ===================== 客户端 =====================

func (m *NetworkManager) emitClient(inst *ClientInstance, event string, data interface{}) {
	if m.OnClientEvent != nil {
		m.OnClientEvent(inst, event, data)
	}
}

// updateClient 在锁内修改实例并返回快照
func (m *NetworkManager) updateClient(inst *ClientInstance, fn func(*ClientInstance)) *ClientInstance {
	m.mutex.Lock()
	fn(inst)
	inst.UpdatedAt = time.Now()
	snap := *inst
	m.mutex.Unlock()
	return &snap
}

// CreateClient 创建新的客户端实例
func (m *NetworkManager) CreateClient(name, host, port, protocol string) (*ClientInstance, error) {
	return m.CreateClientWithID("", name, host, port, protocol)
}

// CreateClientWithID 使用指定 ID 创建客户端实例（ID 为空时自动生成）
func (m *NetworkManager) CreateClientWithID(id, name, host, port, protocol string) (*ClientInstance, error) {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = newID("client")
	}
	now := time.Now()
	inst := &ClientInstance{
		ID: id, Name: name, Host: host, Port: port, Protocol: proto,
		Status: StatusStopped, CreatedAt: now, UpdatedAt: now, Client: NewClient(),
	}
	m.setupClientCallbacks(inst)

	m.mutex.Lock()
	if _, exists := m.clients[id]; exists {
		m.mutex.Unlock()
		return nil, fmt.Errorf("客户端实例已存在: %s", id)
	}
	m.clients[id] = inst
	snap := *inst
	m.mutex.Unlock()

	m.emitClient(&snap, "created", nil)
	return &snap, nil
}

func (m *NetworkManager) lookupClient(id string) (*ClientInstance, InstanceStatus, error) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	inst, ok := m.clients[id]
	if !ok {
		return nil, 0, fmt.Errorf("客户端实例不存在: %s", id)
	}
	return inst, inst.Status, nil
}

// UpdateClient 修改客户端目标地址/协议（仅在未连接时允许）
func (m *NetworkManager) UpdateClient(id, host, port, protocol string) error {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return err
	}
	inst, status, err := m.lookupClient(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("客户端已连接，请先断开再修改")
	}
	if inst.Client.IsConnecting() {
		return fmt.Errorf("正在连接中，请稍候")
	}
	snap := m.updateClient(inst, func(c *ClientInstance) { c.Host, c.Port, c.Protocol = host, port, proto })
	m.emitClient(snap, "updated", nil)
	return nil
}

// StartClient 连接客户端。状态变化与事件由回调（OnConnected/OnError）产生。
func (m *NetworkManager) StartClient(id string) error {
	inst, status, err := m.lookupClient(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("客户端已经在运行中")
	}
	m.mutex.RLock()
	host, port, proto := inst.Host, inst.Port, inst.Protocol
	m.mutex.RUnlock()
	return inst.Client.Connect(host, port, proto)
}

// StopClient 断开客户端
func (m *NetworkManager) StopClient(id string) error {
	inst, status, err := m.lookupClient(id)
	if err != nil {
		return err
	}
	if status == StatusStopped {
		return nil
	}
	if err := inst.Client.Disconnect(); err != nil {
		return err
	}
	// 处于错误状态（未真正连接）时 Disconnect 不会触发回调，这里补一次状态更新
	m.mutex.RLock()
	stillNotStopped := inst.Status != StatusStopped
	m.mutex.RUnlock()
	if stillNotStopped {
		snap := m.updateClient(inst, func(c *ClientInstance) { c.Status = StatusStopped })
		m.emitClient(snap, "stopped", nil)
	}
	return nil
}

// DeleteClient 删除客户端
func (m *NetworkManager) DeleteClient(id string) error {
	// 锁内只做摘除；停止操作会触发回调重新获取 m.mutex，必须在锁外执行
	m.mutex.Lock()
	inst, exists := m.clients[id]
	if exists {
		delete(m.clients, id)
	}
	m.mutex.Unlock()
	if !exists {
		return fmt.Errorf("客户端实例不存在: %s", id)
	}

	inst.Client.Disconnect()

	m.mutex.RLock()
	snap := *inst
	m.mutex.RUnlock()
	m.emitClient(&snap, "deleted", nil)
	return nil
}

// GetClient 获取客户端实例快照
func (m *NetworkManager) GetClient(id string) (*ClientInstance, bool) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	inst, ok := m.clients[id]
	if !ok {
		return nil, false
	}
	snap := *inst
	return &snap, true
}

// ListClients 列出所有客户端（快照副本：调用方会在锁外做 JSON 序列化）
func (m *NetworkManager) ListClients() []*ClientInstance {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	instances := make([]*ClientInstance, 0, len(m.clients))
	for _, inst := range m.clients {
		cp := *inst
		instances = append(instances, &cp)
	}
	return instances
}

// SendToClient 通过客户端发送数据
func (m *NetworkManager) SendToClient(id string, data []byte) error {
	inst, status, err := m.lookupClient(id)
	if err != nil {
		return err
	}
	if status != StatusRunning {
		return fmt.Errorf("客户端未连接")
	}
	return inst.Client.Send(data)
}

func (m *NetworkManager) setupClientCallbacks(inst *ClientInstance) {
	c := inst.Client
	c.OnConnected = func() {
		local := c.LocalAddr()
		snap := m.updateClient(inst, func(ci *ClientInstance) {
			ci.Status, ci.Error, ci.LocalAddr = StatusRunning, "", local
		})
		m.emitClient(snap, "connected", nil)
	}
	c.OnDisconnected = func() {
		// 保留最近一次错误信息，便于界面展示断开原因
		snap := m.updateClient(inst, func(ci *ClientInstance) { ci.Status, ci.LocalAddr = StatusStopped, "" })
		m.emitClient(snap, "disconnected", nil)
	}
	c.OnDataReceived = func(data []byte) {
		m.emitClient(inst, "data_received", data)
	}
	c.OnError = func(err error) {
		snap := m.updateClient(inst, func(ci *ClientInstance) {
			if ci.Status != StatusRunning {
				ci.Status = StatusError
			}
			ci.Error = err.Error()
		})
		m.emitClient(snap, "error", err.Error())
	}
}

// ===================== 服务端 =====================

func (m *NetworkManager) emitServer(inst *ServerInstance, event string, data interface{}) {
	if m.OnServerEvent != nil {
		m.OnServerEvent(inst, event, data)
	}
}

func (m *NetworkManager) updateServer(inst *ServerInstance, fn func(*ServerInstance)) *ServerInstance {
	m.mutex.Lock()
	fn(inst)
	inst.UpdatedAt = time.Now()
	snap := *inst
	m.mutex.Unlock()
	return &snap
}

// CreateServer 创建新的服务端实例
func (m *NetworkManager) CreateServer(name, port, protocol string) (*ServerInstance, error) {
	return m.CreateServerWithID("", name, port, protocol)
}

// CreateServerWithID 使用指定 ID 创建服务端实例（ID 为空时自动生成）
func (m *NetworkManager) CreateServerWithID(id, name, port, protocol string) (*ServerInstance, error) {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = newID("server")
	}
	now := time.Now()
	srv := NewServer()
	srv.MaxClients = m.ServerMaxClients
	inst := &ServerInstance{
		ID: id, Name: name, Port: port, Protocol: proto,
		Status: StatusStopped, CreatedAt: now, UpdatedAt: now, Server: srv,
	}
	m.setupServerCallbacks(inst)

	m.mutex.Lock()
	if _, exists := m.servers[id]; exists {
		m.mutex.Unlock()
		return nil, fmt.Errorf("服务端实例已存在: %s", id)
	}
	m.servers[id] = inst
	snap := *inst
	m.mutex.Unlock()

	m.emitServer(&snap, "created", nil)
	return &snap, nil
}

func (m *NetworkManager) lookupServer(id string) (*ServerInstance, InstanceStatus, error) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	inst, ok := m.servers[id]
	if !ok {
		return nil, 0, fmt.Errorf("服务端实例不存在: %s", id)
	}
	return inst, inst.Status, nil
}

// UpdateServer 修改服务端端口/协议（仅在未运行时允许）
func (m *NetworkManager) UpdateServer(id, port, protocol string) error {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return err
	}
	inst, status, err := m.lookupServer(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("服务端正在运行，请先停止再修改")
	}
	snap := m.updateServer(inst, func(s *ServerInstance) { s.Port, s.Protocol = port, proto })
	m.emitServer(snap, "updated", nil)
	return nil
}

// StartServer 启动服务端。状态变化与事件由回调（OnStarted/OnError）产生。
func (m *NetworkManager) StartServer(id string) error {
	inst, status, err := m.lookupServer(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("服务端已经在运行中")
	}
	m.mutex.RLock()
	port, proto := inst.Port, inst.Protocol
	m.mutex.RUnlock()
	return inst.Server.Start(port, proto)
}

// StopServer 停止服务端
func (m *NetworkManager) StopServer(id string) error {
	inst, status, err := m.lookupServer(id)
	if err != nil {
		return err
	}
	if status == StatusStopped {
		return nil
	}
	if err := inst.Server.Stop(); err != nil {
		return err
	}
	m.mutex.RLock()
	stillNotStopped := inst.Status != StatusStopped
	m.mutex.RUnlock()
	if stillNotStopped {
		snap := m.updateServer(inst, func(s *ServerInstance) { s.Status = StatusStopped })
		m.emitServer(snap, "stopped", nil)
	}
	return nil
}

// DeleteServer 删除服务端
func (m *NetworkManager) DeleteServer(id string) error {
	m.mutex.Lock()
	inst, exists := m.servers[id]
	if exists {
		delete(m.servers, id)
	}
	m.mutex.Unlock()
	if !exists {
		return fmt.Errorf("服务端实例不存在: %s", id)
	}

	inst.Server.Stop()

	m.mutex.RLock()
	snap := *inst
	m.mutex.RUnlock()
	m.emitServer(&snap, "deleted", nil)
	return nil
}

// GetServer 获取服务端实例快照（含连接列表）
func (m *NetworkManager) GetServer(id string) (*ServerInstance, bool) {
	m.mutex.RLock()
	inst, ok := m.servers[id]
	var snap ServerInstance
	if ok {
		snap = *inst
	}
	m.mutex.RUnlock()
	if !ok {
		return nil, false
	}
	snap.Connections = snap.Server.GetConnectionInfos()
	return &snap, true
}

// ListServers 列出所有服务端（快照副本，含连接列表）
func (m *NetworkManager) ListServers() []*ServerInstance {
	m.mutex.RLock()
	instances := make([]*ServerInstance, 0, len(m.servers))
	for _, inst := range m.servers {
		cp := *inst
		instances = append(instances, &cp)
	}
	m.mutex.RUnlock()

	for _, inst := range instances {
		inst.Connections = inst.Server.GetConnectionInfos()
	}
	return instances
}

func (m *NetworkManager) runningServer(id string) (*ServerInstance, error) {
	inst, status, err := m.lookupServer(id)
	if err != nil {
		return nil, err
	}
	if status != StatusRunning {
		return nil, fmt.Errorf("服务端未运行")
	}
	return inst, nil
}

// SendToServer 向服务端的所有客户端发送数据，返回成功发送的客户端数
func (m *NetworkManager) SendToServer(id string, data []byte) (int, error) {
	inst, err := m.runningServer(id)
	if err != nil {
		return 0, err
	}
	n, err := inst.Server.SendToAll(data)
	if n == 0 && err == nil {
		return 0, fmt.Errorf("当前没有已连接的客户端")
	}
	return n, err
}

// SendToServerClient 向服务端的指定连接发送数据
func (m *NetworkManager) SendToServerClient(id, connID string, data []byte) error {
	inst, err := m.runningServer(id)
	if err != nil {
		return err
	}
	return inst.Server.SendToClient(connID, data)
}

// DisconnectServerClient 断开服务端的指定连接
func (m *NetworkManager) DisconnectServerClient(id, connID string) error {
	inst, err := m.runningServer(id)
	if err != nil {
		return err
	}
	return inst.Server.DisconnectClient(connID)
}

func (m *NetworkManager) setupServerCallbacks(inst *ServerInstance) {
	s := inst.Server
	s.OnStarted = func() {
		snap := m.updateServer(inst, func(si *ServerInstance) { si.Status, si.Error = StatusRunning, "" })
		m.emitServer(snap, "started", nil)
	}
	s.OnStopped = func() {
		snap := m.updateServer(inst, func(si *ServerInstance) { si.Status = StatusStopped })
		m.emitServer(snap, "stopped", nil)
	}
	s.OnClientConnected = func(conn *Connection) {
		m.emitServer(inst, "client_connected", conn.Info())
	}
	s.OnClientDisconnected = func(conn *Connection) {
		m.emitServer(inst, "client_disconnected", conn.Info())
	}
	s.OnDataReceived = func(conn *Connection, data []byte) {
		m.emitServer(inst, "data_received", ServerData{ConnID: conn.ID, Address: conn.Address, Data: data})
	}
	s.OnNotice = func(msg string) {
		m.emitServer(inst, "notice", msg)
	}
	s.OnError = func(err error) {
		snap := m.updateServer(inst, func(si *ServerInstance) { si.Status, si.Error = StatusError, err.Error() })
		m.emitServer(snap, "error", err.Error())
	}
}

// ===================== 转发 =====================

func (m *NetworkManager) emitTransfer(inst *TransferInstance, event string, data interface{}) {
	if m.OnTransferEvent != nil {
		m.OnTransferEvent(inst, event, data)
	}
}

func (m *NetworkManager) updateTransfer(inst *TransferInstance, fn func(*TransferInstance)) *TransferInstance {
	m.mutex.Lock()
	fn(inst)
	inst.UpdatedAt = time.Now()
	snap := *inst
	m.mutex.Unlock()
	return fillTransferStats(&snap)
}

func fillTransferStats(t *TransferInstance) *TransferInstance {
	if t.Transfer != nil {
		t.Connections = int64(t.Transfer.GetActiveConnections())
		t.BytesTransferred = t.Transfer.GetBytesTransferred()
	}
	return t
}

// CreateTransfer 创建新的转发实例（仅内存；持久化场景请用 CreateTransferWithID）
func (m *NetworkManager) CreateTransfer(name, localHost, localPort, targetHost, targetPort, protocol string) (*TransferInstance, error) {
	return m.CreateTransferWithID("", name, localHost, localPort, targetHost, targetPort, protocol)
}

// CreateTransferWithID 使用指定 ID 创建转发实例（ID 为空时自动生成，用于与 DB 一致）
func (m *NetworkManager) CreateTransferWithID(id, name, localHost, localPort, targetHost, targetPort, protocol string) (*TransferInstance, error) {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return nil, err
	}
	if id == "" {
		id = newID("transfer")
	}
	now := time.Now()
	inst := &TransferInstance{
		ID: id, Name: name, LocalHost: localHost, LocalPort: localPort,
		TargetHost: targetHost, TargetPort: targetPort, Protocol: proto,
		Status: StatusStopped, CreatedAt: now, UpdatedAt: now, Transfer: NewTransfer(),
	}
	m.setupTransferCallbacks(inst)

	m.mutex.Lock()
	if _, exists := m.transfers[id]; exists {
		m.mutex.Unlock()
		return nil, fmt.Errorf("转发实例已存在: %s", id)
	}
	m.transfers[id] = inst
	snap := *inst
	m.mutex.Unlock()

	m.emitTransfer(&snap, "created", nil)
	return &snap, nil
}

func (m *NetworkManager) lookupTransfer(id string) (*TransferInstance, InstanceStatus, error) {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	inst, ok := m.transfers[id]
	if !ok {
		return nil, 0, fmt.Errorf("转发实例不存在: %s", id)
	}
	return inst, inst.Status, nil
}

// UpdateTransfer 修改转发配置（仅在未运行时允许）
func (m *NetworkManager) UpdateTransfer(id, name, localHost, localPort, targetHost, targetPort, protocol string) error {
	proto, err := normalizeProtocol(protocol)
	if err != nil {
		return err
	}
	inst, status, err := m.lookupTransfer(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("转发正在运行，请先停止再修改")
	}
	snap := m.updateTransfer(inst, func(t *TransferInstance) {
		t.Name, t.LocalHost, t.LocalPort = name, localHost, localPort
		t.TargetHost, t.TargetPort, t.Protocol = targetHost, targetPort, proto
		t.Error = ""
		if t.Status == StatusError {
			t.Status = StatusStopped
		}
	})
	m.emitTransfer(snap, "updated", nil)
	return nil
}

// SetTransferAutoStart 设置转发是否随程序启动自动运行
func (m *NetworkManager) SetTransferAutoStart(id string, autoStart bool) error {
	inst, _, err := m.lookupTransfer(id)
	if err != nil {
		return err
	}
	snap := m.updateTransfer(inst, func(t *TransferInstance) { t.AutoStart = autoStart })
	m.emitTransfer(snap, "updated", nil)
	return nil
}

// StartTransfer 启动转发。状态变化与事件由回调（OnStarted/OnError）产生。
func (m *NetworkManager) StartTransfer(id string) error {
	inst, status, err := m.lookupTransfer(id)
	if err != nil {
		return err
	}
	if status == StatusRunning {
		return fmt.Errorf("转发已经在运行中")
	}
	m.mutex.RLock()
	lh, lp, th, tp, proto := inst.LocalHost, inst.LocalPort, inst.TargetHost, inst.TargetPort, inst.Protocol
	m.mutex.RUnlock()
	return inst.Transfer.Start(lh, lp, th, tp, proto)
}

// StopTransfer 停止转发
func (m *NetworkManager) StopTransfer(id string) error {
	inst, status, err := m.lookupTransfer(id)
	if err != nil {
		return err
	}
	if status == StatusStopped {
		return nil
	}
	if err := inst.Transfer.Stop(); err != nil {
		return err
	}
	m.mutex.RLock()
	stillNotStopped := inst.Status != StatusStopped
	m.mutex.RUnlock()
	if stillNotStopped {
		snap := m.updateTransfer(inst, func(t *TransferInstance) { t.Status = StatusStopped })
		m.emitTransfer(snap, "stopped", nil)
	}
	return nil
}

// DeleteTransfer 删除转发
func (m *NetworkManager) DeleteTransfer(id string) error {
	m.mutex.Lock()
	inst, exists := m.transfers[id]
	if exists {
		delete(m.transfers, id)
	}
	m.mutex.Unlock()
	if !exists {
		return fmt.Errorf("转发实例不存在: %s", id)
	}

	inst.Transfer.Stop()

	m.mutex.RLock()
	snap := *inst
	m.mutex.RUnlock()
	m.emitTransfer(&snap, "deleted", nil)
	return nil
}

// GetTransfer 获取转发实例快照（含统计）
func (m *NetworkManager) GetTransfer(id string) (*TransferInstance, bool) {
	m.mutex.RLock()
	inst, ok := m.transfers[id]
	var snap TransferInstance
	if ok {
		snap = *inst
	}
	m.mutex.RUnlock()
	if !ok {
		return nil, false
	}
	return fillTransferStats(&snap), true
}

// ListTransfers 列出所有转发（快照副本，含统计），按创建时间排序
func (m *NetworkManager) ListTransfers() []*TransferInstance {
	m.mutex.RLock()
	instances := make([]*TransferInstance, 0, len(m.transfers))
	for _, inst := range m.transfers {
		cp := *inst
		instances = append(instances, &cp)
	}
	m.mutex.RUnlock()

	for _, inst := range instances {
		fillTransferStats(inst)
	}
	sortTransfers(instances)
	return instances
}

func sortTransfers(list []*TransferInstance) {
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
}

func (m *NetworkManager) setupTransferCallbacks(inst *TransferInstance) {
	t := inst.Transfer
	t.OnStarted = func() {
		snap := m.updateTransfer(inst, func(ti *TransferInstance) { ti.Status, ti.Error = StatusRunning, "" })
		m.emitTransfer(snap, "started", nil)
	}
	t.OnStopped = func() {
		snap := m.updateTransfer(inst, func(ti *TransferInstance) { ti.Status = StatusStopped })
		m.emitTransfer(snap, "stopped", nil)
	}
	t.OnDataTransferred = func(n int64) {
		if m.OnTransferBytes != nil {
			m.OnTransferBytes(inst, n)
		}
	}
	t.OnConnOpened = func() { m.emitTransfer(inst, "conn_opened", nil) }
	t.OnConnClosed = func() { m.emitTransfer(inst, "conn_closed", nil) }
	t.OnConnError = func(err error) {
		m.emitTransfer(inst, "conn_error", err.Error())
	}
	t.OnError = func(err error) {
		snap := m.updateTransfer(inst, func(ti *TransferInstance) { ti.Status, ti.Error = StatusError, err.Error() })
		m.emitTransfer(snap, "error", err.Error())
	}
}

// ===================== 汇总 =====================

// GetStats 获取管理器统计信息
func (m *NetworkManager) GetStats() map[string]interface{} {
	m.mutex.RLock()
	defer m.mutex.RUnlock()

	var runningClients, runningServers, runningTransfers int
	for _, inst := range m.clients {
		if inst.Status == StatusRunning {
			runningClients++
		}
	}
	for _, inst := range m.servers {
		if inst.Status == StatusRunning {
			runningServers++
		}
	}
	for _, inst := range m.transfers {
		if inst.Status == StatusRunning {
			runningTransfers++
		}
	}

	return map[string]interface{}{
		"total_clients":     len(m.clients),
		"running_clients":   runningClients,
		"total_servers":     len(m.servers),
		"running_servers":   runningServers,
		"total_transfers":   len(m.transfers),
		"running_transfers": runningTransfers,
	}
}

func runningIDs[T any](m *NetworkManager, items map[string]T, status func(T) InstanceStatus) []string {
	m.mutex.RLock()
	defer m.mutex.RUnlock()
	ids := make([]string, 0, len(items))
	for id, inst := range items {
		if status(inst) == StatusRunning {
			ids = append(ids, id)
		}
	}
	return ids
}

// GetRunningTransferIDs 在持锁下返回所有运行中的转发 ID
func (m *NetworkManager) GetRunningTransferIDs() []string {
	return runningIDs(m, m.transfers, func(t *TransferInstance) InstanceStatus { return t.Status })
}

// GetRunningServerIDs 在持锁下返回所有运行中的服务端 ID
func (m *NetworkManager) GetRunningServerIDs() []string {
	return runningIDs(m, m.servers, func(s *ServerInstance) InstanceStatus { return s.Status })
}

// GetRunningClientIDs 在持锁下返回所有运行中的客户端 ID
func (m *NetworkManager) GetRunningClientIDs() []string {
	return runningIDs(m, m.clients, func(c *ClientInstance) InstanceStatus { return c.Status })
}
