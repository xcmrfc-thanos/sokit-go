# Sokit -Go 现代化网络通信工具

> 🚀 一个基于Go语言开发的现代化TCP/UDP网络通信工具，提供直观的Web界面进行端口转发、网络调试和数据分析。

![image-20260226160310724](./assets/image-20260226160310724.png)

## ✨ 功能特性

### 🔄 端口转发
- **TCP/UDP转发**：支持TCP和UDP协议的端口转发
- **多实例管理**：同时运行多个转发实例
- **实时监控**：实时显示连接状态和传输统计
- **灵活配置**：支持自定义本地监听地址和目标地址

### 🌐 网络调试工具
- **TCP/UDP客户端**：连接远程服务器进行数据收发
- **TCP/UDP服务器**：创建本地服务器监听连接
- **实时数据流**：实时显示接收和发送的数据
- **连接管理**：查看和管理活跃连接

### 🛠️ 实用工具
- **数据格式转换**：ASCII ↔ HEX 双向转换
- **网络统计**：实时监控网络流量和连接状态
- **记事本编辑器**：内置文本编辑器，支持文件导入导出
- **系统日志**：详细的操作日志记录

### 现代化界面
- **响应式设计**：适配各种屏幕尺寸
- **实时更新**：WebSocket实时通信
- **直观操作**：简洁明了的用户界面
- **主题切换**：支持浅色/深色主题切换，减少视觉疲劳
- **加载状态指示**：操作过程中显示加载状态，提升用户体验

## 🚀 快速开始

### 环境要求
- Go 1.21 或更高版本
- 现代浏览器（Chrome、Firefox、Safari、Edge）

### 安装运行

1. **克隆仓库**
```bash
git clone https://gitee.com/xcmrfc-thanos/sokit-go.git
cd sokit-go
```

2. **安装依赖**
```bash
go mod download
```

3. **运行应用**
```bash
go run main.go
```

4. **访问界面**
打开浏览器访问：`http://localhost:18088`

### 配置文件

应用会自动创建 `config.ini` 配置文件，您可以根据需要修改：

```ini
[features]
# 功能模块控制 (true=开启, false=关闭)
# 转发功能 - 最重要的业务功能
transfer_enabled = true

# 客户端功能 - TCP/UDP客户端连接
client_enabled = false

# 服务器功能 - TCP/UDP服务器监听
server_enabled = false

# 工具功能 - 数据转换和统计
tools_enabled = true

# 记事本功能 - 文本编辑器
notepad_enabled = false

[transfer]
# 转发功能性能优化配置
# 缓冲区大小 (字节)
buffer_size = 8192

# 读取超时 (秒) - 代理 Web 时若后端用 Connection: keep-alive，建议保持较大值，避免空闲被断
read_timeout = 300

# 写入超时 (秒)
write_timeout = 30

# 最大并发连接数
max_connections = 1024

# 是否启用连接复用
connection_reuse = true

[server]
# 服务器配置
# 默认监听端口
default_port = 18088

# 最大客户端连接数
max_clients = 512

# 广播缓冲区大小
broadcast_buffer_size = 1024

[performance]
# 性能优化配置
# 是否启用性能监控
enable_monitoring = true

# 统计信息更新间隔 (秒)
stats_update_interval = 1

# 是否启用调试日志
debug_logging = false 
```

## 📖 使用指南

### 端口转发

1. **创建转发**
   - 输入转发名称
   - 设置本地监听地址和端口
   - 设置目标服务器地址和端口
   - 选择协议（TCP/UDP）
   - 点击"创建转发"

2. **管理转发**
   - 查看转发列表和状态
   - 启动/停止转发实例
   - 监控连接数和传输字节
   - 删除不需要的转发
   - **转发配置持久化**：转发列表保存在当前运行目录下的 `sokit.db`（与 `config.ini`、网页等一致），重启后自动恢复。请从同一目录启动程序，以保证读到同一份配置。

