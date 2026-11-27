package network

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// maxUDPPacketSize UDP 单个数据报的最大载荷，缓冲区小于它会静默截断大包
const maxUDPPacketSize = 65535

// Connection 表示一个客户端连接
type Connection struct {
	ID       string
	Conn     net.Conn
	Address  string
	Protocol string
	IsActive bool
	mutex    sync.RWMutex

	OnDataReceived func(data []byte)
	OnDisconnected func()
}

// NewConnection 创建新的连接实例
func NewConnection(id string, conn net.Conn, protocol string) *Connection {
	return &Connection{
		ID:       id,
		Conn:     conn,
		Address:  conn.RemoteAddr().String(),
		Protocol: protocol,
		IsActive: true,
	}
}

// GetIsActive 线程安全地读取连接是否活跃（避免 receiveTCPData 与 Close 的 data race）
func (c *Connection) GetIsActive() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.IsActive && c.Conn != nil
}

// Send 发送数据到客户端
func (c *Connection) Send(data []byte) error {
	c.mutex.RLock()
	if !c.IsActive || c.Conn == nil {
		c.mutex.RUnlock()
		return fmt.Errorf("连接已断开")
	}
	conn := c.Conn
	c.mutex.RUnlock()

	_, err := conn.Write(data)
	if err != nil {
		c.Close()
		return fmt.Errorf("发送数据失败: %v", err)
	}

	return nil
}

// SendString 发送字符串数据
func (c *Connection) SendString(data string) error {
	return c.Send([]byte(data))
}

// Close 关闭连接。回调在锁外执行，避免回调里再取 Server.mutex 时与 Stop 互相等待。
func (c *Connection) Close() error {
	c.mutex.Lock()
	if !c.IsActive || c.Conn == nil {
		c.mutex.Unlock()
		return nil
	}
	c.IsActive = false
	conn := c.Conn
	c.mutex.Unlock()

	err := conn.Close()

	if c.OnDisconnected != nil {
		c.OnDisconnected()
	}

	return err
}

// Server 表示一个网络服务器
type Server struct {
	listener    net.Listener
	udpConn     *net.UDPConn
	port        string
	protocol    string
	isRunning   bool
	connections map[string]*Connection
	mutex       sync.RWMutex

	// 回调函数
	OnStarted            func()
	OnStopped            func()
	OnClientConnected    func(conn *Connection)
	OnClientDisconnected func(conn *Connection)
	OnDataReceived       func(conn *Connection, data []byte)
	OnError              func(err error)
}

// NewServer 创建新的服务器实例
func NewServer() *Server {
	return &Server{
		connections: make(map[string]*Connection),
		isRunning:   false,
	}
}

// Start 启动服务器
func (s *Server) Start(port, protocol string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	if s.isRunning {
		return fmt.Errorf("服务器已在运行")
	}

	s.port = port
	s.protocol = strings.ToUpper(protocol)

	var err error

	switch s.protocol {
	case "TCP":
		err = s.startTCP()
	case "UDP":
		err = s.startUDP()
	default:
		return fmt.Errorf("不支持的协议: %s", protocol)
	}

	if err != nil {
		if s.OnError != nil {
			s.OnError(err)
		}
		return err
	}

	s.isRunning = true

	if s.OnStarted != nil {
		s.OnStarted()
	}

	// 启动监听协程（把监听对象作为参数传入，避免与 Stop 置 nil 产生竞态）
	if s.protocol == "TCP" {
		go s.acceptTCPConnections(s.listener)
	} else {
		go s.acceptUDPConnections(s.udpConn)
	}

	return nil
}

// startTCP 启动TCP服务器
func (s *Server) startTCP() error {
	address := fmt.Sprintf(":%s", s.port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("TCP服务器启动失败: %v", err)
	}

	s.listener = listener
	return nil
}

// startUDP 启动UDP服务器
func (s *Server) startUDP() error {
	address := fmt.Sprintf(":%s", s.port)
	udpAddr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return fmt.Errorf("UDP地址解析失败: %v", err)
	}

	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return fmt.Errorf("UDP服务器启动失败: %v", err)
	}

	s.udpConn = conn
	return nil
}

