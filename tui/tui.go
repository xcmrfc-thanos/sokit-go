// Package tui 终端交互界面（Bubble Tea）。
package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"

	"sokit-go/network"
	"sokit-go/utils"
)

// Run 启动终端界面，退出时停止所有实例
func Run(version string) error {
	c, err := newCore()
	if err != nil {
		return err
	}
	defer c.shutdown()
	_, err = tea.NewProgram(newModel(c, version), tea.WithAltScreen()).Run()
	return err
}

type tabID int

const (
	tabClient tabID = iota
	tabServer
	tabTransfer
	tabPorts
)

var (
	eolNames  = []string{"无换行", "LF", "CRLF", "CR"}
	eolValues = []string{"", "\n", "\r\n", "\r"}

	colAccent = lipgloss.Color("45")
	colDim    = lipgloss.Color("242")
	colRx     = lipgloss.Color("214")
	colTx     = lipgloss.Color("81")
	colOK     = lipgloss.Color("42")
	colErr    = lipgloss.Color("203")

	stDim    = lipgloss.NewStyle().Foreground(colDim)
	stAccent = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	stOK     = lipgloss.NewStyle().Foreground(colOK)
	stErr    = lipgloss.NewStyle().Foreground(colErr)
	stRx     = lipgloss.NewStyle().Foreground(colRx)
	stTx     = lipgloss.NewStyle().Foreground(colTx)
	stSel    = lipgloss.NewStyle().Reverse(true)
	stTab    = lipgloss.NewStyle().Padding(0, 1)
	stTabOn  = lipgloss.NewStyle().Padding(0, 1).Background(colAccent).Foreground(lipgloss.Color("0")).Bold(true)
)

type tickMsg time.Time

type resultMsg struct {
	ok  string
	err error
}

type formState struct {
	data   transferForm
	inputs []textinput.Model // 名称、本地主机、本地端口、目标主机、目标端口
	focus  int               // 0 名称 1 协议 2 本地主机 3 本地端口 4 目标主机 5 目标端口 6 自动运行
}

// formInput 表单焦点到输入框下标的映射（协议与自动运行是切换项，没有输入框）
var formInput = map[int]int{0: 0, 2: 1, 3: 2, 4: 3, 5: 4}

type model struct {
	c       *core
	version string
	w, h    int
	tab     tabID

	hex bool
	eol int

	cProto              string
	cHost, cPort, cSend textinput.Model
	cFocus              int // 0 协议 1 主机 2 端口 3 发送框
	cView               viewport.Model
	cVer                uint64
	sProto              string
	sPort, sSend        textinput.Model
	sFocus              int    // 0 协议 1 端口 2 连接列表 3 发送框
	sSelID              string // 选中的连接 ID，空为全部客户端（按 ID 而非序号记录，列表变化时不会错位）
	sView               viewport.Model
	sVer                uint64
	history             map[tabID][]string
	histPos             int

	tSel       int
	form       *formState
	confirmDel string
	nView      viewport.Model
	nVer       uint64

	client    *network.ClientInstance
	server    *network.ServerInstance
	transfers []*network.TransferInstance
	rates     map[string]float64
	lastBytes map[string]int64
	lastSnap  time.Time
	ticks     int
	redraw    bool

	flash    string
	flashErr bool
	flashAt  time.Time

	pt portsState
}

func newInput(placeholder, value string, width int) textinput.Model {
	ti := textinput.New()
	ti.Placeholder = placeholder
	ti.SetValue(value)
	ti.Prompt = ""
	ti.Width = width
	return ti
}

// displayVersion 1.2.0 -> v1.2.0
func displayVersion(v string) string {
	if v == "" || v == "dev" || v == "test" || strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

func newModel(c *core, version string) *model {
	m := &model{
		c: c, version: displayVersion(version), eol: 1,
		cProto: "TCP", sProto: "TCP",
		cHost:     newInput("主机", "127.0.0.1", 18),
		cPort:     newInput("端口", "9000", 6),
		cSend:     newInput("输入要发送的内容，Enter 发送", "", 60),
		sPort:     newInput("端口", "9000", 6),
		sSend:     newInput("输入要发送的内容，Enter 发送", "", 60),
		history:   map[tabID][]string{},
		rates:     map[string]float64{},
		lastBytes: map[string]int64{},
		cFocus:    1,
		sFocus:    1,
		pt:        newPortsState(),
	}
	m.cView = viewport.New(80, 10)
	m.sView = viewport.New(60, 10)
	m.nView = viewport.New(80, 4)
	m.applyFocus()
	m.snapshot()
	return m
}

func tick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) Init() tea.Cmd { return tea.Batch(tick(), textinput.Blink) }

// ===================== 状态 =====================

func (m *model) clientConnected() bool {
	return m.client != nil && m.client.Status == network.StatusRunning
}