3. **代理 Web 应用时「登录后自动退出」说明**
   - 本工具是 TCP 透明转发：后端关闭连接时，对应前端连接也会被关闭（行为与直连一致）。
   - 若后端在登录响应后发送 `Connection: close` 并关闭连接，浏览器会另建新连接发后续请求；新连接会带上 Cookie，一般不会导致「自动退出」。若仍出现退出，可排查：后端或中间层是否按「连接」维度的会话（应改为按 Cookie/Token）；`config.ini` 中 `read_timeout` 是否过小导致空闲被断（代理 Web 建议保持 ≥300 秒）。
   - 建议后端使用 HTTP keep-alive，避免每个响应都关连接，以减少断线感。

4. **「检测到 IP/域名不对直接断开」的常见处理**
   - **目标不可达（IP/域名错误、端口未开、网络抖动）**：转发在连接目标失败时会自动重试 3 次（每次间隔 1 秒），再失败才断开并上报「连接目标服务器失败」。可先确认目标地址、端口和本机网络是否正常。
   - **被代理的服务端校验 Host/域名**：若对方根据 HTTP 的 Host 或 SNI 校验域名，不匹配会主动断开。本工具只做 TCP 透传，不修改 Host。解决办法：用浏览器访问时填对方期望的域名（通过 hosts 或 DNS 把该域名指到本机转发端口），或在前端再加一层能改 Host 的反向代理（如 Nginx）。

### 网络调试

1. **客户端模式**
   - 设置目标服务器地址和端口
   - 选择协议类型
   - 连接后发送测试数据

2. **服务器模式**
   - 设置监听端口
   - 启动服务器监听连接
   - 查看客户端连接列表
   - 向所有客户端广播数据

### 工具使用

1. **数据转换**
   - 输入ASCII文本或十六进制数据
   - 选择转换方向
   - 查看转换结果

2. **网络统计**
   - 实时查看网络流量统计
   - 监控连接状态
   - 查看传输速率

## 🏗️ 项目结构

```
sokit-go/
├── main.go                 # 应用程序入口
├── config.ini             # 配置文件
├── network/               # 网络通信模块
│   ├── client.go         # 客户端实现
│   ├── server.go         # 服务器实现
│   ├── transfer.go       # 转发实现
│   └── manager.go        # 网络管理器
├── utils/                 # 工具模块
│   ├── config.go         # 配置管理
│   ├── logger.go         # 日志系统
│   ├── toolkit.go        # 工具函数
│   └── file.go           # 文件操作
├── web/                   # Web界面
│   ├── templates/        # HTML模板
│   └── static/           # 静态资源
│       ├── css/          # 样式文件
│       └── js/           # JavaScript文件
└── logs/                  # 日志文件
```

## 🔧 开发指南

### 本地开发

1. **安装依赖**
```bash
go mod tidy
```

2. **运行测试**
```bash
go test ./...
```

3. **构建应用**
```bash
go build -o sokit-go main.go
```

### 代码结构

- **网络层**：基于Go标准库的net包实现
- **Web层**：使用Gorilla WebSocket实现实时通信
- **配置管理**：支持INI格式配置文件
- **日志系统**：分级日志记录

### 贡献指南

1. Fork 本仓库
2. 创建特性分支 (`git checkout -b feature/AmazingFeature`)
3. 提交更改 (`git commit -m 'Add some AmazingFeature'`)
4. 推送到分支 (`git push origin feature/AmazingFeature`)
5. 创建 Pull Request

## 📝 更新日志

### 设计 & 性能评估与小幅优化（2025-02-06）
- 【本次功能】：新增设计/性能评估文档 `docs/design-and-performance.md`；前端：日志最多 500 条、接收区最多 2000 行防内存暴涨，日志内容做 escapeHtml 防 XSS；后端：`transfer_start` 旧 API 分支对 `msg.Data` 安全类型断言与参数校验防 panic。
- 【参考文件】：`docs/design-and-performance.md`、`web/static/js/app.js`、`main.go`、`readme.md`
- 【差距总结】：无。

### 前端与体验优化（2025-02-06）
- 【本次功能】：界面改为科技感深色主题（深色背景、青色高亮、等宽字体、玻璃面板）；修复前端 bug：WebSocket 消息 `message.data` 空值防护、`setValue` 对 span 使用 `textContent`、统计/配置空值防护、重复的 `transfer_started`/`transfer_stopped` 分支合并；连接状态样式修正。
- 【参考文件】：`web/static/css/style.css`、`web/static/js/app.js`、`web/templates/index.html`、`readme.md`
- 【差距总结】：无。