// Stop 停止服务器
func (s *Server) Stop() error {
	s.mutex.Lock()
	if !s.isRunning {
		s.mutex.Unlock()
		return nil
	}

	// 先设置为停止状态，防止accept协程报错；在锁内摘出待关闭对象，锁外关闭，
	// 否则 Connection.Close -> OnDisconnected -> removeConnection 会重入 s.mutex 死锁。
	s.isRunning = false
	connections := s.connections
	s.connections = make(map[string]*Connection)
	listener, udpConn := s.listener, s.udpConn
	s.listener, s.udpConn = nil, nil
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

// acceptTCPConnections 接受TCP连接
func (s *Server) acceptTCPConnections(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if s.IsRunning() && s.OnError != nil {
				s.OnError(err)
			}
			return
		}

		// 创建新连接
		connectionID := fmt.Sprintf("tcp_%s_%d", conn.RemoteAddr().String(), time.Now().UnixNano())
		connection := NewConnection(connectionID, conn, "TCP")

		// 设置回调
		connection.OnDataReceived = func(data []byte) {
			if s.OnDataReceived != nil {
				s.OnDataReceived(connection, data)
			}
		}

		connection.OnDisconnected = func() {
			s.removeConnection(connectionID)
			if s.OnClientDisconnected != nil {
				s.OnClientDisconnected(connection)
			}
		}

		// 添加到连接列表（Stop 已执行则直接关闭，避免泄漏）
		if !s.addConnection(connectionID, connection) {
			conn.Close()
			return
		}

		// 通知新连接
		if s.OnClientConnected != nil {
			s.OnClientConnected(connection)
		}

		// 启动数据接收协程
		go s.receiveTCPData(connection, conn)
	}
}

// acceptUDPConnections 接受UDP连接
func (s *Server) acceptUDPConnections(udpConn *net.UDPConn) {
	buffer := make([]byte, maxUDPPacketSize)

	for {
		n, remoteAddr, err := udpConn.ReadFromUDP(buffer)
		if err != nil {
			if s.IsRunning() && s.OnError != nil {
				s.OnError(err)
			}
			return
		}

		// 为UDP创建虚拟连接
		connectionID := fmt.Sprintf("udp_%s", remoteAddr.String())

		s.mutex.RLock()
		connection, exists := s.connections[connectionID]
		s.mutex.RUnlock()

		if !exists {
			// 创建新的UDP连接
			connection = &Connection{
				ID:       connectionID,
				Address:  remoteAddr.String(),
				Protocol: "UDP",
				IsActive: true,
			}

			// 设置回调
			connection.OnDataReceived = func(data []byte) {
				if s.OnDataReceived != nil {
					s.OnDataReceived(connection, data)
				}
			}

			connection.OnDisconnected = func() {
				s.removeConnection(connectionID)
				if s.OnClientDisconnected != nil {
					s.OnClientDisconnected(connection)
				}
			}

			// 添加到连接列表
			if !s.addConnection(connectionID, connection) {
				return
			}

			// 通知新连接
			if s.OnClientConnected != nil {
				s.OnClientConnected(connection)
			}
		}

		// 处理接收到的数据
		if n > 0 {
			data := make([]byte, n)
			copy(data, buffer[:n])

			// 直接调用数据接收回调，确保每个UDP包都被处理
			if s.OnDataReceived != nil {
				s.OnDataReceived(connection, data)
			}
		}
	}
}

// receiveTCPData 接收TCP数据的协程。
// 阻塞读即可：Close/Stop 关闭底层连接会让 Read 立即返回错误。
// 不再设置 1s 读超时——旧实现把超时当成断开，空闲 1s 的客户端会被踢掉，且每秒空转唤醒。
func (s *Server) receiveTCPData(conn *Connection, netConn net.Conn) {
	defer conn.Close()

	buffer := make([]byte, 4096)
	for {
		n, err := netConn.Read(buffer)
		if n > 0 && conn.OnDataReceived != nil {
			data := make([]byte, n)
			copy(data, buffer[:n])
			conn.OnDataReceived(data)
		}
		if err != nil {
			return
		}
	}
}

// addConnection 添加连接；服务器已停止时返回 false
func (s *Server) addConnection(id string, conn *Connection) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if !s.isRunning {
		return false
	}
	s.connections[id] = conn
	return true
}

// removeConnection 移除连接
func (s *Server) removeConnection(id string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.connections, id)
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

// DisconnectClient 断开指定客户端
func (s *Server) DisconnectClient(connectionID string) error {
	s.mutex.RLock()
	conn, exists := s.connections[connectionID]
	s.mutex.RUnlock()

	if !exists {
		return fmt.Errorf("连接不存在: %s", connectionID)
	}

	return conn.Close()
}

// SendToClient 向指定客户端发送数据
func (s *Server) SendToClient(connectionID string, data []byte) error {
	s.mutex.RLock()
	conn, exists := s.connections[connectionID]
	s.mutex.RUnlock()

	if !exists {
		return fmt.Errorf("连接不存在: %s", connectionID)
	}

	return conn.Send(data)
}

// SendToAll 向所有客户端发送数据
func (s *Server) SendToAll(data []byte) {
	s.mutex.RLock()
	connections := make([]*Connection, 0, len(s.connections))
	for _, conn := range s.connections {
		connections = append(connections, conn)
	}
	s.mutex.RUnlock()

	for _, conn := range connections {
		conn.Send(data)
	}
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
