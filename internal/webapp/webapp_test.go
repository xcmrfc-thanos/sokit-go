package webapp

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"sokit-go/utils"
)

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "sokit-webapp-test")
	utils.SetDataDir(dir)
	utils.ConfigureLogger(utils.LoggerOptions{Console: io.Discard})
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// browser 模拟一个浏览器：发请求、等 ack、收推送
type browser struct {
	t     *testing.T
	conn  *websocket.Conn
	mu    sync.Mutex
	acks  map[int64]outMsg
	pushs []outMsg
	next  int64
}

type outMsg struct {
	Type  string          `json:"type"`
	ReqID int64           `json:"req_id"`
	OK    *bool           `json:"ok"`
	Error string          `json:"error"`
	Data  json.RawMessage `json:"data"`
}

var (
	appOnce sync.Once
	theApp  *App
	srvURL  string
)

func sharedApp(t *testing.T) *App {
	appOnce.Do(func() {
		a, err := New(Options{Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		go a.runLoops()
		srv := httptest.NewServer(a.Handler())
		theApp, srvURL = a, srv.URL
	})
	return theApp
}

func dial(t *testing.T) *browser {
	sharedApp(t)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srvURL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{t: t, conn: conn, acks: map[int64]outMsg{}}
	go func() {
		for {
			var m outMsg
			if err := conn.ReadJSON(&m); err != nil {
				return
			}
			b.mu.Lock()
			if m.Type == "ack" {
				b.acks[m.ReqID] = m
			} else {
				b.pushs = append(b.pushs, m)
			}
			b.mu.Unlock()
		}
	}()
	t.Cleanup(func() { conn.Close() })
	return b
}

func (b *browser) call(typ string, data interface{}) outMsg {
	b.t.Helper()
	b.mu.Lock()
	b.next++
	id := b.next
	b.mu.Unlock()
	if err := b.conn.WriteJSON(map[string]interface{}{"type": typ, "req_id": id, "data": data}); err != nil {
		b.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		m, ok := b.acks[id]
		b.mu.Unlock()
		if ok {
			return m
		}
		time.Sleep(5 * time.Millisecond)
	}
	b.t.Fatalf("%s 未收到 ack", typ)
	return outMsg{}
}

func (b *browser) mustOK(typ string, data interface{}) json.RawMessage {
	b.t.Helper()
	m := b.call(typ, data)
	if m.OK == nil || !*m.OK {
		b.t.Fatalf("%s 失败: %s", typ, m.Error)
	}
	return m.Data
}

// waitPush 等待满足条件的推送
func (b *browser) waitPush(typ string, cond func(json.RawMessage) bool) json.RawMessage {
	b.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		for _, p := range b.pushs {
			if p.Type == typ && (cond == nil || cond(p.Data)) {
				b.mu.Unlock()
				return p.Data
			}
		}
		b.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	b.t.Fatalf("等待推送 %s 超时", typ)
	return nil
}

func freePort(t *testing.T, udp bool) string {
	if udp {
		c, _ := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		defer c.Close()
		_, p, _ := net.SplitHostPort(c.LocalAddr().String())
		return p
	}
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func TestIndexAndStaticCaching(t *testing.T) {
	a := sharedApp(t)
	resp, err := http.Get(srvURL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "app.js?v="+a.assetVer) {
		t.Fatal("页面应引用带版本号的静态资源")
	}
	resp, _ = http.Get(srvURL + "/static/js/app.js?v=" + a.assetVer)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("带版本号的资源应可长期缓存: %d %q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
	resp, _ = http.Get(srvURL + "/nope")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatalf("未知路径应返回 404，实际 %d", resp.StatusCode)
	}
}

func TestCrossOriginWebSocketRejected(t *testing.T) {
	sharedApp(t)
	h := http.Header{"Origin": []string{"http://evil.example"}}
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srvURL, "http")+"/ws", h)
	if err == nil {
		t.Fatal("跨站来源的 WebSocket 连接应被拒绝")
	}
	if resp != nil && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("期望 403，实际 %d", resp.StatusCode)
	}
}

