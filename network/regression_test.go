package network

import (
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// withTimeout 在 d 内等待 fn 返回，否则判定为死锁/卡死
func withTimeout(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		fn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s 超过 %v 未返回（疑似死锁）", what, d)
	}
}

// waitFor 轮询直到 cond 为真
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待 %s 超时", what)
}

func freeTCPPort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

func freeUDPPort(t *testing.T) string {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return strconv.Itoa(c.LocalAddr().(*net.UDPAddr).Port)
}

func startTCPServerWithClient(t *testing.T, onData ...func(*Connection, []byte)) (*Server, net.Conn) {
	t.Helper()
	port := freeTCPPort(t)
	s := NewServer()
	if len(onData) > 0 {
		s.OnDataReceived = onData[0]
	}
	if err := s.Start(port, "tcp"); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "服务端登记连接", func() bool { return len(s.GetConnections()) == 1 })
	return s, c
}

func TestServerStopWithConnectedClient(t *testing.T) {
	s, c := startTCPServerWithClient(t)
	defer c.Close()
	withTimeout(t, 3*time.Second, "Server.Stop", func() { s.Stop() })
}

func TestServerKeepsIdleTCPConnection(t *testing.T) {
	var got atomic.Value
	s, c := startTCPServerWithClient(t, func(_ *Connection, data []byte) { got.Store(string(data)) })
	defer c.Close()
	defer withTimeout(t, 3*time.Second, "Server.Stop", func() { s.Stop() })

	time.Sleep(1500 * time.Millisecond) // 超过旧实现的 1s 读超时
	if n := len(s.GetConnections()); n != 1 {
		t.Fatalf("空闲 1.5s 后连接数 = %d，期望 1（空闲连接不应被断开）", n)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "服务端收到数据", func() bool { v, _ := got.Load().(string); return v == "ping" })
}

func TestManagerDeleteRunningServerWithClient(t *testing.T) {
	m := NewNetworkManager()
	port := freeTCPPort(t)
	inst, _ := m.CreateServer("s", port, "tcp")
	if err := m.StartServer(inst.ID); err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, 2*time.Second, "服务端登记连接", func() bool { return len(inst.Server.GetConnections()) == 1 })
	withTimeout(t, 3*time.Second, "DeleteServer", func() { _ = m.DeleteServer(inst.ID) })
}

func TestManagerDeleteRunningClient(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	m := NewNetworkManager()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	inst, _ := m.CreateClient("c", "127.0.0.1", port, "tcp")
	if err := m.StartClient(inst.ID); err != nil {
		t.Fatal(err)
	}
	withTimeout(t, 3*time.Second, "DeleteClient", func() { _ = m.DeleteClient(inst.ID) })
}

func TestManagerDeleteRunningTransfer(t *testing.T) {
	m := NewNetworkManager()
	inst, _ := m.CreateTransfer("t", "127.0.0.1", freeTCPPort(t), "127.0.0.1", freeTCPPort(t), "tcp")
	if err := m.StartTransfer(inst.ID); err != nil {
		t.Fatal(err)
	}
	withTimeout(t, 3*time.Second, "DeleteTransfer", func() { _ = m.DeleteTransfer(inst.ID) })
}

func TestClientDisconnectIsPrompt(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			time.Sleep(5 * time.Second)
		}
	}()
	cl := NewClient()
	if err := cl.Connect("127.0.0.1", strconv.Itoa(l.Addr().(*net.TCPAddr).Port), "tcp"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // 让接收协程进入 Read
	start := time.Now()
	withTimeout(t, 3*time.Second, "Client.Disconnect", func() { _ = cl.Disconnect() })
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("Disconnect 耗时 %v，期望立即返回", d)
	}
}

func TestClientRemoteCloseFiresDisconnected(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err == nil {
			time.Sleep(100 * time.Millisecond)
			c.Close()
		}
	}()
	cl := NewClient()
	var disconnected, errored atomic.Int32
	cl.OnDisconnected = func() { disconnected.Add(1) }
	cl.OnError = func(error) { errored.Add(1) }
	if err := cl.Connect("127.0.0.1", strconv.Itoa(l.Addr().(*net.TCPAddr).Port), "tcp"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, "OnDisconnected 回调", func() bool { return disconnected.Load() == 1 })
	if cl.IsConnected() {
		t.Fatal("对端关闭后 IsConnected 仍为 true")
	}
	if errored.Load() != 0 {
		t.Fatalf("对端正常关闭不应触发 OnError，实际触发 %d 次", errored.Load())
	}
}

func TestUDPTransferStopReleasesPort(t *testing.T) {
	tr := NewTransfer()
	localPort := freeUDPPort(t)
	targetPort := freeUDPPort(t)
	if err := tr.Start("127.0.0.1", localPort, "127.0.0.1", targetPort, "udp"); err != nil {
		t.Fatal(err)
	}
	withTimeout(t, 3*time.Second, "Transfer.Stop", func() { _ = tr.Stop() })
	if err := tr.Start("127.0.0.1", localPort, "127.0.0.1", targetPort, "udp"); err != nil {
		t.Fatalf("Stop 后在同一端口重新启动失败（端口未释放）: %v", err)
	}
	_ = tr.Stop()
}

func TestUDPTransferForwardsAndReplies(t *testing.T) {
	// 目标：回显服务器
	echo, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := echo.ReadFromUDP(buf)
			if err != nil {
				return
			}
			echo.WriteToUDP(buf[:n], addr)
		}
	}()

	tr := NewTransfer()
	localPort := freeUDPPort(t)
	targetPort := strconv.Itoa(echo.LocalAddr().(*net.UDPAddr).Port)
	if err := tr.Start("127.0.0.1", localPort, "127.0.0.1", targetPort, "udp"); err != nil {
		t.Fatal(err)
	}
	defer tr.Stop()

	c, err := net.Dial("udp", "127.0.0.1:"+localPort)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "hello" {
		t.Fatalf("经 UDP 转发回显失败: n=%d err=%v data=%q", n, err, buf[:n])
	}
	if got := tr.GetBytesTransferred(); got != 10 {
		t.Fatalf("BytesTransferred = %d，期望 10", got)
	}
}

func TestTCPTransferForwards(t *testing.T) {
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 2048)
				for {
					n, err := c.Read(buf)
					if err != nil {
						return
					}
					c.Write(buf[:n])
				}
			}(c)
		}
	}()

	tr := NewTransfer()
	var events atomic.Int64
	tr.OnDataTransferred = func(int64) { events.Add(1) }
	localPort := freeTCPPort(t)
	if err := tr.Start("127.0.0.1", localPort, "127.0.0.1", strconv.Itoa(echo.Addr().(*net.TCPAddr).Port), "tcp"); err != nil {
		t.Fatal(err)
	}
	defer withTimeout(t, 3*time.Second, "Transfer.Stop", func() { _ = tr.Stop() })

	c, err := net.Dial("tcp", "127.0.0.1:"+localPort)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "hello" {
		t.Fatalf("经 TCP 转发回显失败: n=%d err=%v data=%q", n, err, buf[:n])
	}
	waitFor(t, time.Second, "字节统计", func() bool { return tr.GetBytesTransferred() == 10 })
}
