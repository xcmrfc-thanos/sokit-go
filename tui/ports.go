package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"sokit-go/internal/ports"
)

// portsState 端口检测页的状态
type portsState struct {
	filter     textinput.Model
	filterOn   bool // 焦点在过滤框
	entries    []ports.Entry
	notes      []string
	at         time.Time
	loading    bool
	selKey     string // 按 协议|端口|PID 记录选中项，刷新后不漂移
	detail     *ports.Detail
	confirm    *killReq
	detailPort int
}

type killReq struct {
	pid, port int
	name      string
	force     bool
}

type portsListMsg struct {
	snap *ports.Snapshot
	err  error
}

type portsDetailMsg struct {
	d   *ports.Detail
	err error
}

type portsKillMsg struct {
	req   killReq
	freed bool
	err   error
}

func newPortsState() portsState {
	return portsState{filter: newInput("端口号或进程名", "", 30)}
}

func entryKey(e ports.Entry) string { return fmt.Sprintf("%s|%d|%d", e.Proto, e.Port, e.PID) }

func loadPorts() tea.Cmd {
	return func() tea.Msg {
		snap, err := ports.List()
		return portsListMsg{snap, err}
	}
}

func queryPort(port int) tea.Cmd {
	return func() tea.Msg {
		d, err := ports.Query(port)
		return portsDetailMsg{d, err}
	}
}

func killPort(r killReq) tea.Cmd {
	return func() tea.Msg {
		// 结束前再次确认该 PID 仍占用此端口，避免误杀复用了 PID 的进程
		if _, err := ports.Find(r.port, r.pid); err != nil {
			return portsKillMsg{req: r, err: err}
		}
		if err := ports.Kill(r.pid, r.force); err != nil {
			return portsKillMsg{req: r, err: err}
		}
		return portsKillMsg{req: r, freed: ports.WaitReleased(r.port, r.pid, 2*time.Second)}
	}
}

// filtered 按过滤框筛选：数字匹配端口前缀或 PID，文字匹配进程名/命令行/用户
func (p *portsState) filtered() []ports.Entry {
	q := strings.ToLower(strings.TrimSpace(p.filter.Value()))
	if q == "" {
		return p.entries
	}
	_, numErr := strconv.Atoi(q)
	var out []ports.Entry
	for _, e := range p.entries {
		if numErr == nil {
			if strings.HasPrefix(strconv.Itoa(e.Port), q) || strconv.Itoa(e.PID) == q {
				out = append(out, e)
			}
			continue
		}
		if strings.Contains(strings.ToLower(e.Process+" "+e.Command+" "+e.User+" "+e.Guess), q) {
			out = append(out, e)
		}
	}
	return out
}

func (p *portsState) selIndex(list []ports.Entry) int {
	for i, e := range list {
		if entryKey(e) == p.selKey {
			return i
		}
	}
	return 0
}

func (p *portsState) selected() *ports.Entry {
	list := p.filtered()
	if len(list) == 0 {
		return nil
	}
	e := list[p.selIndex(list)]
	return &e
}

func (m *model) portsUpdate(msg tea.Msg) tea.Cmd {
	p := &m.pt
	switch msg := msg.(type) {
	case portsListMsg:
		p.loading = false
		if msg.err != nil {
			m.setFlash("端口扫描失败："+msg.err.Error(), true)
			return nil
		}
		p.entries, p.notes, p.at = msg.snap.Entries, msg.snap.Notes, msg.snap.At
		if p.detailPort > 0 {
			return queryPort(p.detailPort)
		}
	case portsDetailMsg:
		if msg.err != nil {
			m.setFlash(msg.err.Error(), true)
			return nil
		}
		p.detail = msg.d
	case portsKillMsg:
		how := map[bool]string{true: "强制结束", false: "结束"}[msg.req.force]
		switch {
		case msg.err != nil:
			m.setFlash(how+"失败："+msg.err.Error(), true)
		case msg.freed:
			m.setFlash(fmt.Sprintf("已%s %s（PID %d），端口 %d 已释放", how, msg.req.name, msg.req.pid, msg.req.port), false)
		default:
			m.setFlash(fmt.Sprintf("已发送%s信号，但端口 %d 仍被占用，可按 X 强制结束", how, msg.req.port), true)
		}
		p.loading = true
		return loadPorts()
	}
	return nil
}

