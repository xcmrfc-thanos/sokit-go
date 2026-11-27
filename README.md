# Sokit -Go 现代化网络通信工具

> 🚀 一个基于 Go 语言开发的 TCP/UDP 调试与端口转发工具。单个可执行文件，提供 Web 界面、命令行和终端交互界面三种用法。

![image-20260226160310724](./assets/image-20260226160310724.png)

## ✨ 功能特性

### 🔄 端口转发
- **TCP/UDP 转发**：支持多组转发同时运行，TCP 支持半关闭（请求发完后仍能收到响应）
- **实时监控**：每个转发的活动连接数、累计流量与实时速率
- **持久化与自启**：转发配置保存在 `sokit.db`，可设置「程序启动时自动运行」；支持编辑
- **稳定性**：空闲超时按双向计算，单向长连接（下载、长轮询）不会被误断；目标不可达自动重试 3 次

### 🌐 网络调试
- **TCP/UDP 客户端**：连接远程服务器收发数据
- **TCP/UDP 服务端**：查看连接列表（含每个连接的收发字节），可**发给全部或选中的连接**、断开指定连接；UDP 对端同样可回发，空闲 2 分钟自动移除
- **收发格式**：文本（UTF-8）/ HEX 发送；文本 / HEX 显示，二进制数据无损显示（不可打印字节以 `[XX]` 标出）
- **发送选项**：换行符（无 / LF / CRLF / CR）、循环发送、`Ctrl+Enter` 发送
- **数据窗口**：时间戳、自动滚动、复制、保存；刷新页面后保留最近的收发记录

### 🔍 端口检测（默认关闭）
- **端口列表**：本机所有监听中的 TCP 端口与已绑定的 UDP 端口，显示 PID、进程、用户、监听地址，可按端口/进程名过滤
- **占用详情**：输入端口或点击列表查看占用进程的程序路径与命令行；拿不到进程信息时给出 PID、所属用户与常见服务推测（如 3306 → MySQL）；端口空闲时给出绑定测试结果
- **结束进程**：一键「结束 / 强制结束」，或复制 `kill` / `taskkill` 命令到终端执行；结束前会再次确认该 PID 仍占用此端口
- 在 `config.ini` 中设置 `ports_enabled = true` 开启；命令行 `sokit-go ports` 不受此开关限制

### 🛠️ 实用工具
- **数据格式转换**：文本 ↔ HEX，支持混合格式 `Hello[0D 0A]`，可无损往返
- **网络统计**：客户端、服务端与转发的全部收发流量、速率、包数与连接数
- **本机 IP**、**记事本**（浏览器本地自动保存）、**系统日志**

### 💻 三种使用方式
- **Web 界面**：默认方式，启动后自动打开浏览器；深/浅色主题、响应式布局
- **命令行**：`client` / `server` / `forward` 子命令，适合脚本与无图形界面的服务器
- **终端界面（TUI）**：`sokit-go tui`，在终端里完成客户端、服务端与转发管理

## 🚀 快速开始

### 环境要求
- Go 1.23 或更高版本（需要 CGO，SQLite 驱动依赖 C 编译器；macOS/Linux 一般已具备）
- 现代浏览器（Chrome、Firefox、Safari、Edge）

### 安装运行

```bash
git clone https://gitee.com/xcmrfc-thanos/sokit-go.git
cd sokit-go
go run .                 # 或 go run main.go
```

启动后会自动打开浏览器（默认 `http://127.0.0.1:18088`，以 `config.ini` 为准）。

### 构建单文件程序

```bash
go build -o sokit-go .
./sokit-go               # 网页资源已内嵌，可拷贝到任意目录运行
```

发布版本号可通过 `go build -ldflags "-X main.version=v2.0.0" -o sokit-go .` 注入。

### Web 模式参数

| 参数 | 说明 |
|---|---|
| `-addr 0.0.0.0:18088` | 监听地址（默认取 `config.ini` 的 `listen_host` / `default_port`） |
| `-no-browser` | 不自动打开浏览器 |
| `-data DIR` | 数据目录 |
| `-dev web` | 前端开发模式：直接读取磁盘上的 `web/` 并禁用缓存 |

> 默认只监听 `127.0.0.1`。界面没有登录认证，若需局域网访问（`listen_host = 0.0.0.0`），请确保网络环境可信；开启端口检测后，能访问界面的人都可以结束本机进程。
> 为防止 DNS 重绑定攻击，界面只接受通过 IP 地址、`localhost` 或本机主机名访问。

### 数据目录

`config.ini`、`sokit.db`（转发配置）与 `logs/` 存放在数据目录，按以下顺序确定：

1. `-data` 参数或环境变量 `SOKIT_DATA_DIR`
2. 当前目录——若其中已有 `config.ini` 或 `sokit.db`（兼容在仓库目录直接运行）
3. 用户配置目录下的 `sokit-go`（macOS：`~/Library/Application Support/sokit-go`，Linux：`~/.config/sokit-go`，Windows：`%AppData%\sokit-go`）

