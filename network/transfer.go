package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sokit-go/utils"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Transfer 表示一个端口转发器
type Transfer struct {
	listener    net.Listener
	udpConn     *net.UDPConn // UDP 模式的本地监听 socket，Stop 时必须关闭以释放端口
	localAddr   string
	targetAddr  string
	protocol    string
	isRunning   bool
	mutex       sync.RWMutex
	connections map[net.Conn]bool
	connMutex   sync.RWMutex

	// 统计信息
	bytesTransferred  int64
	startTime         time.Time
	activeConnections int64

	// 性能优化
	config             *utils.Config
	bufferPool         sync.Pool
	ctx                context.Context
	cancel             context.CancelFunc
	maxConnections     int64
	currentConnections int64

	// IdleTimeout 连接双向空闲超时；为 0 时使用配置中的 read_timeout
	IdleTimeout time.Duration

	// 回调函数
	OnStarted         func()
	OnStopped         func()
	OnDataTransferred func(bytes int64) // 每转发一个数据块调用一次，位于热路径，实现必须足够轻量
	OnError           func(err error)   // 致命错误（启动失败），会使转发进入错误状态
	OnConnError       func(err error)   // 单个连接的错误（目标不可达、读写失败等），转发本身继续运行
	OnConnOpened      func()            // 新的客户端连接（UDP 为新的对端）
	OnConnClosed      func()
}

func (t *Transfer) idleTimeout() time.Duration {
	if t.IdleTimeout > 0 {
		return t.IdleTimeout
	}
	return time.Duration(t.config.GetTransferConfig().ReadTimeout) * time.Second
}

// connError 报告单个连接级别的错误；转发已停止时不再报告
func (t *Transfer) connError(format string, args ...interface{}) {
	if t.OnConnError != nil && t.IsRunning() {
		t.OnConnError(fmt.Errorf(format, args...))
	}
}

// NewTransfer 创建新的端口转发器实例
func NewTransfer() *Transfer {
	config := utils.GetConfig()
	transferConfig := config.GetTransferConfig()

	ctx, cancel := context.WithCancel(context.Background())

	t := &Transfer{
		isRunning:      false,
		connections:    make(map[net.Conn]bool),
		config:         config,
		ctx:            ctx,
		cancel:         cancel,
		maxConnections: int64(transferConfig.MaxConnections),
	}

	// 初始化缓冲区池
	t.bufferPool = sync.Pool{
		New: func() interface{} {
			b := make([]byte, transferConfig.BufferSize)
			return &b
		},
	}

	return t
}

// Start 开始端口转发
func (t *Transfer) Start(localHost, localPort, targetHost, targetPort, protocol string) error {
	t.mutex.Lock()
	defer t.mutex.Unlock()

	if t.isRunning {
		return fmt.Errorf("端口转发已在运行")
	}

	// 重新创建上下文，确保每次启动都有新的上下文
	t.ctx, t.cancel = context.WithCancel(context.Background())

	t.localAddr = net.JoinHostPort(localHost, localPort)
	t.targetAddr = net.JoinHostPort(targetHost, targetPort)
	t.protocol = strings.ToUpper(protocol)

	// 添加调试日志
	utils.GetLogger().Info("启动转发: %s -> %s (%s)", t.localAddr, t.targetAddr, t.protocol)

	var err error

	switch t.protocol {
	case "TCP":
		err = t.startTCPForward()
	case "UDP":
		err = t.startUDPForward()
	default:
		return fmt.Errorf("不支持的协议: %s", protocol)
	}

	if err != nil {
		utils.GetLogger().Error("转发启动失败: %v", err)
		if t.OnError != nil {
			t.OnError(err)
		}
		return err
	}

	t.isRunning = true
	t.startTime = time.Now()
	atomic.StoreInt64(&t.bytesTransferred, 0)

	utils.GetLogger().Info("转发启动成功: %s -> %s", t.localAddr, t.targetAddr)

	if t.OnStarted != nil {
		t.OnStarted()
	}

	return nil
}

// startTCPForward 启动TCP端口转发
func (t *Transfer) startTCPForward() error {
	utils.GetLogger().Info("启动TCP转发监听: %s", t.localAddr)

	listener, err := net.Listen("tcp", t.localAddr)
	if err != nil {
		utils.GetLogger().Error("TCP监听失败: %v", err)
		return fmt.Errorf("监听本地端口失败: %v", err)
	}

	t.listener = listener
	utils.GetLogger().Info("TCP监听器创建成功: %s", t.localAddr)

	// 启动连接接受协程（listener 作为参数传入，避免与 Stop 置 nil 竞态）
	go t.acceptConnections(t.ctx, listener)

	return nil
}

