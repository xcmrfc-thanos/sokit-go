// Package webapp 提供 Web 界面：HTTP 服务、WebSocket 协议与网络实例管理。
package webapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"sokit-go/network"
	"sokit-go/utils"
	"sokit-go/web"
)

const (
	webClientID = "web-client"
	webServerID = "web-server"
)

// Options Web 模式参数
type Options struct {
	// Addr 监听地址，形如 127.0.0.1:18088；为空时使用 config.ini 中的 listen_host/default_port
	Addr string
	// OpenBrowser 启动后自动打开浏览器
	OpenBrowser bool
	// DevAssets 非空时直接从该目录（含 static/、templates/）读取前端资源并禁用缓存，便于前端开发
	DevAssets string
	// Version 显示在页面上的版本号
	Version string
}

// App Web 应用
type App struct {
	opts     Options
	manager  *network.NetworkManager
	stats    *utils.Statistics
	logger   *utils.Logger
	db       *utils.Database
	config   *utils.Config
	df       *utils.DataFormat
	hub      *hub
	batch    *batcher
	notices  *noticeLimiter
	upgrader websocket.Upgrader
	routes   map[string]route

	assets   fs.FS
	assetVer string
	tmpl     atomic.Pointer[template.Template]

	transfersDirty atomic.Bool
	rateMu         sync.Mutex
	rates          map[string]transferRate

	ctx    context.Context
	cancel context.CancelFunc
}

// New 创建 Web 应用：初始化组件、默认客户端/服务端实例，并从数据库恢复转发配置
func New(opts Options) (*App, error) {
	ctx, cancel := context.WithCancel(context.Background())
	config := utils.GetConfig()
	serverCfg := config.GetServerConfig()

	a := &App{
		opts:    opts,
		manager: network.NewNetworkManager(),
		stats:   utils.NewStatistics(),
		logger:  utils.GetLogger(),
		db:      utils.GetDatabase(),
		config:  config,
		df:      utils.GetDataFormatInstance(),
		hub:     newHub(serverCfg.BroadcastBufferSize),
		batch:   newBatcher(),
		notices: newNoticeLimiter(),
		// CheckOrigin 为空时 gorilla 只接受同源请求：防止用户浏览的其他网页通过 ws://localhost 操控本工具
		upgrader: websocket.Upgrader{},
		ctx:      ctx,
		cancel:   cancel,
	}
	a.manager.ServerMaxClients = serverCfg.MaxClients
	a.routes = a.routeTable()
	for k, v := range a.portRoutes() {
		a.routes[k] = v
	}

	if err := a.loadAssets(); err != nil {
		cancel()
		return nil, err
	}

	a.setupManagerCallbacks()

	if _, err := a.manager.CreateClientWithID(webClientID, "客户端", "127.0.0.1", "9000", "TCP"); err != nil {
		cancel()
		return nil, err
	}
	if _, err := a.manager.CreateServerWithID(webServerID, "服务端", "9000", "TCP"); err != nil {
		cancel()
		return nil, err
	}
	a.loadTransfersFromDB()
	return a, nil
}

// loadAssets 准备前端资源：默认使用内嵌资源，开发模式读磁盘
func (a *App) loadAssets() error {
	if a.opts.DevAssets != "" {
		a.assets = os.DirFS(a.opts.DevAssets)
		a.assetVer = "dev"
	} else {
		a.assets = web.FS
		ver, err := hashAssets(a.assets)
		if err != nil {
			return err
		}
		a.assetVer = ver
	}
	_, err := a.template()
	return err
}

// hashAssets 根据静态资源内容计算版本号，用于 URL 缓存破坏（资源变了 URL 就变）
func hashAssets(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		h.Write([]byte(p))
		h.Write(data)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("读取内嵌前端资源失败: %v", err)
	}
	return hex.EncodeToString(h.Sum(nil))[:10], nil
}

func (a *App) template() (*template.Template, error) {
	if t := a.tmpl.Load(); t != nil && a.opts.DevAssets == "" {
		return t, nil
	}
	t, err := template.ParseFS(a.assets, "templates/index.html")
	if err != nil {
		return nil, fmt.Errorf("解析页面模板失败: %v", err)
	}
	a.tmpl.Store(t)
	return t, nil
}

