package utils

// DefaultConfigINI 首次运行时写入数据目录的默认配置（与仓库根目录的 config.ini 保持一致，由测试校验）
const DefaultConfigINI = `[features]
# 功能模块控制 (true=开启, false=关闭)
# 转发功能 - 最重要的业务功能
transfer_enabled = true

# 客户端功能 - TCP/UDP客户端连接
client_enabled = true

# 服务器功能 - TCP/UDP服务器监听
server_enabled = true

# 工具功能 - 数据转换和统计
tools_enabled = true

# 记事本功能 - 文本编辑器
notepad_enabled = false

# 端口检测 - 查看端口被哪个进程占用，并可结束该进程（默认关闭）
ports_enabled = false

[transfer]
# 转发功能性能优化配置
# 缓冲区大小 (字节)
buffer_size = 8192

# 空闲超时 (秒) - 连接两个方向都没有数据超过该时长才断开（单向的下载、长轮询不会被误断）
read_timeout = 300

# 写入超时 (秒)
write_timeout = 30

# 最大并发连接数
max_connections = 1024

# 保留项（当前未使用）
connection_reuse = true

[server]
# Web 界面监听地址：127.0.0.1 仅本机可访问；需要局域网访问时改为 0.0.0.0（注意界面无登录认证）
listen_host = 127.0.0.1

# Web 界面端口
default_port = 18088

# 「服务端」标签页的最大客户端连接数
max_clients = 512

# 每个浏览器连接的推送队列长度
broadcast_buffer_size = 1024

[performance]
# 保留项（当前未使用）
enable_monitoring = true

# 网络统计的速率采样与界面刷新间隔 (秒)
stats_update_interval = 1

# 保留项（当前未使用）
debug_logging = false
`
