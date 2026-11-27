package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gorilla/websocket"

	"sokit-go/network"
	"sokit-go/utils"
)

// newTestApp 构造不依赖数据库/HTTP 的最小 WebApp，并模拟一个已连接的浏览器
func newTestApp() *WebApp {
	app := &WebApp{
		manager:     network.NewNetworkManager(),
		clients:     map[*websocket.Conn]*ClientInfo{nil: {}},
		broadcast:   make(chan []byte, 64),
		pendingData: make(map[string]*dataBatch),
		logger:      utils.GetLogger(),
	}
	app.setupManagerCallbacks()
	return app
}

type batchMsg struct {
	Type string `json:"type"`
	Data struct {
		InstanceID string     `json:"instance_id"`
		Items      []dataItem `json:"items"`
		Dropped    int        `json:"dropped"`
	} `json:"data"`
}

func drain(t *testing.T, app *WebApp) []batchMsg {
	t.Helper()
	var out []batchMsg
	for {
		select {
		case raw := <-app.broadcast:
			var m batchMsg
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatal(err)
			}
			out = append(out, m)
		default:
			return out
		}
	}
}

func TestDataEventsAreBatchedNotBroadcastPerPacket(t *testing.T) {
	app := newTestApp()
	srv := &network.ServerInstance{ID: "s1"}
	cli := &network.ClientInstance{ID: "c1"}
	tr := &network.TransferInstance{ID: "t1"}

	for i := 0; i < dataBatchMaxItems+50; i++ {
		app.manager.OnServerEvent(srv, "data_received", map[string]interface{}{"address": "1.2.3.4:5", "data": "hello"})
	}
	app.manager.OnClientEvent(cli, "data_received", "pong")
	for i := 0; i < 1000; i++ {
		app.manager.OnTransferEvent(tr, "data_transferred", int64(8192))
	}

	if got := drain(t, app); len(got) != 0 {
		t.Fatalf("数据事件不应逐包广播，实际广播了 %d 条", len(got))
	}

	app.flushData()
	byType := map[string]batchMsg{}
	for _, m := range drain(t, app) {
		byType[m.Type] = m
	}
	if len(byType) != 2 {
		t.Fatalf("期望 2 条批量消息（server/client 各一），实际 %v", byType)
	}
	s := byType["server_data_received"]
	if s.Data.InstanceID != "s1" || len(s.Data.Items) != dataBatchMaxItems || s.Data.Dropped != 50 {
		t.Fatalf("server 批量消息不符: id=%s items=%d dropped=%d", s.Data.InstanceID, len(s.Data.Items), s.Data.Dropped)
	}
	if it := s.Data.Items[0]; it.Address != "1.2.3.4:5" || it.Data != "hello" || it.Time == "" {
		t.Fatalf("条目内容不符: %+v", it)
	}
	c := byType["client_data_received"]
	if len(c.Data.Items) != 1 || c.Data.Items[0].Data != "pong" || c.Data.Dropped != 0 {
		t.Fatalf("client 批量消息不符: %+v", c.Data)
	}

	// 已清空，再次 flush 不应产生消息
	app.flushData()
	if got := drain(t, app); len(got) != 0 {
		t.Fatalf("空批次不应推送，实际 %d 条", len(got))
	}
}

func TestDataBatchByteCap(t *testing.T) {
	app := newTestApp()
	big := strings.Repeat("x", dataBatchMaxBytes+1000)
	app.queueData("client_data_received", "c1", "", big) // 首条超限也保留，避免单个大包永远发不出去
	app.queueData("client_data_received", "c1", "", "small")
	app.flushData()
	got := drain(t, app)
	if len(got) != 1 || len(got[0].Data.Items) != 1 || got[0].Data.Dropped != 1 {
		t.Fatalf("字节上限处理不符: %+v", got)
	}
}

func TestFlushSkipsWhenNoBrowser(t *testing.T) {
	app := newTestApp()
	app.clients = map[*websocket.Conn]*ClientInfo{}
	app.queueData("client_data_received", "c1", "", "x")
	app.flushData()
	if got := drain(t, app); len(got) != 0 {
		t.Fatalf("无浏览器连接时不应序列化推送，实际 %d 条", len(got))
	}
}