### 性能与并发审查（2025-02-06）
- 【本次功能】：性能与并发问题排查；修复 NetworkManager 中 instance 状态并发读写（data race）；修复 Transfer 连接数限制失效及 isRunning 竞态；新增性能审查文档。
- 【参考文件】：`docs/performance-review.md`（新建）、`network/manager.go`、`network/transfer.go`、`readme.md`
- 【差距总结】：WebSocket 广播“每消息每客户端起 goroutine”的扩展性仅在文档中给出建议，未改代码；handleWebSocketMessage 类型断言加固、Server.receiveTCPData 的 IsActive 竞态列为后续优化。

### 转发页 select 与底部遮挡优化（2025-02-06）
- 【本次功能】：优化 select 下拉框样式（自定义箭头、hover/焦点边框、option 背景色）；修复转发页底部被遮挡：转发统计区与协议下拉列表可见（.panel/.tab-content/.tab-panel/.container 设为 overflow:visible，#transfer 增加 padding-bottom）。
- 【参考文件】：`web/static/css/style.css`、`README.md`
- 【差距总结】：无。

### 转发统计实时更新与持久化（2025-02-06）
- 【本次功能】：转发列表连接数、传输字节每 2 秒广播更新，前端实时刷新；转发配置持久化：启动时从 DB 恢复转发列表，创建转发时写入 DB、删除时从 DB 删除，重启后「之前添加的转发服务」不再消失；工具页「网络统计」在切到该标签时每 2 秒拉取一次统计，发送/接收字节等实时更新。
- 【参考文件】：`main.go`（runTransferListTicker、loadTransfersFromDB、transfer_create/transfer_delete 持久化）、`network/manager.go`（CreateTransferWithID）、`web/static/js/app.js`（switchTab 时 tools 定时刷新统计）、`README.md`
- 【差距总结】：无。

### 最后一版：Bug 修复与性能优化（2025-02-06）
- 【本次功能】：Bug：loadTransfersFromDB 失败时记录日志；transfer_start 旧 API 创建默认转发时也持久化到 DB；runTransferListTicker 随 shutdown 退出，避免 goroutine 泄漏；无 WebSocket 客户端时跳过广播以省 CPU。性能：ticker 仅在存在客户端且有转发时推送；shutdown 时先 cancel 再关 HTTP，保证 ticker 及时退出。
- 【参考文件】：`main.go`（ctx/cancel、loadTransfersFromDB 日志、transfer_start 旧 API 持久化、runTransferListTicker 退出与空客户端跳过）、`README.md`
- 【差距总结】：无。

### 主题优化与用户体验改进（2026-02-26）
- 【本次功能】：新增主题切换功能，支持浅色/深色主题切换；添加加载状态指示，提升用户体验；修复停止转发时连接数变为负数的 bug；更新默认端口为 18088；优化配置文件结构和默认值。
- 【参考文件】：`web/static/css/style.css`、`web/static/js/app.js`、`network/transfer.go`、`config.ini`、`README.md`
- 【差距总结】：无。

### v1.0.0 (2024-07-19)
- ✨ 初始版本发布
- 🔄 支持TCP/UDP端口转发
- 🌐 实现WebSocket实时通信
- 🛠️ 添加数据格式转换工具
- 📊 集成网络统计功能
- 🎨 现代化Web界面设计

## 🤝 贡献者

感谢所有为这个项目做出贡献的开发者！

## 📄 许可证

本项目采用 Apache License 2.0 - 查看 [LICENSE](LICENSE) 文件了解详情。

## ⚠️ 免责声明

本工具仅用于合法的网络调试和开发测试目的。使用者应遵守当地法律法规，不得用于任何非法活动。开发者不对使用本工具造成的任何后果承担责任。

## 📞 联系方式

- 项目主页：https://gitee.com/xcmrfc-thanos/sokit-go
- 问题反馈：https://gitee.com/xcmrfc-thanos/sokit-go/issues
- 邮箱：xcmrfc@foxmail.com

---

⭐ 如果这个项目对您有帮助，请给我们一个星标！ 