// portsShow 切换到端口页时首次加载
func (m *model) portsShow() tea.Cmd {
	if m.pt.entries == nil && !m.pt.loading {
		m.pt.loading = true
		return loadPorts()
	}
	return nil
}

func (m *model) portsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := &m.pt
	k := msg.String()

	if p.confirm != nil {
		r := *p.confirm
		p.confirm = nil
		if k == "y" || k == "Y" {
			return m, killPort(r)
		}
		m.setFlash("已取消", false)
		return m, nil
	}

	if p.filterOn {
		switch k {
		case "esc", "tab", "down":
			p.filterOn = false
			p.filter.Blur()
			return m, nil
		case "enter":
			p.filterOn = false
			p.filter.Blur()
			if n, err := strconv.Atoi(strings.TrimSpace(p.filter.Value())); err == nil {
				if n < 1 || n > 65535 {
					m.setFlash("端口必须是 1-65535", true)
					return m, nil
				}
				p.detailPort = n
				return m, queryPort(n)
			}
			return m, nil
		}
		var cmd tea.Cmd
		p.filter, cmd = p.filter.Update(msg)
		return m, cmd
	}

	list := p.filtered()
	idx := p.selIndex(list)
	switch k {
	case "/", "tab":
		p.filterOn = true
		return m, p.filter.Focus()
	case "esc":
		p.filter.SetValue("")
	case "up":
		if idx > 0 {
			p.selKey = entryKey(list[idx-1])
		} else if len(list) > 0 {
			p.selKey = entryKey(list[0])
		}
	case "down", "j":
		if idx < len(list)-1 {
			p.selKey = entryKey(list[idx+1])
		}
	case "enter", " ":
		if e := p.selected(); e != nil {
			p.selKey = entryKey(*e)
			p.detailPort = e.Port
			return m, queryPort(e.Port)
		}
	case "r", "f5":
		if !p.loading {
			p.loading = true
			return m, loadPorts()
		}
	case "x", "X", "delete":
		e := p.selected()
		if e == nil {
			return m, nil
		}
		if e.PID == 0 {
			m.setFlash("无法获取该端口的进程（可能需要管理员权限），请参考详情中的命令", true)
			return m, nil
		}
		if e.Self {
			m.setFlash("不能结束 sokit-go 自身", true)
			return m, nil
		}
		name := e.Process
		if name == "" {
			name = "PID " + strconv.Itoa(e.PID)
		}
		p.confirm = &killReq{pid: e.PID, port: e.Port, name: name, force: k == "X"}
		how := map[bool]string{true: "强制结束", false: "结束"}[k == "X"]
		m.setFlash(fmt.Sprintf("确认%s %s（PID %d，占用端口 %d）？按 y 确认，其他键取消", how, name, e.PID, e.Port), true)
	}
	return m, nil
}

