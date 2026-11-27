package network

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// maxUDPPacketSize UDP 单个数据报的最大载荷，缓冲区小于它会静默截断大包
	maxUDPPacketSize = 65535
	// DefaultUDPIdleTimeout UDP「虚拟连接」无数据多久后视为断开
	DefaultUDPIdleTimeout = 2 * time.Minute
	// sendTimeout TCP 发送写超时：对端不读数据时避免发送方永久阻塞
	sendTimeout = 10 * time.Second
)

var connSeq atomic.Uint64

// ConnectionInfo 连接快照（供 UI / JSON 使用）
type ConnectionInfo struct {
	ID          string    `json:"id"`
	Address     string    `json:"address"`
	Protocol    string    `json:"protocol"`
	ConnectedAt time.Time `json:"connected_at"`
	RxBytes     int64     `json:"rx_bytes"`
	TxBytes     int64     `json:"tx_bytes"`
}

// Connection 表示服务端上的一个客户端连接。
// TCP 为真实连接；UDP 为按对端地址区分的「虚拟连接」，空闲超时后自动移除。
type Connection struct {
	ID          string
	Address     string
	Protocol    string
	ConnectedAt time.Time

	server  *Server
	conn    net.Conn     // TCP
	udpConn *net.UDPConn // UDP：服务端监听 socket
	udpAddr *net.UDPAddr // UDP：对端地址

	mutex  sync.Mutex
	active bool

	rxBytes    atomic.Int64
	txBytes    atomic.Int64
	lastActive atomic.Int64 // UnixNano
}

func (c *Connection) touch() { c.lastActive.Store(time.Now().UnixNano()) }

// Info 返回连接快照
func (c *Connection) Info() ConnectionInfo {
	return ConnectionInfo{
		ID:          c.ID,
		Address:     c.Address,
		Protocol:    c.Protocol,
		ConnectedAt: c.ConnectedAt,
		RxBytes:     c.rxBytes.Load(),
		TxBytes:     c.txBytes.Load(),
	}
}

// IsActive 连接是否仍然有效
func (c *Connection) IsActive() bool {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	return c.active
}

// Send 发送数据到该客户端
func (c *Connection) Send(data []byte) error {
	if !c.IsActive() {
		return fmt.Errorf("连接已断开")
	}

	var err error
	if c.udpConn != nil {
		_, err = c.udpConn.WriteToUDP(data, c.udpAddr)
	} else {
		_ = c.conn.SetWriteDeadline(time.Now().Add(sendTimeout))
		_, err = c.conn.Write(data)
	}
	if err != nil {
		// TCP 写失败说明连接已不可用；UDP 写失败通常是暂时性的，不移除
		if c.conn != nil {
			c.Close()
		}
		return fmt.Errorf("发送数据失败: %v", err)
	}

	c.txBytes.Add(int64(len(data)))
	c.touch()
	return nil
}

// Close 关闭连接（幂等）。回调在锁外执行，避免与 Server.Stop 互相等待。
func (c *Connection) Close() error {
	c.mutex.Lock()
	if !c.active {
		c.mutex.Unlock()
		return nil
	}
	c.active = false
	c.mutex.Unlock()

	var err error
	if c.conn != nil {
		err = c.conn.Close()
	}
	if c.server != nil {
		c.server.connectionClosed(c)
	}
	return err
}

// Server 表示一个网络服务器
type Server struct {
	mutex       sync.RWMutex
	listener    net.Listener
	udpConn     *net.UDPConn
	host        string
	port        string
	protocol    string
	isRunning   bool
	connections map[string]*Connection
	stopCh      chan struct{}

	// MaxClients 最大客户端数，<=0 表示不限制
	MaxClients int
	// UDPIdleTimeout UDP 虚拟连接空闲超时，<=0 使用 DefaultUDPIdleTimeout
	UDPIdleTimeout time.Duration

	// 回调函数
	OnStarted            func()
	OnStopped            func()
	OnClientConnected    func(conn *Connection)
	OnClientDisconnected func(conn *Connection)
	OnDataReceived       func(conn *Connection, data []byte)
	OnError              func(err error)  // 致命错误（如监听失败）
	OnNotice             func(msg string) // 非致命提示（如超过最大连接数被拒绝）
}

// NewServer 创建新的服务器实例
func NewServer() *Server {
	return &Server{connections: make(map[string]*Connection)}
}

// Start 在所有网卡上启动服务器
func (s *Server) Start(port, protocol string) error {
	return s.StartOn("", port, protocol)
}