首次运行时若数据目录中没有 `config.ini`，会自动写入一份带注释的默认配置（转发、客户端、服务端、工具默认开启；记事本、端口检测默认关闭）。

## 📟 命令行

```bash
# 客户端：键盘逐行发送；收到的数据带时间戳打印。用法类似 nc
sokit-go client 192.168.1.10:9000
sokit-go client -u 192.168.1.10:9000            # UDP
sokit-go client -hex 192.168.1.10:9000          # 输入 "AA 55 01" 按 HEX 发送，接收以 HEX 显示
printf 'GET / HTTP/1.0\r\n\r\n' | sokit-go client example.com:80 > resp.txt   # 管道模式原样透传

# 服务端：标准输入的每一行发给所有客户端；支持 /list、/to N 内容、/kick N、/quit
sokit-go server :9000
sokit-go server -u -echo :9000                  # UDP 回显服务器

# 端口转发（可同时多组），定期输出流量统计
sokit-go forward :13306 10.0.0.5:3306
sokit-go forward -u :5353 8.8.8.8:53 :8080 127.0.0.1:80
sokit-go forward -saved                          # 无界面运行 Web 中保存的全部转发

# 端口检测
sokit-go ports                                   # 列出所有监听中的端口（-t 只看 TCP，-u 只看 UDP）
sokit-go ports nginx                             # 按进程名 / 命令行过滤
sokit-go ports 8080                              # 查看 8080 被哪个进程占用
sokit-go ports -k 8080                           # 结束占用 8080 的进程（会先确认；-9 强制，-y 不询问）
```

> 端口检测的进程信息来源：macOS 用 `netstat`/`lsof`/`ps`，Linux 读 `/proc`，Windows 用 `netstat -ano`/`tasklist`。
> 属于其他用户（如 root）的进程需要管理员权限才能看到，此时会按所属用户与常见端口推测。

各子命令选项：`sokit-go <子命令> -h`。命令行模式不写日志文件，内部日志加 `-v` 输出到标准错误。

## 🖥️ 终端界面（TUI）

```bash
sokit-go tui
```

| 按键 | 作用 |
|---|---|
| `F1` / `F2` / `F3`（或 `Alt+1/2/3`） | 切换客户端 / 服务端 / 转发 |
| `Tab` / `Shift+Tab` | 切换焦点 |
| `Enter` | 在连接栏：连接/断开、启动/停止；在发送框：发送 |
| `↑` / `↓` | 发送框中浏览历史；服务端连接列表中选择发送目标 |
| `x` | 断开服务端选中的连接 |
| `Ctrl+X` / `Ctrl+E` | 切换 HEX 模式 / 切换追加的换行符 |
| `Ctrl+L`、`PgUp`/`PgDn` | 清屏、滚动 |
| 转发页 `n` `e` `d` `Enter` `a` `s` | 新建、编辑、删除、启停、全部启动、全部停止 |
| `Ctrl+C` | 退出（停止所有实例） |

TUI 与 Web 界面共用数据目录中保存的转发配置。

### 配置文件

```ini
[features]
transfer_enabled = true
client_enabled = true
server_enabled = true
tools_enabled = true
notepad_enabled = false
ports_enabled = false     # 端口检测（可结束进程，默认关闭）

[transfer]
buffer_size = 8192        # 缓冲区大小（字节）
read_timeout = 300        # 空闲超时（秒），两个方向都无数据才断开
write_timeout = 30        # 写超时 / 连接目标超时（秒）
max_connections = 1024    # 每个转发的最大并发连接数

[server]
listen_host = 127.0.0.1   # Web 界面监听地址
default_port = 18088      # Web 界面端口
max_clients = 512         # 「服务端」最大客户端数
broadcast_buffer_size = 1024

[performance]
stats_update_interval = 1 # 统计速率采样间隔（秒）
```

## 📖 使用说明与常见问题

### 端口转发

1. **代理 Web 应用时「登录后自动退出」说明**
   - 本工具是 TCP 透明转发：后端关闭连接时，对应前端连接也会被关闭（行为与直连一致）。
   - 若后端在登录响应后发送 `Connection: close` 并关闭连接，浏览器会另建新连接发后续请求；新连接会带上 Cookie，一般不会导致「自动退出」。若仍出现退出，可排查后端或中间层是否按「连接」维度维护会话（应改为按 Cookie/Token）。

2. **「检测到 IP/域名不对直接断开」的常见处理**
   - **目标不可达（IP/域名错误、端口未开、网络抖动）**：转发在连接目标失败时会自动重试 3 次（每次间隔 1 秒），再失败才断开，并在日志面板提示「连接目标服务器失败」。单个连接失败不会影响转发本身的运行状态。
   - **被代理的服务端校验 Host/域名**：若对方根据 HTTP 的 Host 或 SNI 校验域名，不匹配会主动断开。本工具只做 TCP 透传，不修改 Host。解决办法：用浏览器访问时填对方期望的域名（通过 hosts 或 DNS 把该域名指到本机转发端口），或在前端再加一层能改 Host 的反向代理（如 Nginx）。

