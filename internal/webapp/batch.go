package webapp

import (
	"sync"
	"time"
)

// 数据推送批量参数：每个面板每个刷新周期最多推送 batchMaxItems 条 / batchMaxBytes 字节，
// 超出部分计入 dropped 由前端提示，保证高流量下 CPU、带宽和浏览器渲染开销有上限。
const (
	flushInterval = 200 * time.Millisecond
	batchMaxItems = 200
	batchMaxBytes = 64 * 1024

	// 每个面板保留的历史，用于页面刷新/重连后恢复显示
	historyMaxItems = 500
	historyMaxBytes = 1 << 20
)

// dataItem 一条收发记录。Data 序列化为 base64，二进制数据可无损传给前端，由前端按文本/HEX 显示。
type dataItem struct {
	Seq  uint64 `json:"seq"` // 全局递增序号：前端据此丢弃已经通过 get_state 历史收到的重复数据
	Time string `json:"t"`
	Dir  string `json:"dir"` // rx 收到 / tx 发出
	Conn string `json:"conn,omitempty"`
	Addr string `json:"addr,omitempty"`
	Data []byte `json:"b64"`
}

type dataBatch struct {
	Items   []dataItem `json:"items"`
	Dropped int        `json:"dropped"`
	bytes   int
}

// batcher 按消息类型（client_data / server_data）累积数据，由 flush 定时取出
type batcher struct {
	mu      sync.Mutex
	seq     uint64
	pending map[string]*dataBatch
	hist    map[string]*dataBatch
}

func newBatcher() *batcher {
	return &batcher{pending: make(map[string]*dataBatch), hist: make(map[string]*dataBatch)}
}

func nowStamp() string { return time.Now().Format("15:04:05.000") }

func (b *batcher) add(msgType string, item dataItem) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch := b.pending[msgType]
	if batch == nil {
		batch = &dataBatch{}
		b.pending[msgType] = batch
	}
	// 首条总是保留，避免单个大包永远发不出去
	if len(batch.Items) >= batchMaxItems || (len(batch.Items) > 0 && batch.bytes+len(item.Data) > batchMaxBytes) {
		batch.Dropped++
		return
	}
	if item.Time == "" {
		item.Time = nowStamp()
	}
	b.seq++
	item.Seq = b.seq
	batch.Items = append(batch.Items, item)
	batch.bytes += len(item.Data)

	h := b.hist[msgType]
	if h == nil {
		h = &dataBatch{}
		b.hist[msgType] = h
	}
	h.Items = append(h.Items, item)
	h.bytes += len(item.Data)
	// 攒到两倍上限再整体压缩，均摊每条 O(1)，避免每条数据都搬移整个切片
	if len(h.Items) > 2*historyMaxItems || h.bytes > 2*historyMaxBytes {
		h.Items = append([]dataItem(nil), tailWithin(h.Items)...)
		h.bytes = 0
		for _, it := range h.Items {
			h.bytes += len(it.Data)
		}
	}
}

// tailWithin 返回满足条数与字节上限的最近若干条（至少保留最后一条）
func tailWithin(items []dataItem) []dataItem {
	start, bytes := len(items), 0
	for start > 0 && len(items)-start < historyMaxItems {
		n := len(items[start-1].Data)
		if bytes+n > historyMaxBytes && start < len(items) {
			break
		}
		bytes += n
		start--
	}
	return items[start:]
}

// history 返回某面板最近的数据副本
func (b *batcher) history(msgType string) []dataItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	h := b.hist[msgType]
	if h == nil {
		return []dataItem{}
	}
	return append([]dataItem(nil), tailWithin(h.Items)...)
}

// clearHistory 清空某面板的历史
func (b *batcher) clearHistory(msgType string) {
	b.mu.Lock()
	delete(b.hist, msgType)
	b.mu.Unlock()
}

// take 取出并清空当前累积的数据
func (b *batcher) take() map[string]*dataBatch {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pending) == 0 {
		return nil
	}
	out := b.pending
	b.pending = make(map[string]*dataBatch, len(out))
	return out
}

// noticeLimiter 同一来源的提示每秒最多推送一条，其余合并计数，避免目标不可达时每个连接都刷屏
type noticeLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
	skip map[string]int
}

func newNoticeLimiter() *noticeLimiter {
	return &noticeLimiter{last: make(map[string]time.Time), skip: make(map[string]int)}
}

// allow 返回是否推送，以及此前被合并掉的条数
func (l *noticeLimiter) allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if now.Sub(l.last[key]) < time.Second {
		l.skip[key]++
		return false, 0
	}
	l.last[key] = now
	skipped := l.skip[key]
	delete(l.skip, key)
	return true, skipped
}
