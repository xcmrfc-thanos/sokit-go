package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"

	"sokit-go/network"
	"sokit-go/utils"
)

// ClientInfo 存储客户端连接信息
type ClientInfo struct {
	conn  *websocket.Conn
	mutex sync.Mutex
}

// WebApp Web应用程序结构
type WebApp struct {
	manager      *network.NetworkManager
	upgrader     websocket.Upgrader
	clients      map[*websocket.Conn]*ClientInfo
	broadcast    chan []byte
	clientsMutex sync.RWMutex
	ctx          context.Context
	cancel       context.CancelFunc
	// 收到的数据按实例批量合并，定时推送（替代旧的全局「每秒最多 1 条」限流，后者会静默丢数据）
	dataMu      sync.Mutex
	pendingData map[string]*dataBatch
	// 广播通道满时的丢弃计数，用于限频打日志
	droppedBroadcasts atomic.Int64
	lastDropLog       atomic.Int64
	// 工具组件
	dataFormat *utils.DataFormat
	statistics *utils.Statistics
	logger     *utils.Logger
	database   *utils.Database
}

// Config 配置数据模型（已废弃，使用新的配置管理器）
// type Config struct {
// 	ID       uint   `gorm:"primaryKey"`
// 	Section  string `gorm:"index"`
// 	Key      string `gorm:"index"`
// 	Value    string
// 	CreateAt time.Time
// 	UpdateAt time.Time
// }

// 数据推送批量参数：每个实例每个刷新周期最多推送 dataBatchMaxItems 条 / dataBatchMaxBytes 字节，
// 超出部分计入 dropped 由前端提示，保证高流量下 CPU、带宽和浏览器渲染开销有上限。
const (
	dataFlushInterval = 200 * time.Millisecond
	dataBatchMaxItems = 200
	dataBatchMaxBytes = 64 * 1024
)

// dataItem 一条收到的数据
type dataItem struct {
	Time    string `json:"time"`
	Address string `json:"address,omitempty"`
	Data    string `json:"data"`
}

// dataBatch 某个实例在一个刷新周期内累积的数据
type dataBatch struct {
	msgType    string
	instanceID string
	items      []dataItem
	bytes      int
	dropped    int
}

// WebSocketMessage WebSocket消息结构
type WebSocketMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

// NewWebApp 创建新的Web应用程序
func NewWebApp() *WebApp {
	ctx, cancel := context.WithCancel(context.Background())
	app := &WebApp{
		manager:     network.NewNetworkManager(),
		upgrader:    websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }},
		clients:     make(map[*websocket.Conn]*ClientInfo),
		broadcast:   make(chan []byte, 1024),
		ctx:         ctx,
		cancel:      cancel,
		pendingData: make(map[string]*dataBatch),
	}

	// 初始化组件
	app.initComponents()

	// 设置网络管理器回调
	app.setupManagerCallbacks()

	// 从数据库恢复转发列表，避免重启后「之前添加的转发服务消失」
	app.loadTransfersFromDB()

	return app
}

// loadTransfersFromDB 从数据库加载转发记录到内存，重启后列表不丢失
func (app *WebApp) loadTransfersFromDB() {
	records, err := app.database.GetTransferRecords()
	if err != nil {
		app.logger.Warn("加载转发配置失败: %v", err)
		return
	}
	if len(records) == 0 {
		return
	}
	for i := range records {
		r := &records[i]
		_, err := app.manager.CreateTransferWithID(
			fmt.Sprintf("transfer_%d", r.ID),
			r.Name, r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, r.Protocol,
		)
		if err != nil {
			app.logger.Warn("恢复转发记录失败 %s: %v", r.Name, err)
		}
	}
	app.logger.Info("已从数据库恢复 %d 个转发配置", len(records))
}