func (m *model) serverRunning() bool {
	return m.server != nil && m.server.Status == network.StatusRunning
}

func (m *model) snapshot() {
	m.client, _ = m.c.mgr.GetClient(tuiClientID)
	m.server, _ = m.c.mgr.GetServer(tuiServerID)
	m.transfers = m.c.mgr.ListTransfers()
	now := time.Now()
	if el := now.Sub(m.lastSnap).Seconds(); el >= 0.9 {
		for _, t := range m.transfers {
			if last, ok := m.lastBytes[t.ID]; ok {
				if t.BytesTransferred >= last { // 重启转发后计数归零，不显示负速率
					m.rates[t.ID] = float64(t.BytesTransferred-last) / el
				} else {
					m.rates[t.ID] = 0
				}
			}
			m.lastBytes[t.ID] = t.BytesTransferred
		}
		m.lastSnap = now
	}
	if m.tSel >= len(m.transfers) {
		m.tSel = len(m.transfers) - 1
	}
	if m.tSel < 0 {
		m.tSel = 0
	}
	if m.sSelID != "" && m.selIndex() == 0 {
		m.sSelID = ""
		m.setFlash("选中的连接已断开，发送目标改为全部客户端", true)
	}
}

func (m *model) setFlash(msg string, isErr bool) {
	m.flash, m.flashErr, m.flashAt = msg, isErr, time.Now()
}

// ===================== 更新 =====================

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.layout()
		m.redraw = true
	case tickMsg:
		m.ticks++
		if m.ticks%5 == 0 {
			m.snapshot()
		}
		m.refreshLogs()
		// 端口页每 5 秒自动刷新
		if m.tab == tabPorts && m.ticks%50 == 0 && !m.pt.loading {
			m.pt.loading = true
			return m, tea.Batch(tick(), loadPorts())
		}
		return m, tick()
	case portsListMsg, portsDetailMsg, portsKillMsg:
		return m, m.portsUpdate(msg)
	case resultMsg:
		if msg.err != nil {
			m.setFlash(msg.err.Error(), true)
		} else if msg.ok != "" {
			m.setFlash(msg.ok, false)
		}
		m.snapshot()
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m *model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "ctrl+c":
		return m, tea.Quit
	case "f1", "alt+1":
		m.switchTab(tabClient)
		return m, nil
	case "f2", "alt+2":
		m.switchTab(tabServer)
		return m, nil
	case "f3", "alt+3":
		m.switchTab(tabTransfer)
		return m, nil
	case "f4", "alt+4":
		m.switchTab(tabPorts)
		return m, m.portsShow()
	case "ctrl+x":
		m.hex = !m.hex
		m.redraw = true
		m.setFlash("显示/发送模式: "+map[bool]string{true: "HEX", false: "文本"}[m.hex], false)
		return m, nil
	case "ctrl+e":
		m.eol = (m.eol + 1) % len(eolValues)
		m.setFlash("文本发送追加: "+eolNames[m.eol], false)
		return m, nil
	case "ctrl+l":
		switch m.tab {
		case tabClient:
			m.c.clientLog.clear()
		case tabServer:
			m.c.serverLog.clear()
		default:
			m.c.notices.clear()
		}
		return m, nil
	case "pgup", "pgdown":
		v := m.currentView()
		if k == "pgup" {
			v.PageUp()
		} else {
			v.PageDown()
		}
		return m, nil
	}

	switch m.tab {
	case tabClient:
		return m.clientKey(msg)
	case tabServer:
		return m.serverKey(msg)
	case tabPorts:
		return m.portsKey(msg)
	default:
		return m.transferKey(msg)
	}
}

func (m *model) currentView() *viewport.Model {
	switch m.tab {
	case tabClient:
		return &m.cView
	case tabServer:
		return &m.sView
	}
	return &m.nView
}

func (m *model) switchTab(t tabID) {
	m.tab = t
	m.confirmDel = ""
	m.applyFocus()
	m.redraw = true
}

func (m *model) applyFocus() {
	inputs := []*textinput.Model{&m.cHost, &m.cPort, &m.cSend, &m.sPort, &m.sSend}
	for _, in := range inputs {
		in.Blur()
	}
	switch m.tab {
	case tabClient:
		switch m.cFocus {
		case 1:
			m.cHost.Focus()
		case 2:
			m.cPort.Focus()
		case 3:
			m.cSend.Focus()
		}
	case tabServer:
		switch m.sFocus {
		case 1:
			m.sPort.Focus()
		case 3:
			m.sSend.Focus()
		}
	case tabTransfer:
		if m.form != nil {
			for i := range m.form.inputs {
				m.form.inputs[i].Blur()
			}
			if idx, ok := formInput[m.form.focus]; ok {
				m.form.inputs[idx].Focus()
			}
		}
	}
}