func TestHostGuardBlocksDNSRebinding(t *testing.T) {
	sharedApp(t)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srvURL, "http://"))
	// 模拟 evil.test 被重新解析到 127.0.0.1：Host 与 Origin 都是攻击者域名
	h := http.Header{"Origin": []string{"http://evil.test:" + port}}
	d := websocket.Dialer{NetDial: func(network, addr string) (net.Conn, error) {
		return net.Dial(network, strings.TrimPrefix(srvURL, "http://"))
	}}
	_, resp, err := d.Dial("ws://evil.test:"+port+"/ws", h)
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("DNS 重绑定的请求应被拒绝: err=%v resp=%v", err, resp)
	}
	req, _ := http.NewRequest("GET", srvURL+"/", nil)
	req.Host = "evil.test:" + port
	r2, err := http.DefaultClient.Do(req)
	if err != nil || r2.StatusCode != http.StatusForbidden {
		t.Fatalf("页面同样应被拒绝: %v %v", err, r2)
	}
	r2.Body.Close()
	for _, host := range []string{"localhost:" + port, "127.0.0.1:" + port, "[::1]:" + port} {
		req, _ := http.NewRequest("GET", srvURL+"/", nil)
		req.Host = host
		r3, err := http.DefaultClient.Do(req)
		if err != nil || r3.StatusCode != 200 {
			t.Fatalf("%s 应允许访问: %v %v", host, err, r3)
		}
		r3.Body.Close()
	}
}

func TestStateAndValidation(t *testing.T) {
	b := dial(t)
	var st struct {
		Features map[string]bool `json:"features"`
		Client   struct {
			ID   string `json:"id"`
			Port string `json:"port"`
		} `json:"client"`
		Server struct {
			ID string `json:"id"`
		} `json:"server"`
	}
	json.Unmarshal(b.mustOK("get_state", nil), &st)
	if st.Client.ID != webClientID || st.Server.ID != webServerID || !st.Features["transfer"] {
		t.Fatalf("状态不符: %+v", st)
	}
	if m := b.call("client_connect", map[string]interface{}{"host": "127.0.0.1", "port": 70000}); m.OK == nil || *m.OK {
		t.Fatal("非法端口应被拒绝")
	}
	if m := b.call("no_such_type", nil); m.OK == nil || *m.OK || !strings.Contains(m.Error, "未知") {
		t.Fatalf("未知请求应报错: %+v", m)
	}
}

