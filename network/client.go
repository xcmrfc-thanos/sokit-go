package network

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

// Client 表示一个网络客户端
type Client struct {
	conn        net.Conn
	connType    string // "TCP" 或 "UDP"
	host        string
	port        string
	isConnected bool
	connecting  bool
	mutex       sync.RWMutex

	// 回调函数
	OnConnected    func()
	OnDisconnected func()
	OnDataReceived func(data []byte)
	OnError        func(err error)
}

// NewClient 创建新的客户端实例
func NewClient() *Client {
	return &Client{
		isConnected: false,
	}
}

// Connect 连接到服务器。拨号（最长 10s）在锁外进行，避免期间阻塞 IsConnected/Send 等调用。
func (c *Client) Connect(host, port, protocol string) error {
	connType := strings.ToUpper(protocol)
	if connType != "TCP" && connType != "UDP" {
		return fmt.Errorf("不支持的协议: %s", protocol)
	}

	c.mutex.Lock()
	if c.connecting {
		c.mutex.Unlock()
		return fmt.Errorf("正在连接中，请稍候")
	}
	if c.isConnected {
		c.mutex.Unlock()
		return fmt.Errorf("已经连接到服务器")
	}
	c.connecting = true
	c.host = host
	c.port = port
	c.connType = connType
	c.mutex.Unlock()

	address := net.JoinHostPort(host, port)
	conn, err := net.DialTimeout(strings.ToLower(connType), address, 10*time.Second)

	c.mutex.Lock()
	c.connecting = false
	if err == nil {
		c.conn = conn
		c.isConnected = true
	}
	c.mutex.Unlock()

	if err != nil {
		err = fmt.Errorf("%s连接失败: %v", connType, err)
		if c.OnError != nil {
			c.OnError(err)
		}
		return err
	}

	if c.OnConnected != nil {
		c.OnConnected()
	}

	// 启动数据接收协程
	go c.receiveData(conn)

	return nil
}

// Disconnect 断开连接。关闭底层连接会让接收协程的 Read 立即返回，无需等待读超时。
func (c *Client) Disconnect() error {
	c.mutex.Lock()
	if !c.isConnected || c.conn == nil {
		c.mutex.Unlock()
		return nil
	}
	conn := c.conn
	c.isConnected = false
	c.conn = nil
	c.mutex.Unlock()

	err := conn.Close()

	if c.OnDisconnected != nil {
		c.OnDisconnected()
	}

	return err
}

// Send 发送数据。写操作不持锁：对端不读导致 Write 阻塞时，Disconnect 仍能关闭连接使其返回。
func (c *Client) Send(data []byte) error {
	c.mutex.RLock()
	conn := c.conn
	connected := c.isConnected
	c.mutex.RUnlock()

	if !connected || conn == nil {
		return fmt.Errorf("未连接到服务器")
	}

	if _, ok := conn.(*net.UDPConn); !ok {
		_ = conn.SetWriteDeadline(time.Now().Add(sendTimeout))
	}
	if _, err := conn.Write(data); err != nil {
		return fmt.Errorf("发送数据失败: %v", err)
	}
	return nil
}

// SendString 发送字符串数据
func (c *Client) SendString(data string) error {
	return c.Send([]byte(data))
}

// receiveData 接收数据的协程。阻塞读，不再每秒设置读超时空转。
func (c *Client) receiveData(conn net.Conn) {
	defer func() {
		if r := recover(); r != nil {
			if c.OnError != nil {
				c.OnError(fmt.Errorf("数据接收协程异常: %v", r))
			}
		}
	}()

	// TCP 4KB 足够；UDP 需能容纳最大数据报，否则大包被静默截断
	bufSize := 4096
	if _, ok := conn.(*net.UDPConn); ok {
		bufSize = maxUDPPacketSize
	}
	buffer := make([]byte, bufSize)

	for {
		n, err := conn.Read(buffer)
		if n > 0 && c.OnDataReceived != nil {
			data := make([]byte, n)
			copy(data, buffer[:n])
			c.OnDataReceived(data)
		}
		if err == nil {
			continue
		}

		// 仍是当前连接说明是对端关闭/网络错误；否则是 Disconnect 主动关闭，已由其触发回调
		c.mutex.Lock()
		owned := c.conn == conn
		if owned {
			c.isConnected = false
			c.conn = nil
		}
		c.mutex.Unlock()
		if !owned {
			return
		}

		conn.Close()
		if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && c.OnError != nil {
			c.OnError(err)
		}
		if c.OnDisconnected != nil {
			c.OnDisconnected()
		}
		return
	}
}

// IsConnecting 是否正在拨号
func (c *Client) IsConnecting() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.connecting
}

// LocalAddr 返回本地地址（未连接时为空）
func (c *Client) LocalAddr() string {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	if c.conn == nil {
		return ""
	}
	return c.conn.LocalAddr().String()
}

// IsConnected 检查是否已连接
func (c *Client) IsConnected() bool {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.isConnected
}

// GetConnectionInfo 获取连接信息
func (c *Client) GetConnectionInfo() (string, string, string) {
	c.mutex.RLock()
	defer c.mutex.RUnlock()
	return c.host, c.port, c.connType
}