func cycle(cur, n int, back bool) int {
	if back {
		return (cur + n - 1) % n
	}
	return (cur + 1) % n
}

func toggleProto(p string) string {
	if p == "TCP" {
		return "UDP"
	}
	return "TCP"
}

// encode 按当前模式把输入转换为待发送字节
func (m *model) encode(text string) ([]byte, error) {
	if m.hex {
		data, err := utils.ParseHex(text)
		if err != nil {
			return nil, fmt.Errorf("HEX 格式错误：%v", err)
		}
		return data, nil
	}
	return []byte(text + eolValues[m.eol]), nil
}

// historyKey 发送框中上下键浏览历史
func (m *model) historyKey(in *textinput.Model, k string) bool {
	h := m.history[m.tab]
	if len(h) == 0 || (k != "up" && k != "down") {
		return false
	}
	if k == "up" && m.histPos > 0 {
		m.histPos--
	} else if k == "down" && m.histPos < len(h) {
		m.histPos++
	}
	if m.histPos < len(h) {
		in.SetValue(h[m.histPos])
	} else {
		in.SetValue("")
	}
	in.CursorEnd()
	return true
}

func (m *model) remember(text string) {
	h := m.history[m.tab]
	if len(h) == 0 || h[len(h)-1] != text {
		h = append(h, text)
		if len(h) > 100 {
			h = h[1:]
		}
	}
	m.history[m.tab] = h
	m.histPos = len(h)
}

// ----- 客户端 -----

func (m *model) clientKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "tab", "shift+tab":
		m.cFocus = cycle(m.cFocus, 4, k == "shift+tab")
		m.applyFocus()
		return m, nil
	case "f5":
		return m, m.toggleClient()
	case "enter":
		if m.cFocus == 3 {
			return m, m.sendClient()
		}
		return m, m.toggleClient()
	}
	if m.cFocus == 0 {
		if k == " " || k == "left" || k == "right" {
			if m.clientConnected() {
				m.setFlash("已连接时不能修改协议", true)
			} else {
				m.cProto = toggleProto(m.cProto)
			}
		}
		return m, nil
	}
	if m.cFocus == 3 && m.historyKey(&m.cSend, k) {
		return m, nil
	}
	var cmd tea.Cmd
	switch m.cFocus {
	case 1:
		m.cHost, cmd = m.cHost.Update(msg)
	case 2:
		m.cPort, cmd = m.cPort.Update(msg)
	case 3:
		m.cSend, cmd = m.cSend.Update(msg)
	}
	return m, cmd
}

func (m *model) toggleClient() tea.Cmd {
	mgr := m.c.mgr
	if m.clientConnected() {
		return func() tea.Msg { return resultMsg{"已断开", mgr.StopClient(tuiClientID)} }
	}
	host, port, proto := strings.TrimSpace(m.cHost.Value()), m.cPort.Value(), m.cProto
	m.setFlash(fmt.Sprintf("正在连接 %s:%s ...", host, port), false)
	return func() tea.Msg {
		p, err := validPort(port)
		if err != nil {
			return resultMsg{err: err}
		}
		if host == "" {
			return resultMsg{err: errors.New("主机不能为空")}
		}
		if err := mgr.UpdateClient(tuiClientID, host, p, proto); err != nil {
			return resultMsg{err: err}
		}
		if err := mgr.StartClient(tuiClientID); err != nil {
			return resultMsg{err: err}
		}
		return resultMsg{ok: "已连接"}
	}
}

func (m *model) sendClient() tea.Cmd {
	text := m.cSend.Value()
	if text == "" {
		return nil
	}
	data, err := m.encode(text)
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	m.remember(text)
	m.cSend.SetValue("")
	c := m.c
	return func() tea.Msg {
		if err := c.mgr.SendToClient(tuiClientID, data); err != nil {
			return resultMsg{err: err}
		}
		c.clientLog.add(entry{kind: '>', data: data})
		return nil
	}
}

// ----- 服务端 -----