func TestServerTabUDPRoundTrip(t *testing.T) {
	b := dial(t)
	port := freePort(t, true)
	b.mustOK("server_start", map[string]interface{}{"port": port, "protocol": "udp"})
	defer b.call("server_stop", nil)

	peer, err := net.Dial("udp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.Write([]byte{0x01, 0xFF, 'h', 'i'})

	var connID string
	b.waitPush("server_data", func(raw json.RawMessage) bool {
		var batch struct {
			Items []dataItem `json:"items"`
		}
		json.Unmarshal(raw, &batch)
		for _, it := range batch.Items {
			if it.Dir == "rx" && string(it.Data) == "\x01\xffhi" {
				connID = it.Conn
				return true
			}
		}
		return false
	})
	b.waitPush("server_conn_open", nil)

	// 定向回发（HEX 模式）
	b.mustOK("server_send", map[string]interface{}{"message": "41 42", "mode": "hex", "target": connID})
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	n, err := peer.Read(buf)
	if err != nil || string(buf[:n]) != "AB" {
		t.Fatalf("UDP 对端应收到 AB: %v %q", err, buf[:n])
	}
	// 发出的数据也会回显到面板
	b.waitPush("server_data", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"dir":"tx"`) })

	var stats struct {
		Total utils.TotalStats `json:"total"`
	}
	json.Unmarshal(b.mustOK("get_statistics", nil), &stats)
	if stats.Total.BytesReceived < 4 || stats.Total.BytesSent < 2 {
		t.Fatalf("统计应计入收发流量: %+v", stats.Total)
	}
	if m := b.call("server_send", map[string]interface{}{"message": "zz", "mode": "hex"}); m.OK == nil || *m.OK {
		t.Fatal("非法 HEX 应报错")
	}
}

func TestClientTabTCP(t *testing.T) {
	b := dial(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.Write([]byte("welcome"))
		buf := make([]byte, 64)
		n, _ := c.Read(buf)
		got <- string(buf[:n])
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	b.mustOK("client_connect", map[string]interface{}{"host": "127.0.0.1", "port": port, "protocol": "tcp"})
	b.waitPush("client_status", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"status":"running"`) })
	b.waitPush("client_data", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"dir":"rx"`) })
	b.mustOK("client_send", map[string]interface{}{"message": "ping\r\n"})
	select {
	case s := <-got:
		if s != "ping\r\n" {
			t.Fatalf("服务器收到 %q", s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("服务器未收到数据")
	}
	b.waitPush("client_status", func(raw json.RawMessage) bool { return strings.Contains(string(raw), `"status":"stopped"`) })
}

func TestTransferCRUDPersists(t *testing.T) {
	a := sharedApp(t)
	b := dial(t)
	data := b.mustOK("transfer_create", map[string]interface{}{
		"local_host": "127.0.0.1", "local_port": freePort(t, false),
		"target_host": "127.0.0.1", "target_port": 9, "protocol": "tcp", "auto_start": true,
	})
	var created struct {
		ID, Name string
	}
	json.Unmarshal(data, &created)
	if created.ID == "" || !strings.Contains(created.Name, "→") {
		t.Fatalf("创建结果不符: %s", data)
	}
	b.waitPush("transfer_list", func(raw json.RawMessage) bool { return strings.Contains(string(raw), created.ID) })

	b.mustOK("transfer_start", map[string]string{"id": created.ID})
	if m := b.call("transfer_update", map[string]interface{}{"id": created.ID, "local_port": 1, "target_host": "x", "target_port": 2}); m.OK == nil || *m.OK {
		t.Fatal("运行中不应允许编辑")
	}
	b.mustOK("transfer_stop", map[string]string{"id": created.ID})
	newPort := freePort(t, false)
	b.mustOK("transfer_update", map[string]interface{}{"id": created.ID, "name": "改名", "local_host": "127.0.0.1",
		"local_port": newPort, "target_host": "127.0.0.1", "target_port": 10, "protocol": "tcp", "auto_start": false})

	id, _ := transferDBID(created.ID)
	rec, err := a.db.GetTransferRecordByID(id)
	if err != nil || rec.Name != "改名" || rec.LocalPort != newPort || rec.AutoStart {
		t.Fatalf("编辑未持久化: %+v %v", rec, err)
	}
	b.mustOK("transfer_delete", map[string]string{"id": created.ID})
	if _, err := a.db.GetTransferRecordByID(id); err == nil {
		t.Fatal("删除后数据库记录应被移除")
	}
}

func TestBatcherCaps(t *testing.T) {
	bt := newBatcher()
	for i := 0; i < batchMaxItems+5; i++ {
		bt.add("x", dataItem{Data: []byte("a")})
	}
	bt.add("y", dataItem{Data: make([]byte, batchMaxBytes+1)}) // 首条超限也保留
	bt.add("y", dataItem{Data: []byte("b")})
	got := bt.take()
	if len(got["x"].Items) != batchMaxItems || got["x"].Dropped != 5 {
		t.Fatalf("条数上限不符: %d / %d", len(got["x"].Items), got["x"].Dropped)
	}
	if len(got["y"].Items) != 1 || got["y"].Dropped != 1 {
		t.Fatalf("字节上限不符: %d / %d", len(got["y"].Items), got["y"].Dropped)
	}
	if bt.take() != nil {
		t.Fatal("取出后应为空")
	}
}

func TestHistoryCapsAndState(t *testing.T) {
	bt := newBatcher()
	for i := 0; i < historyMaxItems+50; i++ {
		bt.add("client_data", dataItem{Data: []byte{byte(i >> 8), byte(i)}})
		if i%150 == 0 {
			bt.take() // 推送批次不影响历史
		}
	}
	h := bt.history("client_data")
	last := historyMaxItems + 49
	if len(h) != historyMaxItems || h[len(h)-1].Data[0] != byte(last>>8) || h[len(h)-1].Data[1] != byte(last) {
		t.Fatalf("历史条数/顺序不符: %d", len(h))
	}
	bt.clearHistory("client_data")
	if len(bt.history("client_data")) != 0 {
		t.Fatal("清空后历史应为空")
	}
	big := newBatcher()
	for i := 0; i < 40; i++ {
		big.add("x", dataItem{Data: make([]byte, 60*1024)})
		big.take()
	}
	var total int
	for _, it := range big.history("x") {
		total += len(it.Data)
	}
	if total > historyMaxBytes {
		t.Fatalf("历史字节数应受限: %d", total)
	}
}

func TestTransferRateSampling(t *testing.T) {
	a := sharedApp(t)
	sink, _ := net.Listen("tcp", "127.0.0.1:0")
	defer sink.Close()
	go func() {
		for {
			c, err := sink.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c)
		}
	}()
	_, sp, _ := net.SplitHostPort(sink.Addr().String())
	lp := freePort(t, false)
	inst, err := a.manager.CreateTransfer("rate", "127.0.0.1", lp, "127.0.0.1", sp, "tcp")
	if err != nil {
		t.Fatal(err)
	}
	defer a.manager.DeleteTransfer(inst.ID)
	if err := a.manager.StartTransfer(inst.ID); err != nil {
		t.Fatal(err)
	}
	c, _ := net.Dial("tcp", "127.0.0.1:"+lp)
	defer c.Close()
	a.sampleTransferRates()
	c.Write(make([]byte, 256*1024))
	time.Sleep(200 * time.Millisecond)
	a.sampleTransferRates()
	for _, v := range a.transferViews() {
		if v.ID == inst.ID {
			if v.Rate <= 0 || v.BytesTransferred < 256*1024 {
				t.Fatalf("速率/流量不符: rate=%v bytes=%d", v.Rate, v.BytesTransferred)
			}
			return
		}
	}
	t.Fatal("列表中缺少该转发")
}

func TestPortsFeature(t *testing.T) {
	a := sharedApp(t)
	b := dial(t)
	if m := b.call("ports_list", nil); m.OK == nil || *m.OK || !strings.Contains(m.Error, "未启用") {
		t.Fatalf("默认关闭时应拒绝: %+v", m)
	}
	a.config.SetFeature("ports", true)
	defer a.config.SetFeature("ports", false)

	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())

	var list struct {
		Entries []struct {
			Port int  `json:"port"`
			PID  int  `json:"pid"`
			Self bool `json:"self"`
		} `json:"entries"`
	}
	json.Unmarshal(b.mustOK("ports_list", nil), &list)
	found := false
	for _, e := range list.Entries {
		if strconv.Itoa(e.Port) == p && e.Self && e.PID == os.Getpid() {
			found = true
		}
	}
	if !found {
		t.Fatalf("列表中应包含本进程的监听 %s", p)
	}
	var d struct {
		Entries []struct {
			KillCmd string `json:"kill_cmd"`
		} `json:"entries"`
		Commands []struct{ Cmd string } `json:"commands"`
	}
	json.Unmarshal(b.mustOK("ports_query", map[string]string{"port": p}), &d)
	if len(d.Entries) != 1 || d.Entries[0].KillCmd == "" || len(d.Commands) == 0 {
		t.Fatalf("详情不符: %+v", d)
	}
	if m := b.call("ports_kill", map[string]interface{}{"port": p, "pid": os.Getpid()}); m.OK == nil || *m.OK {
		t.Fatal("不应允许结束自身")
	}
	if m := b.call("ports_kill", map[string]interface{}{"port": p, "pid": 999999}); m.OK == nil || *m.OK || !strings.Contains(m.Error, "不再占用") {
		t.Fatalf("PID 与端口不匹配时应拒绝: %+v", m)
	}
	if m := b.call("ports_query", map[string]string{"port": "0"}); m.OK == nil || *m.OK {
		t.Fatal("非法端口应报错")
	}
}

func TestBatchSeqSharedWithHistory(t *testing.T) {
	bt := newBatcher()
	bt.add("client_data", dataItem{Data: []byte("a")})
	bt.add("client_data", dataItem{Data: []byte("b")})
	h := bt.history("client_data")
	p := bt.take()["client_data"].Items
	if len(h) != 2 || len(p) != 2 || h[0].Seq == 0 || h[1].Seq <= h[0].Seq || p[1].Seq != h[1].Seq {
		t.Fatalf("历史与推送应共享递增序号，前端据此去重: hist=%+v pending=%+v", h, p)
	}
}
