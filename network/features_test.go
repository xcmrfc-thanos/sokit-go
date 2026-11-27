package network

import (
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUDPServerRepliesAndExpiresIdlePeers(t *testing.T) {
	s := NewServer()
	s.UDPIdleTimeout = 300 * time.Millisecond
	var gotFrom atomic.Value
	var disconnected atomic.Int32
	s.OnDataReceived = func(c *Connection, data []byte) { gotFrom.Store(c.ID) }
	s.OnClientDisconnected = func(*Connection) { disconnected.Add(1) }
	if err := s.StartOn("127.0.0.1", "0", "udp"); err != nil {
		t.Fatal(err)
	}
	defer s.Stop()

	c, err := net.Dial("udp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("hi"))
	waitFor(t, 2*time.Second, "UDP 收包", func() bool { v, _ := gotFrom.Load().(string); return v != "" })
	id := gotFrom.Load().(string)

	if err := s.SendToClient(id, []byte("reply")); err != nil {
		t.Fatalf("UDP 回发失败: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 64)
	n, err := c.Read(buf)
	if err != nil || string(buf[:n]) != "reply" {
		t.Fatalf("UDP 客户端未收到回复: %v %q", err, buf[:n])
	}
	if info := s.GetConnectionInfos(); len(info) != 1 || info[0].RxBytes != 2 || info[0].TxBytes != 5 {
		t.Fatalf("连接统计不符: %+v", info)
	}

	waitFor(t, 3*time.Second, "空闲 UDP 连接过期", func() bool { return len(s.GetConnections()) == 0 })
	if disconnected.Load() != 1 {
		t.Fatalf("过期应触发一次断开回调，实际 %d", disconnected.Load())
	}
}

func TestServerMaxClientsAndTargetedOps(t *testing.T) {
	s := NewServer()
	s.MaxClients = 2
	var notices atomic.Int32
	s.OnNotice = func(string) { notices.Add(1) }
	if err := s.StartOn("127.0.0.1", "0", "tcp"); err != nil {
		t.Fatal(err)
	}
	defer withTimeout(t, 3*time.Second, "Stop", func() { s.Stop() })
	addr := s.Addr().String()

	c1, _ := net.Dial("tcp", addr)
	defer c1.Close()
	c2, _ := net.Dial("tcp", addr)
	defer c2.Close()
	waitFor(t, 2*time.Second, "2 个连接", func() bool { return len(s.GetConnections()) == 2 })
	c3, _ := net.Dial("tcp", addr)
	defer c3.Close()
	_ = c3.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c3.Read(make([]byte, 1)); err == nil {
		t.Fatal("超过上限的连接应被关闭")
	}
	waitFor(t, 2*time.Second, "拒绝提示", func() bool { return notices.Load() == 1 })
	if len(s.GetConnections()) != 2 {
		t.Fatalf("上限处理不符: conns=%d", len(s.GetConnections()))
	}

	infos := s.GetConnectionInfos()
	first := infos[0].ID
	if err := s.SendToClient(first, []byte("only-you")); err != nil {
		t.Fatal(err)
	}
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 32)
	n, _ := c1.Read(buf)
	if string(buf[:n]) != "only-you" {
		t.Fatalf("定向发送应到达最早的连接，收到 %q", buf[:n])
	}
	if err := s.DisconnectClient(first); err != nil {
		t.Fatal(err)
	}
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c1.Read(buf); err != io.EOF {
		t.Fatalf("断开指定连接后对端应读到 EOF，实际 %v", err)
	}
	if sent, err := s.SendToAll([]byte("all")); sent != 1 || err != nil {
		t.Fatalf("SendToAll = %d, %v", sent, err)
	}
}

func startEcho(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				data, _ := io.ReadAll(c) // 读到客户端半关闭
				c.Write([]byte(strings.ToUpper(string(data))))
			}(c)
		}
	}()
	return l
}

func TestTCPTransferHalfClose(t *testing.T) {
	echo := startEcho(t)
	defer echo.Close()
	tr := NewTransfer()
	localPort := freeTCPPort(t)
	if err := tr.Start("127.0.0.1", localPort, "127.0.0.1", strconv.Itoa(echo.Addr().(*net.TCPAddr).Port), "tcp"); err != nil {
		t.Fatal(err)
	}
	defer tr.Stop()

	c, err := net.Dial("tcp", "127.0.0.1:"+localPort)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("request"))
	c.(*net.TCPConn).CloseWrite() // 发完请求后半关闭，等待响应（如 nc -N / HTTP/1.0）
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := io.ReadAll(c)
	if err != nil || string(resp) != "REQUEST" {
		t.Fatalf("半关闭后应仍能收到响应: %v %q", err, resp)
	}
}

func TestManagerTransferConnErrorKeepsRunning(t *testing.T) {
	m := NewNetworkManager()
	var mu sync.Mutex
	var events []string
	m.OnTransferEvent = func(_ *TransferInstance, ev string, _ interface{}) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	// 目标端口无人监听：每个连接都会拨号失败
	inst, _ := m.CreateTransfer("t", "127.0.0.1", freeTCPPort(t), "127.0.0.1", freeTCPPort(t), "tcp")
	if err := m.StartTransfer(inst.ID); err != nil {
		t.Fatal(err)
	}
	defer m.DeleteTransfer(inst.ID)
	c, err := net.Dial("tcp", "127.0.0.1:"+inst.LocalPort)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	waitFor(t, 5*time.Second, "conn_error 事件", func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			if e == "conn_error" {
				return true
			}
		}
		return false
	})
	snap, _ := m.GetTransfer(inst.ID)
	if snap.Status != StatusRunning {
		t.Fatalf("单连接失败不应改变转发状态，实际 %v", snap.Status)
	}
	mu.Lock()
	defer mu.Unlock()
	started := 0
	for _, e := range events {
		if e == "started" {
			started++
		}
	}
	if started != 1 {
		t.Fatalf("started 事件应只出现 1 次，实际 %d（%v）", started, events)
	}
}