// acceptConnections 接受客户端连接
func (t *Transfer) acceptConnections(ctx context.Context, listener net.Listener) {
	defer listener.Close()

	utils.GetLogger().Info("开始接受TCP连接: %s", t.localAddr)

	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				utils.GetLogger().Info("转发已停止，退出接受协程")
				return
			}
			t.connError("接受连接失败: %v", err)
			// 临时错误（如文件描述符耗尽）时稍作退避，避免空转刷屏
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}

		utils.GetLogger().Info("接受新连接: %s -> %s", conn.RemoteAddr(), t.targetAddr)

		// 先增加计数再检查限制，保证与 handleConnection 的 defer 语义一致
		current := atomic.AddInt64(&t.currentConnections, 1)
		if current > t.maxConnections {
			atomic.AddInt64(&t.currentConnections, -1)
			conn.Close()
			utils.GetLogger().Warn("连接数已达到最大值: %d", t.maxConnections)
			t.connError("连接数已达到最大值 %d，拒绝 %s", t.maxConnections, conn.RemoteAddr())
			continue
		}

		// 记录连接；Stop 已执行（ctx 已取消）则直接关闭，避免漏关
		t.connMutex.Lock()
		if ctx.Err() != nil {
			t.connMutex.Unlock()
			atomic.AddInt64(&t.currentConnections, -1)
			conn.Close()
			return
		}
		t.connections[conn] = true
		atomic.AddInt64(&t.activeConnections, 1)
		t.connMutex.Unlock()
		if t.OnConnOpened != nil {
			t.OnConnOpened()
		}

		// 处理连接
		go t.handleConnection(ctx, conn)
	}
}

// handleConnection 处理单个客户端连接
func (t *Transfer) handleConnection(ctx context.Context, clientConn net.Conn) {
	// 每个连接退出时精确减计数；不再读 t.isRunning，避免与 Stop 的锁顺序反转（t.mutex -> connMutex）
	defer func() {
		clientConn.Close()
		t.connMutex.Lock()
		delete(t.connections, clientConn)
		t.connMutex.Unlock()
		atomic.AddInt64(&t.activeConnections, -1)
		atomic.AddInt64(&t.currentConnections, -1)
		if t.OnConnClosed != nil {
			t.OnConnClosed()
		}
	}()

	// 连接到目标服务器（失败时重试几次，避免临时 DNS/网络抖动直接断开）
	transferConfig := t.config.GetTransferConfig()
	dialer := &net.Dialer{
		Timeout: time.Duration(transferConfig.WriteTimeout) * time.Second,
	}
	const dialRetries = 3
	const dialRetryInterval = 1 * time.Second

	var targetConn net.Conn
	var err error
	for attempt := 0; attempt < dialRetries; attempt++ {
		targetConn, err = dialer.DialContext(ctx, "tcp", t.targetAddr)
		if err == nil {
			break
		}
		if attempt < dialRetries-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(dialRetryInterval):
			}
		}
	}
	if ctx.Err() != nil {
		if targetConn != nil {
			targetConn.Close()
		}
		return
	}
	if err != nil {
		t.connError("连接目标服务器失败 [%s]: %v", t.targetAddr, err)
		return
	}
	defer targetConn.Close()

	// 启动双向数据转发。空闲超时按「两个方向都没有数据」计算，
	// 避免下载、长轮询等单向流量的长连接因另一方向空闲而被误断。
	idle := t.idleTimeout()
	var lastActive atomic.Int64
	lastActive.Store(time.Now().UnixNano())

	done := make(chan error, 2)
	go func() { done <- t.forwardData(ctx, clientConn, targetConn, "client->target", idle, &lastActive) }()
	go func() { done <- t.forwardData(ctx, targetConn, clientConn, "target->client", idle, &lastActive) }()

	// 一个方向正常结束（EOF）只半关闭对端写方向，另一方向继续；出错或空闲超时则关闭两端
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				clientConn.Close()
				targetConn.Close()
			}
		case <-ctx.Done():
			return
		}
	}
}

