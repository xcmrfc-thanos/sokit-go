package utils

import (
	"context"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// Statistics 网络数据统计器。
// 计数器全部为原子操作，可在收发热路径上直接调用；速率由后台采样协程按固定间隔计算，
// 因此多个页面同时轮询也不会互相干扰速率结果。
type Statistics struct {
	bytesSent       atomic.Int64
	bytesReceived   atomic.Int64
	packetsSent     atomic.Int64
	packetsReceived atomic.Int64

	totalConnections  atomic.Int64
	activeConnections atomic.Int64
	maxConnections    atomic.Int64

	startTime    atomic.Int64 // UnixNano
	lastActivity atomic.Int64 // UnixNano

	sendRate    atomic.Uint64 // float64 bits，字节/秒
	receiveRate atomic.Uint64

	sampleMu          sync.Mutex
	lastSampleTime    time.Time
	lastBytesSent     int64
	lastBytesReceived int64
}

// StatSnapshot 统计快照
type StatSnapshot struct {
	Timestamp     time.Time
	BytesSent     int64
	BytesReceived int64
	SendRate      float64 // 字节/秒
	ReceiveRate   float64 // 字节/秒
	ActiveConns   int64
}

// TotalStats 总体统计
type TotalStats struct {
	BytesSent         int64         `json:"bytes_sent"`
	BytesReceived     int64         `json:"bytes_received"`
	PacketsSent       int64         `json:"packets_sent"`
	PacketsReceived   int64         `json:"packets_received"`
	TotalConnections  int64         `json:"total_connections"`
	ActiveConnections int64         `json:"active_connections"`
	MaxConnections    int64         `json:"max_connections"`
	Uptime            time.Duration `json:"-"`
}

// NewStatistics 创建新的统计实例
func NewStatistics() *Statistics {
	s := &Statistics{}
	now := time.Now()
	s.startTime.Store(now.UnixNano())
	s.lastActivity.Store(now.UnixNano())
	s.lastSampleTime = now
	return s
}

// Run 按 interval 采样速率，直到 ctx 结束
func (s *Statistics) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Sample()
		}
	}
}

// Sample 计算自上次采样以来的收发速率
func (s *Statistics) Sample() {
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()

	now := time.Now()
	sent, recv := s.bytesSent.Load(), s.bytesReceived.Load()
	if d := now.Sub(s.lastSampleTime).Seconds(); d > 0 {
		s.sendRate.Store(math.Float64bits(float64(sent-s.lastBytesSent) / d))
		s.receiveRate.Store(math.Float64bits(float64(recv-s.lastBytesReceived) / d))
	}
	s.lastSampleTime, s.lastBytesSent, s.lastBytesReceived = now, sent, recv
}

func (s *Statistics) touch() { s.lastActivity.Store(time.Now().UnixNano()) }

// RecordSent 记录发送的数据
func (s *Statistics) RecordSent(bytes int64) {
	s.bytesSent.Add(bytes)
	s.packetsSent.Add(1)
	s.touch()
}

// RecordReceived 记录接收的数据
func (s *Statistics) RecordReceived(bytes int64) {
	s.bytesReceived.Add(bytes)
	s.packetsReceived.Add(1)
	s.touch()
}

// RecordConnection 记录新连接
func (s *Statistics) RecordConnection() {
	s.totalConnections.Add(1)
	active := s.activeConnections.Add(1)
	for {
		max := s.maxConnections.Load()
		if active <= max || s.maxConnections.CompareAndSwap(max, active) {
			break
		}
	}
	s.touch()
}

// RecordDisconnection 记录断开连接
func (s *Statistics) RecordDisconnection() {
	for {
		cur := s.activeConnections.Load()
		if cur <= 0 || s.activeConnections.CompareAndSwap(cur, cur-1) {
			break
		}
	}
	s.touch()
}

// GetCurrentStats 获取当前统计信息
func (s *Statistics) GetCurrentStats() StatSnapshot {
	return StatSnapshot{
		Timestamp:     time.Now(),
		BytesSent:     s.bytesSent.Load(),
		BytesReceived: s.bytesReceived.Load(),
		SendRate:      math.Float64frombits(s.sendRate.Load()),
		ReceiveRate:   math.Float64frombits(s.receiveRate.Load()),
		ActiveConns:   s.activeConnections.Load(),
	}
}

// GetTotals 获取总体统计信息
func (s *Statistics) GetTotals() TotalStats {
	return TotalStats{
		BytesSent:         s.bytesSent.Load(),
		BytesReceived:     s.bytesReceived.Load(),
		PacketsSent:       s.packetsSent.Load(),
		PacketsReceived:   s.packetsReceived.Load(),
		TotalConnections:  s.totalConnections.Load(),
		ActiveConnections: s.activeConnections.Load(),
		MaxConnections:    s.maxConnections.Load(),
		Uptime:            s.GetUptime(),
	}
}

// Reset 重置流量与累计连接统计。当前活动连接数反映真实状态，不清零。
func (s *Statistics) Reset() {
	s.sampleMu.Lock()
	defer s.sampleMu.Unlock()

	now := time.Now()
	s.bytesSent.Store(0)
	s.bytesReceived.Store(0)
	s.packetsSent.Store(0)
	s.packetsReceived.Store(0)
	s.totalConnections.Store(s.activeConnections.Load())
	s.maxConnections.Store(s.activeConnections.Load())
	s.sendRate.Store(0)
	s.receiveRate.Store(0)
	s.startTime.Store(now.UnixNano())
	s.lastActivity.Store(now.UnixNano())
	s.lastSampleTime, s.lastBytesSent, s.lastBytesReceived = now, 0, 0
}

// GetUptime 获取统计时长（自启动或上次重置）
func (s *Statistics) GetUptime() time.Duration {
	return time.Since(time.Unix(0, s.startTime.Load()))
}

// GetLastActivity 获取最后活动时间
func (s *Statistics) GetLastActivity() time.Time {
	return time.Unix(0, s.lastActivity.Load())
}

// FormatBytes 格式化字节数显示
func FormatBytes(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

// FormatRate 格式化传输速率显示
func FormatRate(bytesPerSecond float64) string {
	return FormatBytes(int64(bytesPerSecond)) + "/s"
}

// FormatDuration 格式化持续时间显示
func FormatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	if d < time.Hour {
		return fmt.Sprintf("%.1fm", d.Minutes())
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%.1fh", d.Hours())
	}
	return fmt.Sprintf("%.1fd", d.Hours()/24)
}