func (m *model) serverKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "tab", "shift+tab":
		m.sFocus = cycle(m.sFocus, 4, k == "shift+tab")
		m.applyFocus()
		return m, nil
	case "f5":
		return m, m.toggleServer()
	case "enter":
		if m.sFocus == 3 {
			return m, m.sendServer()
		}
		if m.sFocus == 2 { // 在连接列表上回车：跳到发送框
			m.sFocus = 3
			m.applyFocus()
			return m, nil
		}
		return m, m.toggleServer()
	}
	switch m.sFocus {
	case 0:
		if k == " " || k == "left" || k == "right" {
			if m.serverRunning() {
				m.setFlash("运行中不能修改协议", true)
			} else {
				m.sProto = toggleProto(m.sProto)
			}
		}
		return m, nil
	case 2:
		n := 0
		if m.server != nil {
			n = len(m.server.Connections)
		}
		idx := m.selIndex()
		switch k {
		case "up", "k":
			if idx > 0 {
				idx--
			}
		case "down", "j":
			if idx < n {
				idx++
			}
		}
		if k == "up" || k == "k" || k == "down" || k == "j" {
			m.sSelID = ""
			if idx > 0 {
				m.sSelID = m.server.Connections[idx-1].ID
			}
			return m, nil
		}
		switch k {
		case "delete", "backspace", "ctrl+k", "x":
			return m, m.kickSelected()
		}
		return m, nil
	}
	if m.sFocus == 3 && m.historyKey(&m.sSend, k) {
		return m, nil
	}
	var cmd tea.Cmd
	if m.sFocus == 1 {
		m.sPort, cmd = m.sPort.Update(msg)
	} else {
		m.sSend, cmd = m.sSend.Update(msg)
	}
	return m, cmd
}

// selIndex 选中项在列表中的位置：0 为「全部客户端」，i 为第 i 个连接
func (m *model) selIndex() int {
	if m.server == nil || m.sSelID == "" {
		return 0
	}
	for i, ci := range m.server.Connections {
		if ci.ID == m.sSelID {
			return i + 1
		}
	}
	return 0
}

func (m *model) selectedConn() *network.ConnectionInfo {
	if i := m.selIndex(); i > 0 {
		return &m.server.Connections[i-1]
	}
	return nil
}

func (m *model) toggleServer() tea.Cmd {
	mgr := m.c.mgr
	if m.serverRunning() {
		return func() tea.Msg { return resultMsg{"服务器已停止", mgr.StopServer(tuiServerID)} }
	}
	port, proto := m.sPort.Value(), m.sProto
	return func() tea.Msg {
		p, err := validPort(port)
		if err != nil {
			return resultMsg{err: err}
		}
		if err := mgr.UpdateServer(tuiServerID, p, proto); err != nil {
			return resultMsg{err: err}
		}
		if err := mgr.StartServer(tuiServerID); err != nil {
			return resultMsg{err: err}
		}
		return resultMsg{ok: "服务器已启动"}
	}
}

func (m *model) kickSelected() tea.Cmd {
	ci := m.selectedConn()
	if ci == nil {
		m.setFlash("先在连接列表中选中一个连接", true)
		return nil
	}
	id, c := ci.ID, m.c
	return func() tea.Msg {
		return resultMsg{"已断开 " + ci.Address, c.mgr.DisconnectServerClient(tuiServerID, id)}
	}
}

func (m *model) sendServer() tea.Cmd {
	text := m.sSend.Value()
	if text == "" {
		return nil
	}
	data, err := m.encode(text)
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	m.remember(text)
	m.sSend.SetValue("")
	c := m.c
	if ci := m.selectedConn(); ci != nil {
		id, tag := ci.ID, fmt.Sprintf("#%d %s", c.num(ci.ID), ci.Address)
		return func() tea.Msg {
			if err := c.mgr.SendToServerClient(tuiServerID, id, data); err != nil {
				return resultMsg{err: err}
			}
			c.serverLog.add(entry{kind: '>', tag: tag, data: data})
			return nil
		}
	}
	return func() tea.Msg {
		n, err := c.mgr.SendToServer(tuiServerID, data)
		if n > 0 {
			c.serverLog.add(entry{kind: '>', tag: fmt.Sprintf("全部(%d)", n), data: data})
		}
		return resultMsg{err: err}
	}
}

// ----- 转发 -----

