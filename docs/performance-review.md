# Sokit-Go 性能与并发审查报告

## 一、已发现的问题概览

| 严重程度 | 问题 | 位置 | 影响 |
|---------|------|------|------|
| 高 | Instance 状态并发读写（data race） | network/manager.go | 与 ListClients/GetClient 等并发时可能崩溃或状态错乱 |
| 高 | 转发连接数限制失效 | network/transfer.go | currentConnections 在 handleConnection 才 +1，接受阶段可能超限 |
| 中 | Transfer.isRunning 无锁读取 | network/transfer.go | acceptConnections 与 Stop() 并发读写的竞态 |
| 中 | WebSocket 广播每消息每客户端起 goroutine | main.go handleBroadcast | 客户端多时 goroutine 爆炸、调度压力大 |
| 中 | handleWebSocketMessage 类型断言未校验 | main.go | 错误报文会导致 panic |
| 低 | 数据广播全局频率限制 | main.go broadcastDataMessage | 多实例时共用一个“每秒 1 次”，可能丢更新 |
| 低 | Server.receiveTCPData 读 conn.IsActive 无锁 | network/server.go | 与 Connection.Close 并发时有竞态 |

---

## 二、详细说明与修复建议

### 1. NetworkManager：Instance 状态 data race（高）

**现象**：`StartClient`/`StopClient`、回调（如 `OnConnected`）等会写 `instance.Status`、`instance.Error`、`instance.UpdatedAt`，而 `ListClients`/`GetClient`/`GetStats` 在仅持 RLock 时读这些字段，存在并发读写。

**修复**：所有对 instance 状态/错误/时间的写操作均在持有 `m.mutex` 的情况下进行（包括在回调里更新状态时加锁）；读操作已用 RLock，保持不变。

### 2. Transfer：连接数限制失效（高）

**现象**：`acceptConnections` 中用 `atomic.LoadInt64(&t.currentConnections) >= t.maxConnections` 判断，但 `currentConnections` 只在 `handleConnection` 开头 +1，接受连接时尚未增加，导致限制形同虚设。

**修复**：在 `Accept()` 成功后、启动 `handleConnection` 前执行 `atomic.AddInt64(&t.currentConnections, 1)`；若增加后超过 `maxConnections`，则立刻 `AddInt64(..., -1)` 并关闭连接、continue。`handleConnection` 的 defer 中保持对 `currentConnections` 的 -1。

### 3. Transfer：isRunning 竞态（中）

**现象**：`acceptConnections` 循环中直接读 `t.isRunning`，`Stop()` 在持 `t.mutex` 下写 `t.isRunning`，存在 data race。

**修复**：在 `acceptConnections` 中凡读取 `isRunning` 处改为先 `t.mutex.RLock()`，读后 `RUnlock()`；或改为用 atomic 保存运行状态（需调整类型）。

### 4. WebSocket 广播 goroutine 扩展性（中）

**现象**：`handleBroadcast` 每收到一条消息就对当前所有客户端起一个 goroutine 写回，客户端多且广播频繁时 goroutine 数量会很大。

**建议**：  
- 短期：保持现状，在文档中说明适用“中小规模并发”。  
- 中期：可改为“在 handleBroadcast 中复制一份连接列表后，在单 goroutine 内顺序写（或按批写）”，并对每次写设置短超时，避免单连接拖死整条广播。  
- 长期：可为每个连接维护一个带缓冲的写 channel，由专属 writer goroutine 消费，广播只往 channel 投递，以限制并发度。

### 5. handleWebSocketMessage 类型断言（中）

**现象**：大量 `msg.Data.(map[string]interface{})` 未做 ok 判断，前端或异常客户端发错类型会直接 panic。

**建议**：对所有 `msg.Data` 的断言使用 `data, ok := msg.Data.(map[string]interface{}); if !ok { ... return }`，并统一返回错误响应。

### 6. 数据广播全局频率限制（低）

**现象**：`broadcastDataMessage` 用全局 `lastDataBroadcast` 做“每秒最多 1 次”限制，多实例/多连接同时产生数据时，会共用一个节流，部分更新被丢弃。

**建议**：若需按实例或按类型限速，可改为 per-instance 或 per-type 的限速；否则在文档中说明当前为“全局节流，避免刷屏”。

### 7. Server.receiveTCPData 与 Connection.IsActive（低）

**现象**：`receiveTCPData` 循环中读 `conn.IsActive` 未加锁，`Connection.Close()` 写 `IsActive` 时持锁，存在竞态。

**建议**：在 `Connection` 上为 `IsActive` 的读提供带锁的 getter，或在 `receiveTCPData` 中在需要时短暂加锁读取。

---

## 三、已实施的修复（本分支）

- **manager.go**：在 StartClient/StopClient/StartServer/StopServer/StartTransfer/StopTransfer 及所有相关回调中，对 `instance.Status`、`instance.Error`、`instance.UpdatedAt` 的写操作均改为在持有 `m.mutex` 下执行，消除与 ListClients/GetClient 的 data race。
- **transfer.go**：  
  - 在 `acceptConnections` 中，在 Accept 成功后先 `atomic.AddInt64(&t.currentConnections, 1)`，若 `currentConnections > maxConnections` 则再 `AddInt64(..., -1)` 并关闭连接、continue，再添加 connection 并启动 `handleConnection`，保证连接数限制生效。  
  - 在 `acceptConnections` 循环中读取 `t.isRunning` 时改为在 `t.mutex.RLock()/RUnlock()` 内进行，消除与 `Stop()` 的 data race。

---

## 四、建议的后续优化

1. 使用 `go test -race` 做常规 CI，防止新引入 data race。  
2. 对 WebSocket 消息的 `Data` 做统一校验与安全类型断言，避免 panic。  
3. 在高并发场景下评估并实现“每连接写 channel + 单 writer goroutine”的广播模型。  
4. 为转发/服务器等关键路径增加基准测试（如 `go test -bench`），便于做性能回归对比。