// StartOn 在指定地址上启动服务器（host 为空表示所有网卡）
func (s *Server) StartOn(host, port, protocol string) error {
	proto := strings.ToUpper(protocol)
	if proto != "TCP" && proto != "UDP" {
		return fmt.Errorf("不支持的协议: %s", protocol)
	}

	s.mutex.Lock()
	if s.isRunning {
		s.mutex.Unlock()
		return fmt.Errorf("服务器已在运行")
	}

	address := net.JoinHostPort(host, port)
	var err error
	if proto == "TCP" {
		var l net.Listener
		if l, err = net.Listen("tcp", address); err == nil {
			s.listener = l
		} else {
			err = fmt.Errorf("TCP服务器启动失败: %v", err)
		}
	} else {
		var udpAddr *net.UDPAddr
		if udpAddr, err = net.ResolveUDPAddr("udp", address); err != nil {
			err = fmt.Errorf("UDP地址解析失败: %v", err)
		} else if conn, lerr := net.ListenUDP("udp", udpAddr); lerr == nil {
			s.udpConn = conn
		} else {
			err = fmt.Errorf("UDP服务器启动失败: %v", lerr)
		}
	}
	if err != nil {
		s.mutex.Unlock()
		if s.OnError != nil {
			s.OnError(err)
		}
		return err
	}

	s.host, s.port, s.protocol = host, port, proto
	s.isRunning = true
	s.stopCh = make(chan struct{})
	listener, udpConn, stopCh := s.listener, s.udpConn, s.stopCh
	s.mutex.Unlock()

	if s.OnStarted != nil {
		s.OnStarted()
	}

	// 监听对象作为参数传入，避免与 Stop 置 nil 产生竞态
	if proto == "TCP" {
		go s.acceptTCPConnections(listener)
	} else {
		go s.acceptUDPConnections(udpConn)
		go s.reapIdleUDP(stopCh)
	}
	return nil
}

// Addr 返回实际监听地址（端口为 0 时可用于获取系统分配的端口）
func (s *Server) Addr() net.Addr {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	if s.listener != nil {
		return s.listener.Addr()
	}
	if s.udpConn != nil {
		return s.udpConn.LocalAddr()
	}
	return nil
}

// Stop 停止服务器
func (s *Server) Stop() error {
	s.mutex.Lock()
	if !s.isRunning {
		s.mutex.Unlock()
		return nil
	}

	// 锁内摘出待关闭对象，锁外关闭：Connection.Close 会回调 connectionClosed 重新取锁
	s.isRunning = false
	connections := s.connections
	s.connections = make(map[string]*Connection)
	listener, udpConn := s.listener, s.udpConn
	s.listener, s.udpConn = nil, nil
	close(s.stopCh)
	s.mutex.Unlock()

	if listener != nil {
		listener.Close()
	}
	if udpConn != nil {
		udpConn.Close()
	}
	for _, conn := range connections {
		conn.Close()
	}

	if s.OnStopped != nil {
		s.OnStopped()
	}
	return nil
}

func (s *Server) notice(format string, args ...interface{}) {
	if s.OnNotice != nil {
		s.OnNotice(fmt.Sprintf(format, args...))
	}
}

// acceptTCPConnections 接受TCP连接
func (s *Server) acceptTCPConnections(listener net.Listener) {
	for {
		netConn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || !s.IsRunning() {
				return
			}
			// 暂时性错误（如文件描述符耗尽）：提示并退避，服务继续运行
			s.notice("接受连接失败: %v", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}

		conn := &Connection{
			ID:          fmt.Sprintf("tcp-%d", connSeq.Add(1)),
			Address:     netConn.RemoteAddr().String(),
			Protocol:    "TCP",
			ConnectedAt: time.Now(),
			server:      s,
			conn:        netConn,
			active:      true,
		}
		conn.touch()

		switch s.addConnection(conn) {
		case addStopped:
			netConn.Close()
			return
		case addFull:
			netConn.Close()
			s.notice("已达到最大客户端数 %d，拒绝连接 %s", s.MaxClients, conn.Address)
			continue
		}

		// Stop 可能恰好在加入后关闭了它：此时已触发过断开回调，不再补发连接回调，保证事件顺序
		if s.OnClientConnected != nil && conn.IsActive() {
			s.OnClientConnected(conn)
		}
		go s.receiveTCPData(conn)
	}
}

// receiveTCPData 接收TCP数据。阻塞读：关闭连接会让 Read 立即返回，无需轮询超时。
func (s *Server) receiveTCPData(conn *Connection) {
	defer conn.Close()

	buffer := make([]byte, 4096)
	for {
		n, err := conn.conn.Read(buffer)
		if n > 0 {
			conn.rxBytes.Add(int64(n))
			conn.touch()
			if s.OnDataReceived != nil {
				data := make([]byte, n)
				copy(data, buffer[:n])
				s.OnDataReceived(conn, data)
			}
		}
		if err != nil {
			return
		}
	}
}