// initComponents 初始化组件
func (app *WebApp) initComponents() {
	// 初始化日志管理器
	app.logger = utils.GetLogger()
	app.logger.Info("应用程序启动")

	// 初始化数据库管理器
	app.database = utils.GetDatabase()

	// 初始化其他组件
	app.dataFormat = utils.GetDataFormatInstance()
	app.statistics = utils.NewStatistics()

	app.logger.Info("组件初始化完成")
}

// setupManagerCallbacks 设置网络管理器回调
func (app *WebApp) setupManagerCallbacks() {
	// 客户端事件回调
	app.manager.OnClientEvent = func(instance *network.ClientInstance, event string, data interface{}) {
		// 数据事件是逐包的热路径：只进批量队列，不再逐包序列化广播通用 client_event（前端也未消费）
		if event == "data_received" {
			payload, _ := data.(string)
			app.queueData("client_data_received", instance.ID, "", payload)
			return
		}

		app.broadcastMessage("client_event", map[string]interface{}{
			"instance_id":   instance.ID,
			"instance_name": instance.Name,
			"event":         event,
			"data":          data,
			"time":          time.Now().Format("2006-01-02 15:04:05"),
		})

		// 兼容旧的消息格式
		switch event {
		case "connected":
			app.broadcastMessage("client_connected", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "connected",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "disconnected":
			app.broadcastMessage("client_disconnected", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "disconnected",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "error":
			app.broadcastMessage("client_error", map[string]interface{}{
				"instance_id": instance.ID,
				"error":       data,
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		}
	}

	// 服务器事件回调
	app.manager.OnServerEvent = func(instance *network.ServerInstance, event string, data interface{}) {
		if event == "data_received" {
			if dataMap, ok := data.(map[string]interface{}); ok {
				address, _ := dataMap["address"].(string)
				payload, _ := dataMap["data"].(string)
				app.queueData("server_data_received", instance.ID, address, payload)
			}
			return
		}

		app.broadcastMessage("server_event", map[string]interface{}{
			"instance_id":   instance.ID,
			"instance_name": instance.Name,
			"event":         event,
			"data":          data,
			"time":          time.Now().Format("2006-01-02 15:04:05"),
		})

		// 兼容旧的消息格式
		switch event {
		case "started":
			app.broadcastMessage("server_started", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "started",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "stopped":
			app.broadcastMessage("server_stopped", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "stopped",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "client_connected":
			app.broadcastMessage("server_client_connected", map[string]interface{}{
				"instance_id": instance.ID,
				"address":     data,
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "client_disconnected":
			app.broadcastMessage("server_client_disconnected", map[string]interface{}{
				"instance_id": instance.ID,
				"address":     data,
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "error":
			app.broadcastMessage("server_error", map[string]interface{}{
				"instance_id": instance.ID,
				"error":       data,
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		}
	}

	// 转发事件回调
	app.manager.OnTransferEvent = func(instance *network.TransferInstance, event string, data interface{}) {
		// 每转发一个数据块触发一次，且在转发协程里同步执行：逐块广播会直接拖慢转发吞吐。
		// 连接数/字节数已由 runTransferListTicker 每 2s 推送，这里直接忽略。
		if event == "data_transferred" {
			return
		}

		app.broadcastMessage("transfer_event", map[string]interface{}{
			"instance_id":   instance.ID,
			"instance_name": instance.Name,
			"event":         event,
			"data":          data,
			"time":          time.Now().Format("2006-01-02 15:04:05"),
		})

		// 兼容旧的消息格式
		switch event {
		case "started":
			app.broadcastMessage("transfer_started", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "started",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "stopped":
			app.broadcastMessage("transfer_stopped", map[string]interface{}{
				"instance_id": instance.ID,
				"status":      "stopped",
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		case "error":
			app.broadcastMessage("transfer_error", map[string]interface{}{
				"instance_id": instance.ID,
				"error":       data,
				"time":        time.Now().Format("2006-01-02 15:04:05"),
			})
		}
	}
}

// queueData 把收到的数据放入对应实例的批量队列，由 runDataFlusher 定时推送
func (app *WebApp) queueData(msgType, instanceID, address, payload string) {
	key := msgType + "|" + instanceID

	app.dataMu.Lock()
	defer app.dataMu.Unlock()

	b := app.pendingData[key]
	if b == nil {
		b = &dataBatch{msgType: msgType, instanceID: instanceID}
		app.pendingData[key] = b
	}
	if len(b.items) >= dataBatchMaxItems || (len(b.items) > 0 && b.bytes+len(payload) > dataBatchMaxBytes) {
		b.dropped++
		return
	}
	b.items = append(b.items, dataItem{
		Time:    time.Now().Format("2006-01-02 15:04:05"),
		Address: address,
		Data:    payload,
	})
	b.bytes += len(payload)
}

// runDataFlusher 定期把累积的数据合并成每实例一条消息推送
func (app *WebApp) runDataFlusher() {
	ticker := time.NewTicker(dataFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-app.ctx.Done():
			return
		case <-ticker.C:
			app.flushData()
		}
	}
}

func (app *WebApp) flushData() {
	app.dataMu.Lock()
	if len(app.pendingData) == 0 {
		app.dataMu.Unlock()
		return
	}
	pending := app.pendingData
	app.pendingData = make(map[string]*dataBatch, len(pending))
	app.dataMu.Unlock()

	app.clientsMutex.RLock()
	n := len(app.clients)
	app.clientsMutex.RUnlock()
	if n == 0 {
		return // 没有浏览器在看，无需序列化
	}

	for _, b := range pending {
		app.broadcastMessage(b.msgType, map[string]interface{}{
			"instance_id": b.instanceID,
			"items":       b.items,
			"dropped":     b.dropped,
		})
	}
}

// broadcastMessage 广播消息到所有WebSocket客户端
func (app *WebApp) broadcastMessage(msgType string, data interface{}) {
	message := WebSocketMessage{
		Type: msgType,
		Data: data,
	}

	jsonData, err := json.Marshal(message)
	if err != nil {
		app.logger.Error("消息序列化失败: %v", err)
		return
	}

	select {
	case app.broadcast <- jsonData:
	default:
		// 通道满时不阻塞；日志限频（每 5s 最多一条），否则高流量下每丢一条就同步写一次磁盘，雪上加霜
		app.droppedBroadcasts.Add(1)
		now := time.Now().UnixNano()
		last := app.lastDropLog.Load()
		if now-last >= int64(5*time.Second) && app.lastDropLog.CompareAndSwap(last, now) {
			app.logger.Warn("广播通道已满，近 5 秒内丢弃 %d 条消息", app.droppedBroadcasts.Swap(0))
		}
	}
}

// isClosedOrTimeout 判断是否为连接已关闭或 I/O 超时（客户端断开、写超时等，属常见情况）
func isClosedOrTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, net.ErrClosed) {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "use of closed network connection") ||
		strings.Contains(s, "i/o timeout") ||
		strings.Contains(s, "connection reset by peer")
}

// handleWebSocket 处理WebSocket连接
func (app *WebApp) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := app.upgrader.Upgrade(w, r, nil)
	if err != nil {
		app.logger.Error("WebSocket升级失败: %v", err)
		return
	}
	defer conn.Close()

	// 创建客户端信息
	clientInfo := &ClientInfo{
		conn: conn,
	}

	app.clientsMutex.Lock()
	app.clients[conn] = clientInfo
	total := len(app.clients)
	app.clientsMutex.Unlock()

	app.logger.Info("新的WebSocket客户端连接，总连接数: %d", total)

	for {
		var msg WebSocketMessage
		err := conn.ReadJSON(&msg)
		if err != nil {
			if websocket.IsCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure, websocket.CloseNoStatusReceived) {
				app.logger.Info("WebSocket客户端正常断开连接")
			} else if isClosedOrTimeout(err) {
				app.logger.Info("WebSocket客户端断开连接: %v", err)
			} else {
				app.logger.Error("WebSocket读取错误: %v", err)
			}
			app.clientsMutex.Lock()
			delete(app.clients, conn)
			app.clientsMutex.Unlock()
			break
		}

		app.handleWebSocketMessage(conn, &msg)
	}
}

// safeWriteJSON 安全地向WebSocket写入JSON数据
func (app *WebApp) safeWriteJSON(conn *websocket.Conn, msg WebSocketMessage) error {
	app.clientsMutex.RLock()
	clientInfo, exists := app.clients[conn]
	app.clientsMutex.RUnlock()

	if !exists {
		return nil // 连接已关闭
	}

	clientInfo.mutex.Lock()
	defer clientInfo.mutex.Unlock()

	return conn.WriteJSON(msg)
}

// getMsgData 安全获取 msg.Data 的 map，避免异常报文导致 panic
func getMsgData(msg *WebSocketMessage) (map[string]interface{}, bool) {
	if msg == nil || msg.Data == nil {
		return nil, false
	}
	m, ok := msg.Data.(map[string]interface{})
	return m, ok
}

// getStr 从 map 中安全取 string
func getStr(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// getStrOrSprint 取 string 或数字转 string（JSON 中数字为 float64）
func getStrOrSprint(m map[string]interface{}, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return fmt.Sprint(m[key])
}

// handleWebSocketMessage 处理WebSocket消息
func (app *WebApp) handleWebSocketMessage(conn *websocket.Conn, msg *WebSocketMessage) {
	if msg == nil {
		return
	}
	switch msg.Type {
	// === 客户端管理 ===
	case "create_client":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		instance, err := app.manager.CreateClient(
			getStr(data, "name"),
			getStr(data, "host"),
			getStr(data, "port"),
			getStr(data, "protocol"),
		)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "client_created", Data: map[string]interface{}{
				"instance": instance,
			}})
		}

	case "start_client":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.StartClient(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "stop_client":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.StopClient(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "delete_client":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.DeleteClient(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "send_to_client":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.SendToClient(getStr(data, "id"), getStr(data, "message"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "list_clients":
		clients := app.manager.ListClients()
		app.safeWriteJSON(conn, WebSocketMessage{Type: "clients_list", Data: map[string]interface{}{
			"clients": clients,
		}})

	// === 兼容旧的单实例API ===
	case "client_connect":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		// 查找第一个客户端实例或创建新的
		clients := app.manager.ListClients()
		var clientID string
		if len(clients) > 0 {
			clientID = clients[0].ID
		} else {
			instance, err := app.manager.CreateClient("默认客户端",
				getStr(data, "host"), getStr(data, "port"), getStr(data, "protocol"))
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
				return
			}
			clientID = instance.ID
		}
		err := app.manager.StartClient(clientID)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "client_disconnect":
		clients := app.manager.ListClients()
		if len(clients) > 0 {
			app.manager.StopClient(clients[0].ID)
		}

	case "client_send":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		clients := app.manager.ListClients()
		if len(clients) > 0 {
			err := app.manager.SendToClient(clients[0].ID, getStr(data, "message"))
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
			}
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "没有可用的客户端实例"}})
		}

	// === 服务器管理 ===
	case "create_server":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		instance, err := app.manager.CreateServer(
			getStr(data, "name"),
			getStr(data, "port"),
			getStr(data, "protocol"),
		)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "server_created", Data: map[string]interface{}{
				"instance": instance,
			}})
		}

	case "start_server":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.StartServer(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "stop_server":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.StopServer(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "delete_server":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.DeleteServer(getStr(data, "id"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "send_to_server":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		err := app.manager.SendToServer(getStr(data, "id"), getStr(data, "message"))
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "list_servers":
		servers := app.manager.ListServers()
		app.safeWriteJSON(conn, WebSocketMessage{Type: "servers_list", Data: map[string]interface{}{
			"servers": servers,
		}})

	// === 兼容旧的单实例API ===
	case "server_start":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		port := getStr(data, "port")
		protocol := getStr(data, "protocol")

		app.logger.Info("收到服务器启动请求，端口: %s, 协议: %s", port, protocol)

		// 查找第一个服务器实例或创建新的
		servers := app.manager.ListServers()
		var serverID string
		if len(servers) > 0 {
			serverID = servers[0].ID
		} else {
			instance, err := app.manager.CreateServer("默认服务器", port, protocol)
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
				return
			}
			serverID = instance.ID
		}
		err := app.manager.StartServer(serverID)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		}

	case "server_stop":
		servers := app.manager.ListServers()
		if len(servers) > 0 {
			app.manager.StopServer(servers[0].ID)
		}

	case "server_send":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		servers := app.manager.ListServers()
		if len(servers) > 0 {
			err := app.manager.SendToServer(servers[0].ID, getStr(data, "message"))
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
			}
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "没有可用的服务器实例"}})
		}

	// === 转发管理 ===
	case "transfer_list":
		transfers := app.manager.ListTransfers()
		app.logger.Info("发送转发列表，共 %d 个转发", len(transfers))
		app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
			"transfers": transfers,
		}})

	// === 新的多实例转发管理 ===
	case "transfer_create":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_create_failed", Data: map[string]interface{}{"error": "无效的数据格式"}})
			return
		}

		name := getStr(data, "name")
		localHost := getStr(data, "local_host")
		localPort := getStrOrSprint(data, "local_port")
		targetHost := getStr(data, "target_host")
		targetPort := getStrOrSprint(data, "target_port")
		protocol := getStr(data, "protocol")

		if name == "" || localHost == "" || localPort == "" || targetHost == "" || targetPort == "" || protocol == "" || localPort == "<nil>" || targetPort == "<nil>" {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_create_failed", Data: map[string]interface{}{"error": "缺少必需的参数（名称、本地/目标地址与端口、协议）"}})
			return
		}

		// 先持久化到数据库，再创建内存实例（ID 与 DB 一致，重启可恢复）
		record := &utils.TransferRecord{
			Name: name, LocalHost: localHost, LocalPort: localPort,
			TargetHost: targetHost, TargetPort: targetPort, Protocol: protocol,
		}
		if err := app.database.SaveTransferRecord(record); err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_create_failed", Data: map[string]interface{}{"error": "保存配置失败: " + err.Error()}})
		} else {
			instance, err := app.manager.CreateTransferWithID(
				fmt.Sprintf("transfer_%d", record.ID),
				record.Name, record.LocalHost, record.LocalPort, record.TargetHost, record.TargetPort, record.Protocol,
			)
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_create_failed", Data: map[string]interface{}{"error": err.Error()}})
			} else {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_created", Data: map[string]interface{}{"name": instance.Name}})
				transfers := app.manager.ListTransfers()
				app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
					"transfers": transfers,
				}})
			}
		}

	case "transfer_start":
		if msg.Data != nil {
			if data, ok := msg.Data.(map[string]interface{}); ok {
				if id, exists := data["id"]; exists {
					// 新的多实例方式
					if idStr, ok := id.(string); ok {
						err := app.manager.StartTransfer(idStr)
						if err != nil {
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_error", Data: map[string]interface{}{"error": err.Error()}})
						} else {
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_started", Data: map[string]interface{}{"name": "转发"}})
							// 自动发送更新的转发列表
							transfers := app.manager.ListTransfers()
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
								"transfers": transfers,
							}})
						}
						return
					}
				}
			}
		}
		// 兼容旧的单实例API
		data, _ := msg.Data.(map[string]interface{})
		if data == nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		transfers := app.manager.ListTransfers()
		var transferID string
		if len(transfers) > 0 {
			transferID = transfers[0].ID
		} else {
			localHost, _ := data["local_host"].(string)
			localPort, _ := data["local_port"].(string)
			targetHost, _ := data["target_host"].(string)
			targetPort, _ := data["target_port"].(string)
			protocol, _ := data["protocol"].(string)
			if localHost == "" || localPort == "" || targetHost == "" || targetPort == "" || protocol == "" {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "缺少转发参数"}})
				return
			}
			record := &utils.TransferRecord{
				Name: "默认转发", LocalHost: localHost, LocalPort: localPort,
				TargetHost: targetHost, TargetPort: targetPort, Protocol: protocol,
			}
			if err := app.database.SaveTransferRecord(record); err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "保存配置失败: " + err.Error()}})
				return
			}
			instance, err := app.manager.CreateTransferWithID(
				fmt.Sprintf("transfer_%d", record.ID),
				record.Name, record.LocalHost, record.LocalPort, record.TargetHost, record.TargetPort, record.Protocol,
			)
			if err != nil {
				app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
				return
			}
			transferID = instance.ID
		}
		err := app.manager.StartTransfer(transferID)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		} else {
			// 自动发送更新的转发列表
			transfers := app.manager.ListTransfers()
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
				"transfers": transfers,
			}})
		}

	case "transfer_stop":
		if msg.Data != nil {
			if data, ok := msg.Data.(map[string]interface{}); ok {
				if id, exists := data["id"]; exists {
					// 新的多实例方式
					if idStr, ok := id.(string); ok {
						err := app.manager.StopTransfer(idStr)
						if err != nil {
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_error", Data: map[string]interface{}{"error": err.Error()}})
						} else {
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_stopped", Data: map[string]interface{}{"name": "转发"}})
							// 自动发送更新的转发列表
							transfers := app.manager.ListTransfers()
							app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
								"transfers": transfers,
							}})
						}
						return
					}
				}
			}
		}
		// 兼容旧的单实例API
		transfers := app.manager.ListTransfers()
		if len(transfers) > 0 {
			app.manager.StopTransfer(transfers[0].ID)
			// 自动发送更新的转发列表
			updatedTransfers := app.manager.ListTransfers()
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
				"transfers": updatedTransfers,
			}})
		}

	case "transfer_delete":
		data, ok := msg.Data.(map[string]interface{})
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_error", Data: map[string]interface{}{"error": "无效的数据格式"}})
			return
		}

		idStr, ok := data["id"].(string)
		if !ok || idStr == "" {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_error", Data: map[string]interface{}{"error": "无效的ID"}})
			return
		}

		// 从 DB 删除记录（ID 格式为 transfer_123）
		if strings.HasPrefix(idStr, "transfer_") {
			if n, e := strconv.ParseUint(strings.TrimPrefix(idStr, "transfer_"), 10, 64); e == nil {
				_ = app.database.DeleteTransferRecord(uint(n))
			}
		}
		err := app.manager.DeleteTransfer(idStr)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_error", Data: map[string]interface{}{"error": err.Error()}})
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_deleted", Data: map[string]interface{}{"id": idStr}})
			transfers := app.manager.ListTransfers()
			app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
				"transfers": transfers,
			}})
		}

	case "transfer_stop_all":
		transfers := app.manager.ListTransfers()
		for _, transfer := range transfers {
			if transfer.Status == network.StatusRunning {
				app.manager.StopTransfer(transfer.ID)
			}
		}
		app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_all_stopped", Data: map[string]interface{}{}})
		// 自动发送更新的转发列表
		updatedTransfers := app.manager.ListTransfers()
		app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
			"transfers": updatedTransfers,
		}})

	// === 管理器统计 ===
	case "get_manager_stats":
		stats := app.manager.GetStats()
		app.safeWriteJSON(conn, WebSocketMessage{Type: "manager_stats", Data: stats})

	case "get_local_ips":
		ips := utils.GetLocalIPv4Addresses()
		app.safeWriteJSON(conn, WebSocketMessage{
			Type: "local_ips",
			Data: map[string]interface{}{
				"ips": ips,
			},
		})

	case "get_config":
		config := utils.GetConfig()
		app.safeWriteJSON(conn, WebSocketMessage{
			Type: "config",
			Data: map[string]interface{}{
				"enabled_features":   config.GetEnabledFeatures(),
				"transfer_config":    config.GetTransferConfig(),
				"server_config":      config.GetServerConfig(),
				"performance_config": config.GetPerformanceConfig(),
			},
		})
		// 同时发送转发列表
		transfers := app.manager.ListTransfers()
		app.safeWriteJSON(conn, WebSocketMessage{Type: "transfer_list", Data: map[string]interface{}{
			"transfers": transfers,
		}})

	case "convert_ascii_to_hex":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		input := getStr(data, "input")
		result, err := app.dataFormat.ASCII2Hex(input)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{
				Type: "convert_result",
				Data: map[string]interface{}{
					"result": result,
					"type":   "ascii_to_hex",
				},
			})
		}

	case "convert_hex_to_ascii":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		input := getStr(data, "input")
		result, err := app.dataFormat.Hex2ASCII(input)
		if err != nil {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": err.Error()}})
		} else {
			app.safeWriteJSON(conn, WebSocketMessage{
				Type: "convert_result",
				Data: map[string]interface{}{
					"result": result,
					"type":   "hex_to_ascii",
				},
			})
		}

	case "get_statistics":
		stats := app.statistics.GetCurrentStats()
		totalSent, totalReceived, packetsSent, packetsReceived,
			totalConns, activeConns, maxConns, uptime := app.statistics.GetTotalStats()

		app.safeWriteJSON(conn, WebSocketMessage{
			Type: "statistics",
			Data: map[string]interface{}{
				"current": map[string]interface{}{
					"bytes_sent":     stats.BytesSent,
					"bytes_received": stats.BytesReceived,
					"send_rate":      stats.SendRate,
					"receive_rate":   stats.ReceiveRate,
					"active_conns":   stats.ActiveConns,
				},
				"total": map[string]interface{}{
					"bytes_sent":         totalSent,
					"bytes_received":     totalReceived,
					"packets_sent":       packetsSent,
					"packets_received":   packetsReceived,
					"total_connections":  totalConns,
					"active_connections": activeConns,
					"max_connections":    maxConns,
					"uptime":             uptime.Seconds(),
				},
			},
		})

	case "reset_statistics":
		app.statistics.Reset()
		app.safeWriteJSON(conn, WebSocketMessage{
			Type: "statistics_reset",
			Data: map[string]interface{}{
				"message": "统计信息已重置",
			},
		})

	case "set_config":
		data, ok := getMsgData(msg)
		if !ok {
			app.safeWriteJSON(conn, WebSocketMessage{Type: "error", Data: map[string]interface{}{"message": "无效的请求数据"}})
			return
		}
		app.setConfig(getStr(data, "section"), getStr(data, "key"), getStr(data, "value"))
	}
}