// errConnFinished 表示连接因关闭/空闲超时而结束，需要关闭两端但无需上报错误
var errConnFinished = errors.New("connection finished")

// isClosedConnError 判断是否为「连接已关闭」类错误（对端或本端关闭，属正常断开）
func isClosedConnError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "use of closed network connection") ||
		strings.Contains(s, "connection reset by peer") ||
		strings.Contains(s, "broken pipe")
}

// closeWrite 半关闭写方向；不支持时整体关闭
func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	c.Close()
}

// forwardData 单向转发数据。返回 nil 表示源端正常结束（已半关闭目标写方向）；
// 返回非 nil 表示需要关闭两端。
func (t *Transfer) forwardData(ctx context.Context, src, dst net.Conn, direction string, idle time.Duration, lastActive *atomic.Int64) error {
	bufPtr := t.bufferPool.Get().(*[]byte)
	defer t.bufferPool.Put(bufPtr)
	buffer := *bufPtr

	writeTimeout := time.Duration(t.config.GetTransferConfig().WriteTimeout) * time.Second

	for {
		if ctx.Err() != nil {
			return errConnFinished
		}

		_ = src.SetReadDeadline(time.Now().Add(idle))
		n, err := src.Read(buffer)

		if n > 0 {
			now := time.Now()
			lastActive.Store(now.UnixNano())
			_ = dst.SetWriteDeadline(now.Add(writeTimeout))
			if _, werr := dst.Write(buffer[:n]); werr != nil {
				if !isClosedConnError(werr) {
					t.connError("写入数据失败 [%s]: %v", direction, werr)
				}
				return errConnFinished
			}
			atomic.AddInt64(&t.bytesTransferred, int64(n))
			if t.OnDataTransferred != nil {
				t.OnDataTransferred(int64(n))
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				closeWrite(dst)
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				// 另一方向近期仍有数据则继续等待，双向都空闲才断开
				if time.Since(time.Unix(0, lastActive.Load())) < idle {
					continue
				}
				return errConnFinished
			}
			if !isClosedConnError(err) {
				t.connError("读取数据失败 [%s]: %v", direction, err)
			}
			return errConnFinished
		}
	}
}

// startUDPForward 启动UDP端口转发
func (t *Transfer) startUDPForward() error {
	// 解析本地和目标地址
	localAddr, err := net.ResolveUDPAddr("udp", t.localAddr)
	if err != nil {
		return fmt.Errorf("解析本地地址失败: %v", err)
	}

	targetAddr, err := net.ResolveUDPAddr("udp", t.targetAddr)
	if err != nil {
		return fmt.Errorf("解析目标地址失败: %v", err)
	}

	// 创建UDP监听器
	listener, err := net.ListenUDP("udp", localAddr)
	if err != nil {
		return fmt.Errorf("创建UDP监听器失败: %v", err)
	}
	t.udpConn = listener

	// 每个客户端地址对应一个到目标服务器的 UDP 连接
	type udpPeer struct {
		conn *net.UDPConn
		last atomic.Int64 // 任一方向最近一次有数据的时间（UnixNano）
	}
	peers := make(map[string]*udpPeer)
	var peersMu sync.Mutex
	idle := t.idleTimeout()

	// removePeer 只移除仍是同一对象的条目，避免旧协程误删同一地址新建的连接
	removePeer := func(key string, p *udpPeer) {
		peersMu.Lock()
		cur, ok := peers[key]
		if ok && cur == p {
			delete(peers, key)
		}
		peersMu.Unlock()
		p.conn.Close()
		if ok && cur == p {
			atomic.AddInt64(&t.activeConnections, -1)
			if t.OnConnClosed != nil {
				t.OnConnClosed()
			}
		}
	}

	// 目标服务器 -> 客户端。双向都空闲超过 idle 才回收
	respond := func(key string, p *udpPeer, client *net.UDPAddr) {
		defer removePeer(key, p)
		buf := make([]byte, maxUDPPacketSize)
		for {
			_ = p.conn.SetReadDeadline(time.Unix(0, p.last.Load()).Add(idle))
			n, err := p.conn.Read(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, p.last.Load())) < idle {
					continue // 客户端仍在发送，延长等待
				}
				return
			}
			p.last.Store(time.Now().UnixNano())
			if _, err := listener.WriteToUDP(buf[:n], client); err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				t.connError("UDP写入错误: %v", err)
				continue
			}
			atomic.AddInt64(&t.bytesTransferred, int64(n))
			if t.OnDataTransferred != nil {
				t.OnDataTransferred(int64(n))
			}
		}
	}

	// 客户端 -> 目标服务器
	go func() {
		buffer := make([]byte, maxUDPPacketSize)
		for {
			n, clientAddr, err := listener.ReadFromUDP(buffer)
			if err != nil {
				// 监听 socket 已关闭（Stop）时退出；即使紧接着又 Start 了新一轮，也不能在旧 socket 上空转
				if errors.Is(err, net.ErrClosed) || !t.IsRunning() {
					break
				}
				t.connError("UDP读取错误: %v", err)
				continue
			}

			key := clientAddr.String()
			peersMu.Lock()
			p := peers[key]
			peersMu.Unlock()

			if p == nil {
				conn, err := net.DialUDP("udp", nil, targetAddr)
				if err != nil {
					t.connError("连接目标服务器失败: %v", err)
					continue
				}
				p = &udpPeer{conn: conn}
				p.last.Store(time.Now().UnixNano())
				peersMu.Lock()
				peers[key] = p
				peersMu.Unlock()
				atomic.AddInt64(&t.activeConnections, 1)
				if t.OnConnOpened != nil {
					t.OnConnOpened()
				}
				go respond(key, p, clientAddr)
			}
			p.last.Store(time.Now().UnixNano())

			if _, err := p.conn.Write(buffer[:n]); err != nil {
				t.connError("转发数据到目标服务器失败: %v", err)
				removePeer(key, p)
				continue
			}
			atomic.AddInt64(&t.bytesTransferred, int64(n))
			if t.OnDataTransferred != nil {
				t.OnDataTransferred(int64(n))
			}
		}

		// 清理本轮的所有对端
		peersMu.Lock()
		all := make(map[string]*udpPeer, len(peers))
		for k, p := range peers {
			all[k] = p
		}
		peersMu.Unlock()
		for k, p := range all {
			removePeer(k, p)
		}
		listener.Close()
	}()

	return nil
}