func TestManagerClientUpdateAndStatusEvents(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c)
		}
	}()
	m := NewNetworkManager()
	var mu sync.Mutex
	var events []string
	m.OnClientEvent = func(_ *ClientInstance, ev string, _ interface{}) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	inst, _ := m.CreateClient("c", "127.0.0.1", "1", "tcp")
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	if err := m.UpdateClient(inst.ID, "127.0.0.1", port, "tcp"); err != nil {
		t.Fatal(err)
	}
	if err := m.StartClient(inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateClient(inst.ID, "127.0.0.1", "2", "tcp"); err == nil {
		t.Fatal("已连接时不应允许修改目标")
	}
	if snap, _ := m.GetClient(inst.ID); snap.LocalAddr == "" || snap.Status != StatusRunning {
		t.Fatalf("快照不符: %+v", snap)
	}
	if err := m.SendToClient(inst.ID, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := m.StopClient(inst.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := strings.Join(events, ",")
	mu.Unlock()
	if got != "created,updated,connected,disconnected" {
		t.Fatalf("事件序列不符: %s", got)
	}
}

func TestUDPTransferRestartDoesNotSpin(t *testing.T) {
	tr := NewTransfer()
	var errs atomic.Int32
	tr.OnConnError = func(error) { errs.Add(1) }
	local, target := freeUDPPort(t), freeUDPPort(t)
	for i := 0; i < 5; i++ { // 快速 Stop→Start：旧读协程必须退出，不能在已关闭的 socket 上空转
		if err := tr.Start("127.0.0.1", local, "127.0.0.1", target, "udp"); err != nil {
			t.Fatal(err)
		}
		tr.Stop()
	}
	if err := tr.Start("127.0.0.1", local, "127.0.0.1", target, "udp"); err != nil {
		t.Fatal(err)
	}
	defer tr.Stop()
	time.Sleep(300 * time.Millisecond)
	if n := errs.Load(); n != 0 {
		t.Fatalf("重启后不应持续报错，实际 %d 次", n)
	}
}

func TestUDPTransferOneWayTrafficKeepsPeer(t *testing.T) {
	sink, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer sink.Close()
	var got atomic.Int32
	go func() {
		buf := make([]byte, 64)
		for {
			if _, _, err := sink.ReadFromUDP(buf); err != nil {
				return
			}
			got.Add(1) // 只收不回，模拟 syslog 等单向流量
		}
	}()
	tr := NewTransfer()
	tr.IdleTimeout = 300 * time.Millisecond
	var opened, closed atomic.Int32
	tr.OnConnOpened = func() { opened.Add(1) }
	tr.OnConnClosed = func() { closed.Add(1) }
	local := freeUDPPort(t)
	if err := tr.Start("127.0.0.1", local, "127.0.0.1", strconv.Itoa(sink.LocalAddr().(*net.UDPAddr).Port), "udp"); err != nil {
		t.Fatal(err)
	}
	defer tr.Stop()
	c, _ := net.Dial("udp", "127.0.0.1:"+local)
	defer c.Close()
	for i := 0; i < 10; i++ { // 持续 1 秒，超过空闲超时的 3 倍
		c.Write([]byte("log"))
		time.Sleep(100 * time.Millisecond)
	}
	if opened.Load() != 1 || closed.Load() != 0 || tr.GetActiveConnections() != 1 {
		t.Fatalf("持续单向发送时对端不应被回收: opened=%d closed=%d active=%d", opened.Load(), closed.Load(), tr.GetActiveConnections())
	}
	waitFor(t, 2*time.Second, "停止发送后空闲回收", func() bool { return tr.GetActiveConnections() == 0 && closed.Load() == 1 })
	if got.Load() != 10 {
		t.Fatalf("目标应收到 10 个包，实际 %d", got.Load())
	}
}

func TestClientUpdateRejectedWhileConnecting(t *testing.T) {
	m := NewNetworkManager()
	// 10.255.255.1 通常不可达，拨号会挂起直到超时
	inst, _ := m.CreateClient("c", "10.255.255.1", "9", "tcp")
	done := make(chan error, 1)
	go func() { done <- m.StartClient(inst.ID) }()
	m.mutex.RLock()
	c := m.clients[inst.ID].Client
	m.mutex.RUnlock()
	deadline := time.Now().Add(2 * time.Second)
	for !c.IsConnecting() {
		select {
		case <-done:
			t.Skip("当前网络下拨号立即失败，无法观察连接中状态")
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("未进入连接中状态")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := m.UpdateClient(inst.ID, "127.0.0.1", "1", "tcp"); err == nil || !strings.Contains(err.Error(), "正在连接") {
		t.Fatalf("连接中应拒绝修改目标: %v", err)
	}
	if err := m.StartClient(inst.ID); err == nil || !strings.Contains(err.Error(), "正在连接") {
		t.Fatalf("连接中再次连接应提示正在连接: %v", err)
	}
	m.DeleteClient(inst.ID)
}