// acceptUDPConnections 接收UDP数据报，并按对端地址维护虚拟连接
func (s *Server) acceptUDPConnections(udpConn *net.UDPConn) {
	buffer := make([]byte, maxUDPPacketSize)

	for {
		n, remoteAddr, err := udpConn.ReadFromUDP(buffer)
		if err != nil {
			if errors.Is(err, net.ErrClosed) || !s.IsRunning() {
				return
			}
			// 例如 Windows 上收到 ICMP 端口不可达会返回错误，属暂时性，继续接收
			continue
		}

		id := "udp-" + remoteAddr.String()
		s.mutex.RLock()
		conn := s.connections[id]
		s.mutex.RUnlock()

		if conn == nil {
			conn = &Connection{
				ID:          id,
				Address:     remoteAddr.String(),
				Protocol:    "UDP",
				ConnectedAt: time.Now(),
				server:      s,
				udpConn:     udpConn,
				udpAddr:     remoteAddr,
				active:      true,
			}
			conn.touch() // 加入列表前记录活跃时间，避免清理协程把刚建立的连接当作空闲移除
			switch s.addConnection(conn) {
			case addStopped:
				return
			case addFull:
				continue // 超过上限的新对端直接丢弃其数据报
			}
			if s.OnClientConnected != nil {
				s.OnClientConnected(conn)
			}
		}

		conn.rxBytes.Add(int64(n))
		conn.touch()
		if s.OnDataReceived != nil {
			data := make([]byte, n)
			copy(data, buffer[:n])
			s.OnDataReceived(conn, data)
		}
	}
}

// reapIdleUDP 定期移除空闲的 UDP 虚拟连接
func (s *Server) reapIdleUDP(stopCh chan struct{}) {
	timeout := s.UDPIdleTimeout
	if timeout <= 0 {
		timeout = DefaultUDPIdleTimeout
	}
	interval := timeout / 4
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	if interval > 10*time.Second {
		interval = 10 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			deadline := time.Now().Add(-timeout).UnixNano()
			for _, conn := range s.GetConnections() {
				if conn.lastActive.Load() < deadline {
					conn.Close()
				}
			}
		}
	}
}

type addResult int

const (
	addOK addResult = iota
	addStopped
	addFull
)

func (s *Server) addConnection(conn *Connection) addResult {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if !s.isRunning {
		return addStopped
	}
	if s.MaxClients > 0 && len(s.connections) >= s.MaxClients {
		return addFull
	}
	s.connections[conn.ID] = conn
	return addOK
}

// connectionClosed 由 Connection.Close 调用
func (s *Server) connectionClosed(conn *Connection) {
	s.mutex.Lock()
	if s.connections[conn.ID] == conn {
		delete(s.connections, conn.ID)
	}
	s.mutex.Unlock()

	if s.OnClientDisconnected != nil {
		s.OnClientDisconnected(conn)
	}
}

// GetConnections 获取所有连接
func (s *Server) GetConnections() []*Connection {
	s.mutex.RLock()
	defer s.mutex.RUnlock()

	connections := make([]*Connection, 0, len(s.connections))
	for _, conn := range s.connections {
		connections = append(connections, conn)
	}
	return connections
}

// GetConnectionInfos 获取所有连接的快照，按连接时间排序
func (s *Server) GetConnectionInfos() []ConnectionInfo {
	conns := s.GetConnections()
	infos := make([]ConnectionInfo, 0, len(conns))
	for _, c := range conns {
		infos = append(infos, c.Info())
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].ConnectedAt.Before(infos[j].ConnectedAt) })
	return infos
}

func (s *Server) getConnection(id string) (*Connection, error) {
	s.mutex.RLock()
	conn, exists := s.connections[id]
	s.mutex.RUnlock()
	if !exists {
		return nil, fmt.Errorf("连接不存在或已断开: %s", id)
	}
	return conn, nil
}

// DisconnectClient 断开指定客户端
func (s *Server) DisconnectClient(connectionID string) error {
	conn, err := s.getConnection(connectionID)
	if err != nil {
		return err
	}
	return conn.Close()
}

// SendToClient 向指定客户端发送数据
func (s *Server) SendToClient(connectionID string, data []byte) error {
	conn, err := s.getConnection(connectionID)
	if err != nil {
		return err
	}
	return conn.Send(data)
}

// SendToAll 向所有客户端并行发送数据，返回成功发送的客户端数和遇到的第一个错误。
// 并行发送：个别不读数据的客户端（写超时 10s）不会让其余客户端也排队等待。
func (s *Server) SendToAll(data []byte) (int, error) {
	conns := s.GetConnections()
	if len(conns) == 1 {
		if err := conns[0].Send(data); err != nil {
			return 0, fmt.Errorf("%s: %v", conns[0].Address, err)
		}
		return 1, nil
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		sent     int
		firstErr error
		sem      = make(chan struct{}, 64)
	)
	for _, conn := range conns {
		wg.Add(1)
		sem <- struct{}{}
		go func(c *Connection) {
			defer func() { <-sem; wg.Done() }()
			err := c.Send(data)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %v", c.Address, err)
				}
				return
			}
			sent++
		}(conn)
	}
	wg.Wait()
	return sent, firstErr
}

// IsRunning 检查服务器是否运行
func (s *Server) IsRunning() bool {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.isRunning
}

// GetServerInfo 获取服务器信息
func (s *Server) GetServerInfo() (string, string) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return s.port, s.protocol
}