func (m *model) transferKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.form != nil {
		return m.formKey(msg)
	}
	k := msg.String()
	if m.confirmDel != "" {
		id := m.confirmDel
		m.confirmDel = ""
		if k == "y" || k == "Y" {
			c := m.c
			return m, func() tea.Msg { return resultMsg{"已删除", c.deleteTransfer(id)} }
		}
		m.setFlash("已取消删除", false)
		return m, nil
	}
	sel := m.selectedTransfer()
	switch k {
	case "up", "k":
		if m.tSel > 0 {
			m.tSel--
		}
	case "down", "j":
		if m.tSel < len(m.transfers)-1 {
			m.tSel++
		}
	case "1":
		m.switchTab(tabClient)
	case "2":
		m.switchTab(tabServer)
	case "4":
		m.switchTab(tabPorts)
		return m, m.portsShow()
	case "q":
		return m, tea.Quit
	case "n":
		m.openForm(nil)
	case "e":
		if sel == nil {
			return m, nil
		}
		if sel.Status == network.StatusRunning {
			m.setFlash("请先停止再编辑", true)
			return m, nil
		}
		m.openForm(sel)
	case "enter", " ", "f5":
		if sel == nil {
			return m, nil
		}
		id, running, mgr := sel.ID, sel.Status == network.StatusRunning, m.c.mgr
		return m, func() tea.Msg {
			if running {
				return resultMsg{"已停止", mgr.StopTransfer(id)}
			}
			return resultMsg{"已启动", mgr.StartTransfer(id)}
		}
	case "d", "delete":
		if sel != nil {
			m.confirmDel = sel.ID
			m.setFlash(fmt.Sprintf("确认删除「%s」？按 y 确认，其他键取消", sel.Name), true)
		}
	case "a":
		mgr, list := m.c.mgr, m.transfers
		return m, func() tea.Msg {
			var errs []string
			for _, t := range list {
				if t.Status != network.StatusRunning {
					if err := mgr.StartTransfer(t.ID); err != nil {
						errs = append(errs, t.Name+"："+err.Error())
					}
				}
			}
			if len(errs) > 0 {
				return resultMsg{err: errors.New(strings.Join(errs, "；"))}
			}
			return resultMsg{ok: "已全部启动"}
		}
	case "s":
		mgr := m.c.mgr
		return m, func() tea.Msg {
			for _, id := range mgr.GetRunningTransferIDs() {
				_ = mgr.StopTransfer(id)
			}
			return resultMsg{ok: "已全部停止"}
		}
	}
	return m, nil
}

func (m *model) selectedTransfer() *network.TransferInstance {
	if m.tSel < 0 || m.tSel >= len(m.transfers) {
		return nil
	}
	return m.transfers[m.tSel]
}

func (m *model) openForm(t *network.TransferInstance) {
	f := transferForm{localHost: "0.0.0.0", protocol: "TCP"}
	if t != nil {
		f = transferForm{id: t.ID, name: t.Name, localHost: t.LocalHost, localPort: t.LocalPort,
			targetHost: t.TargetHost, targetPort: t.TargetPort, protocol: t.Protocol, autoStart: t.AutoStart}
	}
	m.form = &formState{data: f, inputs: []textinput.Model{
		newInput("可选，默认按地址生成", f.name, 30),
		newInput("0.0.0.0", f.localHost, 20),
		newInput("端口", f.localPort, 6),
		newInput("目标主机", f.targetHost, 20),
		newInput("端口", f.targetPort, 6),
	}}
	m.applyFocus()
}

func (m *model) formKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	f := m.form
	k := msg.String()
	switch k {
	case "esc":
		m.form = nil
		return m, nil
	case "tab", "down":
		f.focus = cycle(f.focus, 7, false)
		m.applyFocus()
		return m, nil
	case "shift+tab", "up":
		f.focus = cycle(f.focus, 7, true)
		m.applyFocus()
		return m, nil
	case "ctrl+s", "enter":
		if k == "enter" && f.focus != 6 {
			f.focus++
			m.applyFocus()
			return m, nil
		}
		f.data.name, f.data.localHost, f.data.localPort = f.inputs[0].Value(), f.inputs[1].Value(), f.inputs[2].Value()
		f.data.targetHost, f.data.targetPort = f.inputs[3].Value(), f.inputs[4].Value()
		data, c := f.data, m.c
		if err := c.saveTransfer(data); err != nil {
			m.setFlash(err.Error(), true)
			return m, nil
		}
		m.form = nil
		m.snapshot()
		m.setFlash("转发配置已保存", false)
		return m, nil
	}
	switch f.focus {
	case 1:
		if k == " " || k == "left" || k == "right" {
			f.data.protocol = toggleProto(f.data.protocol)
		}
		return m, nil
	case 6:
		if k == " " || k == "left" || k == "right" {
			f.data.autoStart = !f.data.autoStart
		}
		return m, nil
	}
	idx := formInput[f.focus]
	var cmd tea.Cmd
	f.inputs[idx], cmd = f.inputs[idx].Update(msg)
	return m, cmd
}

// ===================== 渲染 =====================

// connsWidth 服务端连接栏宽度：随终端宽度在 36~52 列之间调整，宽屏下能完整显示收发字节
func (m *model) connsWidth() int {
	w := m.w / 3
	if w < 36 {
		w = 36
	}
	if w > 52 {
		w = 52
	}
	return w
}

func (m *model) logHeight() int {
	h := m.h - 11
	if h < 3 {
		h = 3
	}
	return h
}

func (m *model) layout() {
	inner := m.w - 2
	m.cView.Width, m.cView.Height = inner, m.logHeight()
	m.sView.Width, m.sView.Height = m.w-m.connsWidth()-2, m.logHeight()
	m.nView.Width, m.nView.Height = inner, 5
	m.cSend.Width = inner - 4
	m.sSend.Width = inner - 4
}

