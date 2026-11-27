# Sokit-Go

> TCP/UDP 调试与端口转发工具。单个可执行文件，无需安装依赖，提供 **Web 界面**、**命令行**、**终端界面** 三种用法。

![版本](https://img.shields.io/badge/版本-v1.2.0-1d4ed8) ![许可证](https://img.shields.io/badge/许可证-Apache_2.0-047857) ![平台](https://img.shields.io/badge/平台-macOS_|_Linux_|_Windows-556274)

![端口转发](./assets/screenshot-transfer.png)

## ✨ 功能

| 模块 | 能做什么 |
|---|---|
| 🔄 **端口转发** | 多组 TCP/UDP 转发同时运行；实时连接数、流量与速率；可编辑、可设为启动时自动运行；TCP 支持半关闭，单向长连接不会被误断 |
| 📡 **客户端** | 连接 TCP/UDP 服务器收发数据 |
| 🖥️ **服务端** | 监听 TCP/UDP 端口；连接列表显示每个连接的收发字节；可发给全部或选中的连接、断开指定连接 |
| 🔍 **端口检测** | 查看端口被哪个进程占用（PID、程序、命令行、用户），一键结束进程或复制 `kill` 命令（默认关闭） |
| 🛠️ **工具** | 文本 ↔ HEX 转换（支持 `Hello[0D 0A]` 混合格式）、网络流量统计、本机 IP、记事本 |

收发数据的通用能力：
- **格式**：文本（UTF-8）/ HEX 发送与显示。二进制数据无损显示，不可打印的字节以 `[XX]` 标出。
- **发送选项**：换行符可选（无 / LF / CRLF / CR），支持循环发送，`Ctrl+Enter` 发送。
- **数据窗口**：时间戳、自动滚动（向上翻看时不打扰）、复制、保存；刷新页面后保留最近的记录。

### 服务端：定向发送与二进制数据

![服务端](./assets/screenshot-server.png)

### 客户端（浅色主题）

![客户端](./assets/screenshot-client.png)

### 端口检测：谁占用了这个端口？

![端口检测](./assets/screenshot-ports.png)

### 终端界面

![终端界面](./assets/screenshot-tui.png)

## 📦 下载安装

在 [Releases](https://gitee.com/xcmrfc-thanos/sokit-go/releases) 下载对应平台的压缩包，解压即可运行：

| 系统 | 文件 |
|---|---|
| macOS（Apple 芯片） | `sokit-go_<版本>_darwin_arm64.tar.gz` |
| macOS（Intel） | `sokit-go_<版本>_darwin_amd64.tar.gz` |
| Linux x86_64 / ARM64 | `sokit-go_<版本>_linux_amd64.tar.gz` / `linux_arm64.tar.gz` |
| Windows x64 / ARM64 | `sokit-go_<版本>_windows_amd64.zip` / `windows_arm64.zip` |

- **Windows**：双击 `sokit-go.exe`，浏览器会自动打开界面；关闭命令行窗口即退出。
- **macOS**：程序未经 Apple 签名，首次运行前执行一次 `xattr -d com.apple.quarantine sokit-go`，或在「系统设置 → 隐私与安全性」中允许。
- **Linux**：`./sokit-go`；服务器上没有图形界面时，按日志中的地址在其他机器访问（需要把 `listen_host` 改为 `0.0.0.0`），或直接使用命令行 / TUI。

可以用压缩包旁的 `SHA256SUMS.txt` 校验下载的文件。

## 🚀 快速开始

```bash
./sokit-go          # 启动 Web 界面并自动打开浏览器（默认 http://127.0.0.1:18088）
./sokit-go tui      # 终端界面
./sokit-go -h       # 查看全部子命令
```

Web 模式参数：

| 参数 | 说明 |
|---|---|
| `-addr 0.0.0.0:18088` | 监听地址（默认取 `config.ini` 的 `listen_host` / `default_port`） |
| `-no-browser` | 不自动打开浏览器 |
| `-data DIR` | 数据目录 |
| `-dev web` | 前端开发模式：直接读取磁盘上的 `web/` 并禁用缓存 |

## 📟 命令行

```bash
# 客户端：键盘逐行发送，收到的数据带时间戳打印（类似 nc）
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

各子命令的选项见 `sokit-go <子命令> -h`。命令行模式不写日志文件，加 `-v` 时把内部日志输出到标准错误。

## 🖥️ 终端界面（TUI）

| 按键 | 作用 |
|---|---|
| `F1`–`F4`（或 `Alt+1`–`Alt+4`） | 切换客户端 / 服务端 / 转发 / 端口 |
| `Tab` / `Shift+Tab` | 切换焦点 |
| `Enter` | 连接栏：连接/断开、启动/停止；发送框：发送 |
| `↑` / `↓` | 发送框：浏览历史；服务端连接列表：选择发送目标 |
| `x` | 断开选中的连接（服务端页）/ 结束占用端口的进程（端口页，`X` 强制） |
| `Ctrl+X` / `Ctrl+E` | 切换 HEX 模式 / 切换追加的换行符 |
| `Ctrl+L`、`PgUp`/`PgDn` | 清屏、滚动 |
| 转发页 `n` `e` `d` `Enter` `a` `s` | 新建、编辑、删除、启停、全部启动、全部停止 |
| 端口页 `/` `r` | 过滤或输入端口号、刷新 |
| `Ctrl+C` | 退出（停止所有实例） |

TUI 和 Web 界面使用同一份已保存的转发配置。

## ⚙️ 配置

### 数据目录

`config.ini`、`sokit.db`（转发配置）和 `logs/` 放在数据目录。按以下顺序确定：

1. `-data` 参数或环境变量 `SOKIT_DATA_DIR`
2. 当前目录，前提是其中已有 `config.ini` 或 `sokit.db`（兼容 1.1.0 在仓库目录运行的方式）
3. 程序所在目录，前提是其中已有 `config.ini` 或 `sokit.db`（**便携模式**：在程序旁放一个 `config.ini` 即可）
4. 用户配置目录下的 `sokit-go`：
   - macOS：`~/Library/Application Support/sokit-go`
   - Linux：`~/.config/sokit-go`
   - Windows：`%AppData%\sokit-go`

首次运行时会在数据目录写入一份带注释的默认 `config.ini`。Web 界面底部显示当前的数据目录。

### config.ini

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
read_timeout = 300        # 空闲超时（秒），两个方向都没有数据才断开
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

修改后需要重启程序。

### 安全

- Web 界面默认只监听 `127.0.0.1`，并且**没有登录认证**。如果把 `listen_host` 改成 `0.0.0.0` 开放给局域网，请确保网络可信。开启端口检测后，能访问界面的人都可以结束本机进程。
- 为了防止 DNS 重绑定攻击，界面只接受通过 IP 地址、`localhost` 或本机主机名访问。

## ❓ 常见问题

**代理 Web 应用时「登录后自动退出」**
本工具是 TCP 透明转发：后端关闭连接时，前端的对应连接也会被关闭，行为与直连一致。浏览器会为后续请求新建连接，并带上 Cookie，一般不会因此退出登录。如果仍然出现，请检查后端或中间层是否按「连接」维护会话（应按 Cookie/Token 维护）。

**转发连接一建立就断开**
- 目标不可达（地址错误、端口未开放、网络抖动）：连接目标失败时会自动重试 3 次，每次间隔 1 秒，仍然失败才断开，并在日志面板提示「连接目标服务器失败」。单个连接失败不会影响转发本身。
- 对方校验 Host / SNI：本工具只做 TCP 透传，不修改 Host。可以通过 hosts 或 DNS 把对方期望的域名指向本机转发端口，或者在前面加一层能改 Host 的反向代理（如 Nginx）。

**端口检测看不到某些进程**
属于其他用户（如 root、系统服务）的进程，需要管理员权限才能查看。此时会显示所属用户，并按常见端口推测服务，例如 3306 → MySQL；也可以复制详情里给出的 `sudo` 命令到终端执行。在 macOS 的部分启动环境下，系统会限制读取完整的端口列表，此时只显示当前用户的进程，页面上会有提示。

**从 1.1.0 升级**
在原来的目录（有 `config.ini` 或 `sokit.db` 的目录）中运行时，行为不变。换到其他目录运行时，可以用 `-data 原目录` 继续使用旧数据，或者把 `sokit.db` 拷到新的数据目录。旧数据库会自动升级。详见 [CHANGELOG](CHANGELOG.md)。

## 🔧 从源码构建

需要 Go 1.23 或更高版本，不需要 C 编译器（使用纯 Go 的 SQLite 驱动）。

```bash
git clone https://gitee.com/xcmrfc-thanos/sokit-go.git
cd sokit-go
go run .                       # 运行（等价于 go run main.go）
go test -race ./...            # 测试：网络层、Web 协议、TUI 交互、端口检测
go run . web -dev web          # 前端开发：修改 web/ 下的文件后刷新页面即可生效
go build -o sokit-go .         # 构建当前平台
scripts/release.sh 1.2.0       # 打包所有平台到 dist/1.2.0/（压缩包、SHA256SUMS、发布说明）
```

### 项目结构

```
sokit-go/
├── main.go                # 入口：分发到 Web / 命令行 / TUI
├── cli/                   # 命令行子命令（client / server / forward / ports）
├── tui/                   # 终端界面（Bubble Tea）
├── internal/webapp/       # Web 模式：HTTP、WebSocket 协议、批量推送
├── internal/ports/        # 端口检测：各平台的端口/进程采集与结束进程
├── network/               # 网络核心：客户端、服务端、端口转发、实例管理
├── utils/                 # 配置、日志、数据库、统计、数据格式转换、数据目录
├── web/                   # 前端资源（通过 go:embed 打包进可执行文件）
├── scripts/release.sh     # 发布打包脚本
└── config.ini             # 默认配置（与 utils/config_default.go 保持一致）
```

## 📝 更新日志

见 [CHANGELOG.md](CHANGELOG.md)。

## 🤝 贡献

1. Fork 本仓库
2. 创建特性分支 (`git checkout -b feature/AmazingFeature`)
3. 提交更改 (`git commit -m 'Add some AmazingFeature'`)
4. 推送到分支 (`git push origin feature/AmazingFeature`)
5. 创建 Pull Request

## 📄 许可证

本项目采用 Apache License 2.0，详见 [LICENSE](LICENSE)。

## ⚠️ 免责声明

本工具仅用于合法的网络调试和开发测试目的。使用者应遵守当地法律法规，不得用于任何非法活动。开发者不对使用本工具造成的任何后果承担责任。

## 📞 联系方式

- 项目主页：https://gitee.com/xcmrfc-thanos/sokit-go
- 问题反馈：https://gitee.com/xcmrfc-thanos/sokit-go/issues
- 邮箱：xcmrfc@foxmail.com

---

⭐ 如果这个项目对您有帮助，请给我们一个星标！