// getConfig 获取配置（已废弃，使用新的配置管理器）
func (app *WebApp) getConfig(section, key, defaultValue string) string {
	app.logger.Warn("使用了废弃的getConfig函数")
	return defaultValue
}

// setConfig 设置配置（已废弃，使用新的配置管理器）
func (app *WebApp) setConfig(section, key, value string) {
	app.logger.Warn("使用了废弃的setConfig函数")
}

// indexHandler 处理首页
func (app *WebApp) indexHandler(w http.ResponseWriter, r *http.Request) {
	tmpl := template.Must(template.ParseFiles("web/templates/index.html"))
	tmpl.Execute(w, nil)
}

// setupRoutes 设置路由
func (app *WebApp) setupRoutes() *mux.Router {
	r := mux.NewRouter()

	// 静态文件
	r.PathPrefix("/static/").Handler(http.StripPrefix("/static/", http.FileServer(http.Dir("web/static/"))))

	// WebSocket
	r.HandleFunc("/ws", app.handleWebSocket)

	// 首页
	r.HandleFunc("/", app.indexHandler)

	return r
}

// handleBroadcast 处理广播消息（单 goroutine 顺序写，避免每消息每客户端起 goroutine）
func (app *WebApp) handleBroadcast() {
	const writeTimeout = 3 * time.Second
	for {
		message := <-app.broadcast
		app.clientsMutex.RLock()
		snapshot := make([]struct {
			conn *websocket.Conn
			info *ClientInfo
		}, 0, len(app.clients))
		for conn, info := range app.clients {
			snapshot = append(snapshot, struct {
				conn *websocket.Conn
				info *ClientInfo
			}{conn, info})
		}
		app.clientsMutex.RUnlock()

		var toRemove []*websocket.Conn
		for i := range snapshot {
			snapshot[i].info.mutex.Lock()
			deadline := time.Now().Add(writeTimeout)
			_ = snapshot[i].conn.SetWriteDeadline(deadline)
			err := snapshot[i].conn.WriteMessage(websocket.TextMessage, message)
			snapshot[i].info.mutex.Unlock()
			if err != nil {
				if isClosedOrTimeout(err) {
					app.logger.Info("WebSocket写入失败(连接已关闭或超时): %v", err)
				} else {
					app.logger.Error("WebSocket写入失败: %v", err)
				}
				_ = snapshot[i].conn.Close()
				toRemove = append(toRemove, snapshot[i].conn)
			}
		}
		if len(toRemove) > 0 {
			app.clientsMutex.Lock()
			for _, conn := range toRemove {
				delete(app.clients, conn)
			}
			app.clientsMutex.Unlock()
		}
	}
}