// refreshLogs 记录有变化（或显示模式改变）时重新渲染，并在用户位于底部时保持跟随
func (m *model) refreshLogs() {
	update := func(v *viewport.Model, l *dataLog, last *uint64) {
		if !m.redraw && l.ver() == *last {
			return
		}
		follow := v.AtBottom() || *last == 0
		entries, ver := l.snapshot()
		*last = ver
		v.SetContent(renderEntries(entries, m.hex, v.Width))
		if follow {
			v.GotoBottom()
		}
	}
	update(&m.cView, &m.c.clientLog, &m.cVer)
	update(&m.sView, &m.c.serverLog, &m.sVer)
	update(&m.nView, &m.c.notices, &m.nVer)
	m.redraw = false
}

func renderEntries(es []entry, hex bool, width int) string {
	if width < 20 {
		width = 20
	}
	var b strings.Builder
	for i, e := range es {
		if i > 0 {
			b.WriteByte('\n')
		}
		var arrow string
		var st lipgloss.Style
		body := e.text
		switch e.kind {
		case '<':
			arrow, st = "←", stRx
		case '>':
			arrow, st = "→", stTx
		case '!':
			arrow, st = "!", stErr
		default:
			arrow, st = "•", stDim
		}
		if e.kind == '<' || e.kind == '>' {
			if hex {
				body = utils.FormatHex(e.data)
			} else {
				body = utils.DisplayText(e.data)
			}
			body = fmt.Sprintf("%s  %s", body, stDim.Render(fmt.Sprintf("(%dB)", len(e.data))))
		}
		prefix := e.at.Format("15:04:05.000") + " "
		tag := ""
		if e.tag != "" {
			tag = e.tag + " "
		}
		indent := runewidth.StringWidth(prefix) + 2
		avail := width - indent - runewidth.StringWidth(tag)
		if avail < 10 {
			avail = 10
		}
		lines := strings.Split(body, "\n")
		first := true
		for _, line := range lines {
			for _, seg := range strings.Split(wrapANSI(line, avail), "\n") {
				if first {
					b.WriteString(stDim.Render(prefix) + st.Render(arrow) + " " + stDim.Render(tag) + seg)
					first = false
				} else {
					b.WriteString("\n" + strings.Repeat(" ", indent+runewidth.StringWidth(tag)) + seg)
				}
			}
		}
	}
	return b.String()
}

func wrapANSI(s string, w int) string { return ansi.Hardwrap(s, w, true) }

// box 绘制带标题的圆角边框，内容按宽高裁剪/补齐
func box(title, body string, w, h int, focused bool) string {
	if w < 4 {
		w = 4
	}
	inner := w - 2
	bc := stDim
	if focused {
		bc = lipgloss.NewStyle().Foreground(colAccent)
	}
	t := ""
	if title != "" {
		t = " " + title + " "
	}
	tw := lipgloss.Width(t)
	if tw > inner-1 {
		t = ansi.Truncate(t, inner-1, "…")
		tw = lipgloss.Width(t)
	}
	var sb strings.Builder
	sb.WriteString(bc.Render("╭─") + lipgloss.NewStyle().Bold(true).Render(t) + bc.Render(strings.Repeat("─", inner-1-tw)+"╮") + "\n")
	lines := strings.Split(body, "\n")
	for i := 0; i < h; i++ {
		line := ""
		if i < len(lines) {
			line = ansi.Truncate(lines[i], inner, "…")
		}
		pad := inner - lipgloss.Width(line)
		if pad < 0 {
			pad = 0
		}
		sb.WriteString(bc.Render("│") + line + strings.Repeat(" ", pad) + bc.Render("│") + "\n")
	}
	sb.WriteString(bc.Render("╰" + strings.Repeat("─", inner) + "╯"))
	return sb.String()
}

func field(label, value string, focused bool) string {
	v := value
	if focused {
		v = stSel.Render(" " + value + " ")
	} else {
		v = "[" + value + "]"
	}
	return stDim.Render(label+" ") + v
}

func (m *model) View() string {
	if m.w == 0 {
		return "加载中..."
	}
	var body string
	switch m.tab {
	case tabClient:
		body = m.viewClient()
	case tabServer:
		body = m.viewServer()
	case tabPorts:
		body = m.viewPorts()
	default:
		body = m.viewTransfer()
	}
	return lipgloss.JoinVertical(lipgloss.Left, m.viewHeader(), body, m.viewFooter())
}

func statusDot(s network.InstanceStatus) string {
	switch s {
	case network.StatusRunning:
		return stOK.Render("●")
	case network.StatusError:
		return stErr.Render("✕")
	}
	return stDim.Render("○")
}