// Handler 返回 HTTP 处理器
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(a.assets, "static")
	files := http.StripPrefix("/static/", http.FileServer(http.FS(static)))
	mux.HandleFunc("/static/", func(w http.ResponseWriter, r *http.Request) {
		// 带当前版本号的资源可长期缓存；其余（含开发模式）每次校验
		if a.opts.DevAssets == "" && r.URL.Query().Get("v") == a.assetVer {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
	mux.HandleFunc("/ws", a.handleWebSocket)
	mux.HandleFunc("/", a.indexHandler)
	return hostGuard(mux)
}

// hostGuard 防御 DNS 重绑定：恶意网页把自己的域名解析到 127.0.0.1 后，Origin 与 Host 都是该域名，
// 同源校验会放行。这里只接受 IP 地址、localhost 与本机主机名作为 Host。
func hostGuard(next http.Handler) http.Handler {
	allowed := map[string]bool{"localhost": true}
	if h, err := os.Hostname(); err == nil && h != "" {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		allowed[h] = true
		allowed[strings.TrimSuffix(h, ".local")+".local"] = true
		if i := strings.IndexByte(h, '.'); i > 0 {
			allowed[h[:i]] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
		if net.ParseIP(host) == nil && !allowed[host] && !strings.HasSuffix(host, ".localhost") {
			http.Error(w, "不允许通过该主机名访问（防 DNS 重绑定）。请使用 IP 地址或 localhost 访问。", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) indexHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	t, err := a.template()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_ = t.Execute(w, map[string]string{"V": a.assetVer, "Version": DisplayVersion(a.opts.Version)})
}

// DisplayVersion 把 1.2.0 显示为 v1.2.0；开发构建显示 dev
func DisplayVersion(v string) string {
	if v == "" || v == "dev" {
		return "dev"
	}
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

// handleWebSocket 处理一个浏览器连接
func (a *App) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := a.upgrader.Upgrade(w, r, nil)
	if err != nil {
		a.logger.Warn("WebSocket升级失败: %v", err)
		return
	}
	c := newWSClient(conn, a.hub.queueSize)
	total := a.hub.add(c)
	a.logger.Info("浏览器已连接，当前连接数: %d", total)
	go c.writeLoop()

	defer func() {
		a.hub.remove(c)
		a.logger.Info("浏览器已断开，当前连接数: %d", a.hub.count())
	}()

	conn.SetReadLimit(maxMessageSize)
	_ = conn.SetReadDeadline(time.Now().Add(pongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(pongWait)) })

	for {
		var msg inMessage
		if err := conn.ReadJSON(&msg); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(pongWait))
		a.dispatch(c, &msg)
	}
}

// Run 启动 HTTP 服务并阻塞，收到 SIGINT/SIGTERM 后优雅退出
func (a *App) Run() error {
	addr := a.opts.Addr
	if addr == "" {
		cfg := a.config.GetServerConfig()
		addr = net.JoinHostPort(cfg.ListenHost, fmt.Sprint(cfg.DefaultPort))
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("Web 界面监听 %s 失败: %v（端口被占用时可用 -addr 指定其他端口）", addr, err)
	}

	go a.runLoops()

	server := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ln) }()

	url := "http://" + browserHost(ln.Addr().String())
	a.logger.Info("Web 界面已启动: %s （数据目录: %s）", url, utils.DataDir())
	if a.opts.OpenBrowser {
		if err := utils.OpenBrowser(url); err != nil {
			a.logger.Warn("自动打开浏览器失败，请手动访问 %s: %v", url, err)
		}
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sigChan:
		a.logger.Info("收到关闭信号，正在优雅关闭...")
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.Shutdown(server)
			return err
		}
	}
	a.Shutdown(server)
	return nil
}

// browserHost 监听在 0.0.0.0/:: 时，浏览器访问本机地址
func browserHost(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// Shutdown 停止所有网络实例并释放资源
func (a *App) Shutdown(server *http.Server) {
	a.cancel()
	a.hub.closeAll()
	if server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}
	for _, id := range a.manager.GetRunningTransferIDs() {
		_ = a.manager.StopTransfer(id)
	}
	for _, id := range a.manager.GetRunningServerIDs() {
		_ = a.manager.StopServer(id)
	}
	for _, id := range a.manager.GetRunningClientIDs() {
		_ = a.manager.StopClient(id)
	}
	if err := a.db.Close(); err != nil {
		a.logger.Error("数据库关闭失败: %v", err)
	}
	a.logger.Info("应用程序已关闭")
	a.logger.Close()
}