// Stop 停止端口转发
func (t *Transfer) Stop() error {
	t.mutex.Lock()
	if !t.isRunning {
		t.mutex.Unlock()
		return nil
	}
	t.isRunning = false
	t.cancel()
	listener, udpConn := t.listener, t.udpConn
	t.listener, t.udpConn = nil, nil
	t.mutex.Unlock()

	// 关闭监听器（UDP 模式关闭 socket 才能让读协程退出并释放端口）
	if listener != nil {
		listener.Close()
	}
	if udpConn != nil {
		udpConn.Close()
	}

	// 关闭所有活动连接；计数由各 handleConnection 退出时递减
	t.connMutex.Lock()
	for conn := range t.connections {
		conn.Close()
	}
	t.connMutex.Unlock()

	if t.OnStopped != nil {
		t.OnStopped()
	}

	return nil
}

// GetActiveConnections 获取活动连接数
func (t *Transfer) GetActiveConnections() int {
	return int(atomic.LoadInt64(&t.activeConnections))
}

// GetBytesTransferred 获取传输字节数
func (t *Transfer) GetBytesTransferred() int64 {
	return atomic.LoadInt64(&t.bytesTransferred)
}

// IsRunning 检查传输是否运行
func (t *Transfer) IsRunning() bool {
	t.mutex.RLock()
	defer t.mutex.RUnlock()
	return t.isRunning
}

// GetTransferInfo 获取转发信息
func (t *Transfer) GetTransferInfo() (string, string, string, int64, time.Duration) {
	t.mutex.RLock()
	defer t.mutex.RUnlock()

	var duration time.Duration
	if !t.startTime.IsZero() {
		duration = time.Since(t.startTime)
	}

	return t.localAddr, t.targetAddr, t.protocol, atomic.LoadInt64(&t.bytesTransferred), duration
}

// GetTransferStats 获取传输统计信息
func (t *Transfer) GetTransferStats() (int64, time.Duration, float64) {
	t.mutex.RLock()
	startTime := t.startTime
	t.mutex.RUnlock()

	bytesTransferred := atomic.LoadInt64(&t.bytesTransferred)

	var duration time.Duration
	if !startTime.IsZero() {
		duration = time.Since(startTime)
	}

	var speed float64
	if duration.Seconds() > 0 {
		speed = float64(bytesTransferred) / duration.Seconds()
	}

	return bytesTransferred, duration, speed
}