func (m *model) viewHeader() string {
	tabs := []string{"1 客户端", "2 服务端", "3 转发", "4 端口"}
	var parts []string
	for i, t := range tabs {
		if tabID(i) == m.tab {
			parts = append(parts, stTabOn.Render(t))
		} else {
			parts = append(parts, stTab.Render(t))
		}
	}
	left := stAccent.Render(" sokit-go ") + stDim.Render(m.version+" ") + strings.Join(parts, "")

	var right string
	switch m.tab {
	case tabClient:
		if m.client != nil {
			right = statusDot(m.client.Status) + " " + map[network.InstanceStatus]string{
				network.StatusRunning: fmt.Sprintf("已连接 %s:%s", m.client.Host, m.client.Port),
				network.StatusStopped: "未连接", network.StatusError: "连接失败"}[m.client.Status]
		}
	case tabServer:
		if m.server != nil {
			if m.serverRunning() {
				right = fmt.Sprintf("%s 监听 :%s · %d 个连接", statusDot(m.server.Status), m.server.Port, len(m.server.Connections))
			} else {
				right = statusDot(m.server.Status) + " 未启动"
			}
		}
	case tabTransfer:
		running := 0
		for _, t := range m.transfers {
			if t.Status == network.StatusRunning {
				running++
			}
		}
		right = fmt.Sprintf("运行中 %d / %d", running, len(m.transfers))
	}
	mode := stDim.Render(fmt.Sprintf(" [%s · %s] ", map[bool]string{true: "HEX", false: "文本"}[m.hex], eolNames[m.eol]))
	gap := m.w - lipgloss.Width(left) - lipgloss.Width(right) - lipgloss.Width(mode) - 1
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right + mode
}

func (m *model) viewFooter() string {
	var status string
	if m.flash != "" && time.Since(m.flashAt) < 5*time.Second {
		if m.flashErr {
			status = stErr.Render("✕ " + m.flash)
		} else {
			status = stOK.Render("✓ " + m.flash)
		}
	} else if es, _ := m.c.notices.snapshot(); len(es) > 0 {
		last := es[len(es)-1]
		status = stDim.Render(last.at.Format("15:04:05") + " " + last.text)
	}
	var help string
	switch m.tab {
	case tabClient:
		help = "Tab 切换焦点 · Enter 连接/发送 · F5 连接/断开 · ↑↓ 历史"
	case tabServer:
		help = "Tab 切换焦点 · Enter 启动/发送 · 列表中 ↑↓ 选择、x 断开 · F5 启停"
	case tabPorts:
		help = "/ 过滤或输入端口 · ↑↓ 选择 · Enter 详情 · x 结束进程 · X 强制结束 · r 刷新"
	default:
		if m.form != nil {
			help = "Tab/↑↓ 切换 · 空格 切换选项 · Enter 下一项/保存 · Ctrl+S 保存 · Esc 取消"
		} else {
			help = "↑↓ 选择 · Enter 启停 · n 新建 · e 编辑 · d 删除 · a 全部启动 · s 全部停止"
		}
	}
	if m.tab != tabPorts {
		help += " · Ctrl+X HEX · Ctrl+E 换行 · Ctrl+L 清屏 · PgUp/PgDn 滚动"
	}
	help += " · F1-F4 标签 · Ctrl+C 退出"
	return ansi.Truncate(status, m.w, "…") + "\n" + stDim.Render(ansi.Truncate(help, m.w, "…"))
}

func (m *model) viewClient() string {
	proto := m.cProto
	if m.clientConnected() {
		proto = m.client.Protocol
	}
	action := "Enter 连接"
	if m.clientConnected() {
		action = "Enter 断开"
	}
	form := strings.Join([]string{
		field("协议", proto, m.cFocus == 0),
		stDim.Render("主机 ") + m.cHost.View(),
		stDim.Render("端口 ") + m.cPort.View(),
		stDim.Render("(" + action + ")"),
	}, "   ")
	title := "数据"
	if m.client != nil && m.client.Error != "" && !m.clientConnected() {
		title += " · " + stErr.Render(m.client.Error)
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		box("连接", form, m.w, 1, m.cFocus < 3),
		box(title, m.cView.View(), m.w, m.logHeight(), false),
		box("发送", "> "+m.cSend.View(), m.w, 1, m.cFocus == 3),
	)
}

