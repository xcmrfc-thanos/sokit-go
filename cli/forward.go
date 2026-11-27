package cli

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"sokit-go/network"
	"sokit-go/utils"
)

type forwardSpec struct {
	name                          string
	localHost, localPort          string
	targetHost, targetPort, proto string
}

func runForward(args []string) error {
	fs := newFlagSet("forward", "forward [选项] LOCAL TARGET [LOCAL TARGET ...]\n\n例如:\n  sokit-go forward :9000 10.0.0.5:3306\n  sokit-go forward -u 0.0.0.0:5353 8.8.8.8:53\n  sokit-go forward -saved")
	udp := fs.Bool("u", false, "使用 UDP（默认 TCP）")
	saved := fs.Bool("saved", false, "运行 Web 界面中保存的全部转发")
	dataDir := fs.String("data", "", "数据目录（-saved 时读取其中的 sokit.db）")
	statsEvery := fs.Duration("stats", 10*time.Second, "定期输出流量统计的间隔，0 表示不输出")
	verbose := fs.Bool("v", false, "输出内部日志")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	quietLogger(*verbose)
	if *dataDir != "" {
		utils.SetDataDir(*dataDir)
	}

	proto := "TCP"
	if *udp {
		proto = "UDP"
	}
	var specs []forwardSpec
	if *saved {
		records, err := utils.GetDatabase().GetTransferRecords()
		if err != nil {
			return fmt.Errorf("读取保存的转发失败: %v", err)
		}
		for _, r := range records {
			specs = append(specs, forwardSpec{r.Name, r.LocalHost, r.LocalPort, r.TargetHost, r.TargetPort, strings.ToUpper(r.Protocol)})
		}
		if len(specs) == 0 {
			return fmt.Errorf("数据目录 %s 中没有保存的转发", utils.DataDir())
		}
	}
	rest := pos
	if len(rest)%2 != 0 {
		fs.Usage()
		return errors.New("LOCAL 与 TARGET 必须成对出现")
	}
	for i := 0; i < len(rest); i += 2 {
		lh, lp, err := splitAddr(rest[i], "0.0.0.0")
		if err != nil {
			return fmt.Errorf("本地地址: %v", err)
		}
		th, tp, err := splitAddr(rest[i+1], "")
		if err != nil {
			return fmt.Errorf("目标地址: %v", err)
		}
		if th == "" {
			return fmt.Errorf("目标地址需要包含主机: %q", rest[i+1])
		}
		specs = append(specs, forwardSpec{"", lh, lp, th, tp, proto})
	}
	if len(specs) == 0 {
		fs.Usage()
		return errors.New("没有要运行的转发")
	}

	type running struct {
		spec      forwardSpec
		t         *network.Transfer
		lastBytes int64
	}
	var all []*running
	for _, sp := range specs {
		sp := sp
		t := network.NewTransfer()
		label := fmt.Sprintf("%s %s → %s", sp.proto, netJoin(sp.localHost, sp.localPort), netJoin(sp.targetHost, sp.targetPort))
		if sp.name != "" {
			label = sp.name + " (" + label + ")"
		}
		t.OnConnError = func(err error) { warn("[%s] %v", label, err) }
		if err := t.Start(sp.localHost, sp.localPort, sp.targetHost, sp.targetPort, sp.proto); err != nil {
			for _, r := range all {
				r.t.Stop()
			}
			return fmt.Errorf("[%s] 启动失败: %v", label, err)
		}
		info("转发已启动: %s", label)
		all = append(all, &running{spec: sp, t: t})
	}
	defer func() {
		for _, r := range all {
			r.t.Stop()
		}
		info("转发已停止")
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	var tick <-chan time.Time
	if *statsEvery > 0 {
		ticker := time.NewTicker(*statsEvery)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-sig:
			return nil
		case <-tick:
			for _, r := range all {
				bytes := r.t.GetBytesTransferred()
				rate := float64(bytes-r.lastBytes) / statsEvery.Seconds()
				r.lastBytes = bytes
				info("%s → %s  连接 %d  累计 %s  速率 %s",
					netJoin(r.spec.localHost, r.spec.localPort), netJoin(r.spec.targetHost, r.spec.targetPort),
					r.t.GetActiveConnections(), utils.FormatBytes(bytes), utils.FormatRate(rate))
			}
		}
	}
}

func netJoin(host, port string) string {
	if strings.Contains(host, ":") {
		return "[" + host + "]:" + port
	}
	return host + ":" + port
}