// runTransferListTicker 定期向所有客户端推送转发列表（连接数、传输字节等实时更新）
func (app *WebApp) runTransferListTicker() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-app.ctx.Done():
			return
		case <-ticker.C:
			app.clientsMutex.RLock()
			n := len(app.clients)
			app.clientsMutex.RUnlock()
			if n == 0 {
				continue
			}
			transfers := app.manager.ListTransfers()
			if len(transfers) == 0 {
				continue
			}
			app.broadcastMessage("transfer_list", map[string]interface{}{
				"transfers": transfers,
			})
		}
	}
}

// run 运行Web服务器
func (app *WebApp) run() {
	go app.handleBroadcast()
	go app.runTransferListTicker()
	go app.runDataFlusher()
	r := app.setupRoutes()

	config := utils.GetConfig()
	serverConfig := config.GetServerConfig()
	port := fmt.Sprintf(":%d", serverConfig.DefaultPort)

	server := &http.Server{
		Addr:    port,
		Handler: r,
	}

	// 启动服务器
	go func() {
		app.logger.Info("Web服务器启动在 http://localhost%s", port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			app.logger.Error("Web服务器启动失败: %v", err)
		}
	}()

	// 等待中断信号
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	<-sigChan
	app.logger.Info("收到关闭信号，正在优雅关闭...")

	// 优雅关闭
	app.shutdown(server)
}

// shutdown 优雅关闭应用程序
func (app *WebApp) shutdown(server *http.Server) {
	app.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		app.logger.Error("服务器关闭失败: %v", err)
	}

	// 停止所有转发（在持锁下取运行中 ID，避免无锁读 Status 的 data race）
	for _, id := range app.manager.GetRunningTransferIDs() {
		app.logger.Info("停止转发: %s", id)
		_ = app.manager.StopTransfer(id)
	}

	// 停止所有服务器
	for _, id := range app.manager.GetRunningServerIDs() {
		app.logger.Info("停止服务器: %s", id)
		_ = app.manager.StopServer(id)
	}

	// 停止所有客户端
	for _, id := range app.manager.GetRunningClientIDs() {
		app.logger.Info("停止客户端: %s", id)
		_ = app.manager.StopClient(id)
	}

	// 关闭数据库连接
	if err := app.database.Close(); err != nil {
		app.logger.Error("数据库关闭失败: %v", err)
	}

	// 关闭日志文件
	app.logger.Close()

	app.logger.Info("应用程序已优雅关闭")
}

func main() {
	app := NewWebApp()
	app.run()
}