func (m *model) viewServer() string {
	proto := m.sProto
	if m.serverRunning() {
		proto = m.server.Protocol
	}
	action := "Enter 启动"
	if m.serverRunning() {
		action = "Enter 停止"
	}
	form := strings.Join([]string{
		field("协议", proto, m.sFocus == 0),
		stDim.Render("端口 ") + m.sPort.View(),
		stDim.Render("(" + action + ")"),
	}, "   ")

	var conns []string
	n := 0
	if m.server != nil {
		n = len(m.server.Connections)
	}
	items := []string{fmt.Sprintf("全部客户端 (%d)", n)}
	if m.server != nil {
		addrW := 0 // 地址按当前最长的对齐，而不是固定 21 列，窄栏也能放下收发字节
		for _, ci := range m.server.Connections {
			addrW = max(addrW, len(ci.Address))
		}
		for _, ci := range m.server.Connections {
			items = append(items, fmt.Sprintf("#%-2d %-*s  ↓%s ↑%s", m.c.num(ci.ID), addrW, ci.Address,
				utils.FormatBytes(ci.RxBytes), utils.FormatBytes(ci.TxBytes)))
		}
	}
	sel := m.selIndex()
	for i, it := range items {
		if i == sel {
			if m.sFocus == 2 {
				it = stSel.Render(ansi.Truncate("▸ "+it, m.connsWidth()-2, "…"))
			} else {
				it = stAccent.Render("▸ ") + it
			}
		} else {
			it = "  " + it
		}
		conns = append(conns, it)
	}

	target := "全部客户端"
	if ci := m.selectedConn(); ci != nil {
		target = ci.Address
	}
	middle := lipgloss.JoinHorizontal(lipgloss.Top,
		box("数据", m.sView.View(), m.w-m.connsWidth(), m.logHeight(), false),
		box("连接", strings.Join(conns, "\n"), m.connsWidth(), m.logHeight(), m.sFocus == 2),
	)
	return lipgloss.JoinVertical(lipgloss.Left,
		box("服务器", form, m.w, 1, m.sFocus < 2),
		middle,
		box("发送到 "+target, "> "+m.sSend.View(), m.w, 1, m.sFocus == 3),
	)
}

func (m *model) viewTransfer() string {
	listH := m.h - 4 - 2 - (m.nView.Height + 2)
	if m.form != nil {
		listH -= 10
	}
	if listH < 3 {
		listH = 3
	}

	inner := m.w - 2
	fixed := 2 + 4 + 22 + 22 + 5 + 10 + 11 + 3 + 8
	nameW := inner - fixed
	if nameW < 8 {
		nameW = 8
	}
	col := func(s string, w int) string {
		s = ansi.Truncate(s, w, "…")
		return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
	}
	header := stDim.Render(col("", 2) + col("名称", nameW) + " " + col("协议", 4) + " " + col("本地", 21) + " " +
		col("目标", 21) + " " + col("连接", 5) + col("累计", 10) + col("速率", 11) + col("自动", 4))
	rows := []string{header}
	if len(m.transfers) == 0 {
		rows = append(rows, stDim.Render("  还没有转发，按 n 新建"))
	}
	for i, t := range m.transfers {
		rate := ""
		if t.Status == network.StatusRunning {
			rate = utils.FormatRate(m.rates[t.ID])
		}
		auto := ""
		if t.AutoStart {
			auto = "✓"
		}
		row := col(statusDot(t.Status), 2) + col(t.Name, nameW) + " " + col(t.Protocol, 4) + " " +
			col(netAddr(t.LocalHost, t.LocalPort), 21) + " " + col(netAddr(t.TargetHost, t.TargetPort), 21) + " " +
			col(fmt.Sprint(t.Connections), 5) + col(utils.FormatBytes(t.BytesTransferred), 10) + col(rate, 11) + col(auto, 4)
		if i == m.tSel && m.form == nil {
			row = stSel.Render(ansi.Strip(row))
		}
		rows = append(rows, row)
		if t.Error != "" && t.Status == network.StatusError {
			rows = append(rows, "    "+stErr.Render(t.Error))
		}
	}
	parts := []string{box("转发列表", strings.Join(rows, "\n"), m.w, listH, m.form == nil)}
	if m.form != nil {
		parts = append(parts, m.viewForm())
	}
	parts = append(parts, box("提示", m.nView.View(), m.w, m.nView.Height, false))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (m *model) viewForm() string {
	f := m.form
	title := "新建转发"
	if f.data.id != "" {
		title = "编辑转发"
	}
	auto := "否"
	if f.data.autoStart {
		auto = "是"
	}
	lines := []string{
		stDim.Render("名称      ") + f.inputs[0].View(),
		field("协议     ", f.data.protocol, f.focus == 1),
		stDim.Render("本地主机  ") + f.inputs[1].View(),
		stDim.Render("本地端口  ") + f.inputs[2].View(),
		stDim.Render("目标主机  ") + f.inputs[3].View(),
		stDim.Render("目标端口  ") + f.inputs[4].View(),
		field("启动时自动运行", auto, f.focus == 6),
	}
	for i, l := range lines {
		if i == f.focus {
			lines[i] = stAccent.Render("▸ ") + l
		} else {
			lines[i] = "  " + l
		}
	}
	return box(title, strings.Join(lines, "\n"), m.w, 8, true)
}

func netAddr(host, port string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}