## 🏗️ 项目结构

```
sokit-go/
├── main.go                # 入口：分发到 Web / 命令行 / TUI
├── cli/                   # 命令行子命令（client / server / forward）
├── tui/                   # 终端交互界面（Bubble Tea）
├── internal/webapp/       # Web 模式：HTTP、WebSocket 协议、批量推送
├── internal/ports/        # 端口检测：各平台的端口/进程采集与结束进程
├── network/               # 网络核心：客户端、服务端、端口转发、实例管理
├── utils/                 # 配置、日志、数据库、统计、数据格式转换、数据目录
├── web/                   # 前端资源（通过 go:embed 打包进可执行文件）
│   ├── assets.go
│   ├── templates/index.html
│   └── static/{css,js}/
└── config.ini             # 示例配置
```

## 🔧 开发指南

```bash
go test -race ./...            # 单元/集成测试（含 Web 协议与 TUI 交互测试）
go run . web -dev web          # 前端开发：修改 web/ 下文件后刷新即可生效
go build -o sokit-go .
```

- **网络层**：Go 标准库 `net`；回调一律在锁外执行，避免重入死锁
- **Web 层**：Gorilla WebSocket；每个浏览器独立发送队列；收发数据每 200ms 按面板合并推送，高流量下开销有上限
- **前端**：原生 JS，无构建步骤；数据窗口增量渲染，非当前标签页不渲染

### 贡献指南

1. Fork 本仓库
2. 创建特性分支 (`git checkout -b feature/AmazingFeature`)
3. 提交更改 (`git commit -m 'Add some AmazingFeature'`)
4. 推送到分支 (`git push origin feature/AmazingFeature`)
5. 创建 Pull Request

## 📝 更新日志

### 功能补全、命令行/TUI 与界面重做（2026-11-27）
- 【修复】服务端/删除实例时的多处死锁；TCP 服务端空闲 1 秒断开客户端；UDP 转发停止后端口不释放；客户端对端关闭不提示断开；TCP 转发不支持半关闭；单向长连接被空闲超时误断；单个转发连接失败把整个转发标为错误；UDP 大包被截断；多处 data race。
- 【补全】UDP 服务端回发与空闲移除；服务端定向发送/断开指定连接；HEX 收发与二进制无损显示；网络统计接入真实流量；转发编辑与自动运行；页面刷新恢复状态与收发记录；日志按天轮转、记录正确的调用位置；WebSocket 同源校验，Web 默认只监听本机。
- 【新增】单文件程序（内嵌网页、自动打开浏览器）、`client`/`server`/`forward`/`ports` 命令行、`tui` 终端界面、数据目录；端口检测页面（查看端口占用、结束进程，默认关闭）。
- 【安全】WebSocket 同源校验与 Host 校验（防 DNS 重绑定），Web 默认只监听本机。
- 【性能】收发数据批量合并推送、每个浏览器独立发送队列、前端增量渲染。本机回环压测：TCP 转发 1GiB 吞吐 1.8GB/s → 2.3~2.9GB/s、CPU 1.9s → 0.6~0.7s；UDP 服务端 20 万小包收包率 72~85% → 100%。

### 设计 & 性能评估与小幅优化（2025-02-06）
- 【本次功能】：前端：日志最多 500 条、接收区最多 2000 行防内存暴涨，日志内容做 escapeHtml 防 XSS；后端：`transfer_start` 旧 API 分支对 `msg.Data` 安全类型断言与参数校验防 panic。
- 【参考文件】：`web/static/js/app.js`、`main.go`、`readme.md`
- 【差距总结】：无。

### 前端与体验优化（2025-02-06）
- 【本次功能】：界面改为科技感深色主题（深色背景、青色高亮、等宽字体、玻璃面板）；修复前端 bug：WebSocket 消息 `message.data` 空值防护、`setValue` 对 span 使用 `textContent`、统计/配置空值防护、重复的 `transfer_started`/`transfer_stopped` 分支合并；连接状态样式修正。
- 【参考文件】：`web/static/css/style.css`、`web/static/js/app.js`、`web/templates/index.html`、`readme.md`
- 【差距总结】：无。

### 性能与并发审查（2025-02-06）
- 【本次功能】：性能与并发问题排查；修复 NetworkManager 中 instance 状态并发读写（data race）；修复 Transfer 连接数限制失效及 isRunning 竞态。
- 【参考文件】：`network/manager.go`、`network/transfer.go`、`readme.md`
- 【差距总结】：已在 2026-11-27 版本中完成（每个浏览器独立发送队列、类型安全的请求解析）。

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