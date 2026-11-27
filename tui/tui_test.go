package tui

import (
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"sokit-go/utils"
)

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "sokit-tui-test")
	utils.SetDataDir(dir)
	utils.ConfigureLogger(utils.LoggerOptions{Console: io.Discard})
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type driver struct {
	t *testing.T
	m *model
}

// press 发送按键；动作类命令（返回 resultMsg）同步执行，模拟 Bubble Tea 运行时
func (d *driver) press(msgs ...tea.KeyMsg) {
	for _, k := range msgs {
		_, cmd := d.m.Update(k)
		d.run(cmd)
	}
}

func (d *driver) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if r, ok := msg.(resultMsg); ok {
			d.m.Update(r)
		}
	case <-time.After(300 * time.Millisecond): // 光标闪烁等长期命令，忽略
	}
}

func (d *driver) typeText(s string) { d.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

func (d *driver) setInput(clear int, s string) {
	for i := 0; i < clear; i++ {
		d.press(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	d.typeText(s)
}

func (d *driver) screen() string {
	d.m.Update(tickMsg(time.Now()))
	d.m.snapshot()
	d.m.refreshLogs()
	return ansi.Strip(d.m.View())
}

func (d *driver) waitScreen(what string) string {
	d.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var s string
	for time.Now().Before(deadline) {
		if s = d.screen(); strings.Contains(s, what) {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	d.t.Fatalf("界面中未出现 %q:\n%s", what, s)
	return s
}

var (
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyTab   = tea.KeyMsg{Type: tea.KeyTab}
	keyDown  = tea.KeyMsg{Type: tea.KeyDown}
)

func freePort(t *testing.T) string {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func TestTUIServerClientAndTransfer(t *testing.T) {
	c, err := newCore()
	if err != nil {
		t.Fatal(err)
	}
	defer c.shutdown()
	d := &driver{t: t, m: newModel(c, "test")}
	d.m.Update(tea.WindowSizeMsg{Width: 130, Height: 40})

	// ---- 服务端：启动、收数据、定向回发 ----
	d.press(tea.KeyMsg{Type: tea.KeyF2})
	port := freePort(t)
	d.setInput(4, port)
	d.press(keyEnter)
	d.waitScreen("监听 :" + port)

	peer, err := net.Dial("tcp", "127.0.0.1:"+port)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.Write([]byte("hello"))
	d.waitScreen("← #1 127.0.0.1")
	d.waitScreen("hello")

	d.press(keyTab, keyDown) // 焦点到连接列表，选中 #1
	if s := d.screen(); !strings.Contains(s, "发送到 127.0.0.1:") {
		t.Fatalf("选中连接后发送目标应为该连接:\n%s", s)
	}
	d.press(keyTab)
	d.typeText("pong")
	d.press(keyEnter)
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	n, _ := peer.Read(buf)
	if string(buf[:n]) != "pong\n" {
		t.Fatalf("对端应收到 pong\\n（默认追加 LF），实际 %q", buf[:n])
	}

	d.press(tea.KeyMsg{Type: tea.KeyCtrlX}) // 切换 HEX 显示
	d.waitScreen("68 65 6C 6C 6F")
	d.press(tea.KeyMsg{Type: tea.KeyCtrlX})

	// ---- 客户端：连接到上面的服务端并发送 ----
	d.press(tea.KeyMsg{Type: tea.KeyF1})
	d.press(keyTab) // 主机 -> 端口
	d.setInput(4, port)
	d.press(keyEnter)
	d.waitScreen("已连接 127.0.0.1:" + port)
	d.press(keyTab) // 端口 -> 发送框
	d.typeText("from-client")
	d.press(keyEnter)
	d.press(tea.KeyMsg{Type: tea.KeyF2})
	d.waitScreen("from-client")

	// ---- 转发：新建并保存到数据库 ----
	d.press(tea.KeyMsg{Type: tea.KeyF3})
	d.waitScreen("还没有转发")
	d.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	d.typeText("db")                // 名称
	d.press(keyTab, keyTab, keyTab) // -> 协议 -> 本地主机 -> 本地端口
	lp := freePort(t)
	d.typeText(lp)
	d.press(keyTab)
	d.typeText("127.0.0.1")
	d.press(keyTab)
	d.typeText(port)
	d.press(tea.KeyMsg{Type: tea.KeyCtrlS})
	d.waitScreen("转发配置已保存")
	if recs, _ := c.db.GetTransferRecords(); len(recs) != 1 || recs[0].Name != "db" || recs[0].LocalPort != lp {
		t.Fatalf("转发未持久化: %+v", recs)
	}
	d.press(keyEnter) // 启动选中的转发
	s := d.waitScreen("运行中 1 / 1")
	if !strings.Contains(s, "0.0.0.0:"+lp) {
		t.Fatalf("列表应显示本地地址:\n%s", s)
	}

	// 经转发访问服务端
	fc, err := net.Dial("tcp", "127.0.0.1:"+lp)
	if err != nil {
		t.Fatal(err)
	}
	fc.Write([]byte("through"))
	fc.Close()
	d.press(tea.KeyMsg{Type: tea.KeyF2})
	d.waitScreen("through")
}

func TestTUIServerSelectionFollowsConnection(t *testing.T) {
	c, err := newCore()
	if err != nil {
		t.Fatal(err)
	}
	defer c.shutdown()
	d := &driver{t: t, m: newModel(c, "test")}
	d.m.Update(tea.WindowSizeMsg{Width: 130, Height: 40})
	d.press(tea.KeyMsg{Type: tea.KeyF2})
	port := freePort(t)
	d.setInput(4, port)
	d.press(keyEnter)
	d.waitScreen("监听 :" + port)

	var peers []net.Conn
	for i := 0; i < 3; i++ {
		p, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		peers = append(peers, p)
		d.waitScreen(fmt.Sprintf("%d 个连接", i+1))
	}
	d.press(keyTab, keyDown, keyDown) // 焦点到连接列表，选中第 2 个连接
	second := peers[1].LocalAddr().String()
	if s := d.screen(); !strings.Contains(s, "发送到 "+second) {
		t.Fatalf("应选中第 2 个连接 %s:\n%s", second, s)
	}
	peers[0].Close() // 前面的连接断开后，选中项不能漂移到其他连接
	d.waitScreen("2 个连接")
	if s := d.screen(); !strings.Contains(s, "发送到 "+second) {
		t.Fatalf("选中项应仍为 %s:\n%s", second, s)
	}
	d.press(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")})
	d.waitScreen("1 个连接")
	_ = peers[2].SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := peers[2].Read(make([]byte, 1)); err == nil || !isTimeout(err) {
		t.Fatalf("第 3 个连接不应被断开: %v", err)
	}
	if s := d.waitScreen("发送到 全部客户端"); !strings.Contains(s, "选中的连接已断开") {
		t.Fatalf("选中的连接断开后应提示并回到全部客户端:\n%s", s)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}