func (m *model) viewPorts() string {
	p := &m.pt
	list := p.filtered()
	tcp := 0
	for _, e := range p.entries {
		if e.Proto == "TCP" {
			tcp++
		}
	}
	meta := "扫描中…"
	if !p.at.IsZero() {
		meta = fmt.Sprintf("TCP %d · UDP %d", tcp, len(p.entries)-tcp)
		if len(list) != len(p.entries) {
			meta += fmt.Sprintf(" · 显示 %d", len(list))
		}
		meta += " · " + p.at.Format("15:04:05")
		if p.loading {
			meta += " · 刷新中…"
		}
	}
	filterLine := stDim.Render("过滤 ") + p.filter.View() + "   " + stDim.Render(meta)

	detailH := 8
	listH := m.h - 1 - 2 - 3 - (detailH + 2) - 2
	if listH < 3 {
		listH = 3
	}

	inner := m.w - 2
	procW := inner - 2 - 5 - 7 - 8 - 13 - 24
	if procW < 10 {
		procW = 10
	}
	col := func(s string, w int) string {
		s = ansi.Truncate(s, w, "…")
		return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
	}
	rows := []string{stDim.Render(col("", 2) + col("协议", 5) + col("端口", 7) + col("PID", 8) + col("用户", 13) + col("进程", procW) + "监听地址")}
	if len(list) == 0 && !p.at.IsZero() {
		rows = append(rows, stDim.Render("  没有匹配的端口"))
	}
	sel := p.selIndex(list)
	start := 0
	if sel >= listH-1 { // 保证选中行可见
		start = sel - (listH - 2)
	}
	for i := start; i < len(list) && len(rows) < listH; i++ {
		e := list[i]
		pid, proc := "-", e.Process
		if e.PID > 0 {
			pid = strconv.Itoa(e.PID)
		}
		if proc == "" {
			proc = "?"
			if e.Guess != "" {
				proc = "?（可能是 " + e.Guess + "）"
			}
		}
		if e.Self {
			proc += "（本程序）"
		}
		row := col("", 2) + col(e.Proto, 5) + col(strconv.Itoa(e.Port), 7) + col(pid, 8) + col(e.User, 13) + col(proc, procW) + strings.Join(e.Addrs, ", ")
		if i == sel && !p.filterOn {
			row = stSel.Render(ansi.Truncate(row, inner, "…"))
		}
		rows = append(rows, row)
	}

	title := fmt.Sprintf("端口 (%d)", len(list))
	if len(p.notes) > 0 {
		title += " · " + stDim.Render(p.notes[0])
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		box("端口检测", filterLine, m.w, 1, p.filterOn),
		box(title, strings.Join(rows, "\n"), m.w, listH, !p.filterOn),
		box(m.portsDetailTitle(), m.portsDetailBody(), m.w, detailH, false),
	)
}

func (m *model) portsDetailTitle() string {
	d := m.pt.detail
	if d == nil {
		return "详情"
	}
	t := fmt.Sprintf("详情 :%d", d.Port)
	if d.Guess != "" {
		t += " · 常见用途：" + d.Guess
	}
	return t
}

func (m *model) portsDetailBody() string {
	d := m.pt.detail
	if d == nil {
		return stDim.Render("Enter 查看选中端口的占用详情；/ 过滤或输入端口号；x 结束进程，X 强制结束；r 刷新")
	}
	var lines []string
	if len(d.Entries) == 0 {
		lines = append(lines, stOK.Render(fmt.Sprintf("端口 %d 未被监听", d.Port))+
			stDim.Render(fmt.Sprintf("  TCP 绑定：%s  ·  UDP 绑定：%s", d.Bind["TCP"], d.Bind["UDP"])))
	}
	for _, e := range d.Entries {
		name := e.Process
		if name == "" {
			name = "未知进程"
		}
		head := fmt.Sprintf("%s [%s]", lipgloss.NewStyle().Bold(true).Render(name), e.Proto)
		if e.PID > 0 {
			head += fmt.Sprintf("  PID %d", e.PID)
		} else {
			head += stDim.Render("  PID 无法获取（需要管理员权限）")
		}
		if e.User != "" {
			head += "  用户 " + e.User
		}
		head += "  地址 " + strings.Join(e.Addrs, ", ")
		lines = append(lines, head)
		if e.Command != "" {
			lines = append(lines, stDim.Render("  命令行 ")+e.Command)
		} else if e.Path != "" {
			lines = append(lines, stDim.Render("  程序 ")+e.Path)
		}
		if e.KillCmd != "" {
			lines = append(lines, stDim.Render("  结束 ")+e.KillCmd+stDim.Render("   强制 ")+e.ForceCmd)
		}
	}
	for _, c := range d.Commands {
		lines = append(lines, stDim.Render(c.Label+"  ")+c.Cmd)
	}
	return strings.Join(lines, "\n")
}