// runLoops 后台循环：数据批量推送、转发列表推送、统计速率采样
func (a *App) runLoops() {
	interval := time.Duration(a.config.GetPerformanceConfig().StatsUpdateInterval) * time.Second
	go a.stats.Run(a.ctx, interval)

	flush := time.NewTicker(flushInterval)
	list := time.NewTicker(2 * time.Second)
	defer flush.Stop()
	defer list.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-flush.C:
			a.flushData()
			if a.transfersDirty.Swap(false) {
				a.pushTransferList()
			}
		case <-list.C:
			if a.hub.count() == 0 {
				continue
			}
			// 有运行中的转发时定期采样速率并推送连接数与流量
			if len(a.manager.GetRunningTransferIDs()) > 0 {
				a.sampleTransferRates()
				a.pushTransferList()
			}
			// 服务端运行时定期推送连接列表（含每个连接的收发字节），校正界面上的连接列表
			if srv, ok := a.manager.GetServer(webServerID); ok && srv.Status == network.StatusRunning {
				a.hub.broadcast("server_conns", map[string]interface{}{"connections": srv.Connections})
			}
		}
	}
}

func (a *App) flushData() {
	pending := a.batch.take()
	if pending == nil || a.hub.count() == 0 {
		return
	}
	for msgType, b := range pending {
		a.hub.broadcast(msgType, b)
	}
}

func (a *App) pushTransferList() {
	a.hub.broadcast("transfer_list", map[string]interface{}{"transfers": a.transferViews()})
}

// transferRate 每个转发最近一次采样
type transferRate struct {
	bytes int64
	at    time.Time
	rate  float64
}

// transferView 推送给界面的转发信息：在实例快照上附加实时速率
type transferView struct {
	*network.TransferInstance
	Rate float64 `json:"rate"`
}

// sampleTransferRates 由 2 秒定时器调用；事件触发的推送复用最近一次的速率，避免间隔过短导致抖动
func (a *App) sampleTransferRates() {
	now := time.Now()
	a.rateMu.Lock()
	defer a.rateMu.Unlock()
	if a.rates == nil {
		a.rates = make(map[string]transferRate)
	}
	seen := make(map[string]bool)
	for _, t := range a.manager.ListTransfers() {
		seen[t.ID] = true
		prev, ok := a.rates[t.ID]
		r := transferRate{bytes: t.BytesTransferred, at: now}
		if ok && t.Status == network.StatusRunning && t.BytesTransferred >= prev.bytes {
			if el := now.Sub(prev.at).Seconds(); el > 0 {
				r.rate = float64(t.BytesTransferred-prev.bytes) / el
			}
		}
		a.rates[t.ID] = r
	}
	for id := range a.rates {
		if !seen[id] {
			delete(a.rates, id)
		}
	}
}

func (a *App) transferViews() []transferView {
	list := a.manager.ListTransfers()
	views := make([]transferView, len(list))
	a.rateMu.Lock()
	for i, t := range list {
		views[i] = transferView{TransferInstance: t}
		if t.Status == network.StatusRunning {
			views[i].Rate = a.rates[t.ID].rate
		}
	}
	a.rateMu.Unlock()
	return views
}

// loadTransfersFromDB 从数据库恢复转发配置，并启动标记为「自动运行」的转发
func (a *App) loadTransfersFromDB() {
	records, err := a.db.GetTransferRecords()
	if err != nil {
		a.logger.Warn("加载转发配置失败: %v", err)
		return
	}
	for i := len(records) - 1; i >= 0; i-- { // 记录按创建时间倒序返回，逆序恢复以保持列表顺序
		r := &records[i]
		inst, err := a.manager.CreateTransferWithID(transferID(r.ID),
			r.Name, r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, r.Protocol)
		if err != nil {
			a.logger.Warn("恢复转发记录失败 %s: %v", r.Name, err)
			continue
		}
		if r.AutoStart {
			_ = a.manager.SetTransferAutoStart(inst.ID, true)
			if err := a.manager.StartTransfer(inst.ID); err != nil {
				a.logger.Warn("自动启动转发 %s 失败: %v", r.Name, err)
			}
		}
	}
	if len(records) > 0 {
		a.logger.Info("已从数据库恢复 %d 个转发配置", len(records))
	}
}

func transferID(dbID uint) string { return fmt.Sprintf("transfer_%d", dbID) }

// transferDBID 从实例 ID（transfer_123）解析数据库 ID
func transferDBID(id string) (uint, bool) {
	if !strings.HasPrefix(id, "transfer_") {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(id, "transfer_"), 10, 64)
	if err != nil {
		return 0, false
	}
	return uint(n), true
}

// assetPath 供测试使用：资源是否存在
func (a *App) assetExists(p string) bool {
	_, err := fs.Stat(a.assets, path.Clean(p))
	return err == nil
}
