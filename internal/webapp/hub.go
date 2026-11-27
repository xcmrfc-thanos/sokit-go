package webapp

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	writeWait      = 10 * time.Second
	pongWait       = 70 * time.Second
	pingPeriod     = 30 * time.Second
	maxMessageSize = 4 << 20 // 单条请求上限（发送大段数据时足够）
)

// inMessage 浏览器发来的请求。带 req_id 的请求会收到同 req_id 的 ack 应答。
type inMessage struct {
	Type  string          `json:"type"`
	ReqID int64           `json:"req_id,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// outMessage 推送给浏览器的消息
type outMessage struct {
	Type  string      `json:"type"`
	ReqID int64       `json:"req_id,omitempty"`
	OK    *bool       `json:"ok,omitempty"`
	Error string      `json:"error,omitempty"`
	Data  interface{} `json:"data,omitempty"`
}

// wsClient 一个浏览器连接。每个连接有独立的发送队列和写协程，慢连接不会拖慢其他连接。
type wsClient struct {
	conn *websocket.Conn
	send chan []byte
	done chan struct{}
	once sync.Once
}

func newWSClient(conn *websocket.Conn, queueSize int) *wsClient {
	return &wsClient{conn: conn, send: make(chan []byte, queueSize), done: make(chan struct{})}
}

func (c *wsClient) close() {
	c.once.Do(func() {
		close(c.done)
		c.conn.Close()
	})
}

// enqueue 非阻塞入队。队列满说明浏览器处理不过来：直接断开，前端会自动重连并通过 get_state 重新同步，
// 比静默丢掉某些状态消息导致界面与后端不一致更可靠。
func (c *wsClient) enqueue(msg []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- msg:
		return true
	default:
		c.close()
		return false
	}
}

func (c *wsClient) sendJSON(msg outMessage) bool {
	data, err := json.Marshal(msg)
	if err != nil {
		return false
	}
	return c.enqueue(data)
}

// writeLoop 唯一的写协程：发送队列中的消息并定期 ping，检测已失联的浏览器
func (c *wsClient) writeLoop() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.close()
	}()
	for {
		select {
		case <-c.done:
			return
		case msg := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		case <-ticker.C:
			if err := c.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				return
			}
		}
	}
}

// hub 管理所有浏览器连接
type hub struct {
	mu        sync.RWMutex
	clients   map[*wsClient]struct{}
	queueSize int
}

func newHub(queueSize int) *hub {
	if queueSize < 64 {
		queueSize = 64
	}
	return &hub{clients: make(map[*wsClient]struct{}), queueSize: queueSize}
}

func (h *hub) add(c *wsClient) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
	return len(h.clients)
}

func (h *hub) remove(c *wsClient) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
	c.close()
}

func (h *hub) count() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// broadcast 序列化一次，投递到所有连接的发送队列
func (h *hub) broadcast(msgType string, data interface{}) {
	if h.count() == 0 {
		return
	}
	payload, err := json.Marshal(outMessage{Type: msgType, Data: data})
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.enqueue(payload)
	}
}

func (h *hub) closeAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.clients {
		c.close()
	}
}
