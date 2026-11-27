package utils

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseHexFormats(t *testing.T) {
	cases := map[string][]byte{
		"48 65 6C":     {0x48, 0x65, 0x6C},
		"48656c":       {0x48, 0x65, 0x6C},
		"0x48,0x65":    {0x48, 0x65},
		"48:65-6c\n0d": {0x48, 0x65, 0x6C, 0x0D},
		"":             {},
	}
	for in, want := range cases {
		got, err := ParseHex(in)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("ParseHex(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"4", "4 8", "zz", "48 6"} {
		if _, err := ParseHex(bad); err == nil {
			t.Errorf("ParseHex(%q) 应报错", bad)
		}
	}
}

func TestMixedRoundTrip(t *testing.T) {
	df := &DataFormat{}
	data := []byte("你好 Hi\r\n\x00\xff[x]")
	text := FormatMixed(data)
	if text != "你好 Hi[0D 0A 00 FF 5B]x[5D]" {
		t.Fatalf("FormatMixed = %q", text)
	}
	back, err := df.ParseMixedInput(text)
	if err != nil || !bytes.Equal(back, data) {
		t.Fatalf("混合格式往返失败: %v %q", err, back)
	}
	hex, _ := df.ASCII2Hex("A你")
	if hex != "41 E4 BD A0" {
		t.Fatalf("非 ASCII 文本应按 UTF-8 编码，得到 %q", hex)
	}
	txt, _ := df.Hex2ASCII("48 65 6C 6C 6F 5B 20 57 6F 72 6C 64 5D")
	if txt != "Hello[5B] World[5D]" {
		t.Fatalf("Hex2ASCII = %q", txt)
	}
	for _, bad := range []string{"a[", "a]", "[[00]]", "[0]"} {
		if _, err := df.ParseMixedInput(bad); err == nil {
			t.Errorf("ParseMixedInput(%q) 应报错", bad)
		}
	}
}

func TestStatisticsCountersAndRates(t *testing.T) {
	s := NewStatistics()
	s.RecordSent(100)
	s.RecordReceived(300)
	s.RecordConnection()
	s.RecordConnection()
	s.RecordDisconnection()
	time.Sleep(50 * time.Millisecond)
	s.Sample()
	cur := s.GetCurrentStats()
	tot := s.GetTotals()
	if tot.BytesSent != 100 || tot.BytesReceived != 300 || tot.TotalConnections != 2 || tot.ActiveConnections != 1 || tot.MaxConnections != 2 {
		t.Fatalf("累计统计不符: %+v", tot)
	}
	if cur.SendRate <= 0 || cur.ReceiveRate <= cur.SendRate {
		t.Fatalf("速率不符: %+v", cur)
	}
	s.Reset()
	tot = s.GetTotals()
	if tot.BytesSent != 0 || tot.ActiveConnections != 1 || tot.TotalConnections != 1 {
		t.Fatalf("重置后统计不符（活动连接应保留）: %+v", tot)
	}
}

func TestLoggerFilesAndCaller(t *testing.T) {
	dir := t.TempDir()
	var console bytes.Buffer
	l := NewLogger(LoggerOptions{Dir: dir, Console: &console})
	l.Info("hello %d", 1)
	l.Error("boom")
	l.Close()
	l.Info("after close") // 关闭后只输出到控制台，不应 panic

	date := time.Now().Format("2006-01-02")
	info, _ := os.ReadFile(filepath.Join(dir, "info-"+date+".log"))
	errLog, _ := os.ReadFile(filepath.Join(dir, "error-"+date+".log"))
	if !strings.Contains(string(info), "[INFO] utils_test.go:") || !strings.Contains(string(info), "hello 1") {
		t.Fatalf("info 日志内容/调用位置不符: %q", info)
	}
	if !strings.Contains(string(errLog), "boom") || strings.Contains(string(errLog), "hello") {
		t.Fatalf("error 日志内容不符: %q", errLog)
	}
	if !strings.Contains(console.String(), "after close") {
		t.Fatal("关闭后应继续输出到控制台")
	}
}

func TestDisplayText(t *testing.T) {
	got := DisplayText([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n\x00a\rb"))
	if got != "GET / HTTP/1.1\nHost: x\n\n[00]a[0D]b" {
		t.Fatalf("DisplayText = %q", got)
	}
}

func TestDefaultConfigMatchesRepo(t *testing.T) {
	repo, err := os.ReadFile(filepath.Join("..", "config.ini"))
	if err != nil {
		t.Skip("仓库 config.ini 不存在")
	}
	if string(repo) != DefaultConfigINI {
		t.Fatal("utils/config_default.go 与仓库 config.ini 不一致，请同步")
	}
	path := filepath.Join(t.TempDir(), "config.ini")
	os.WriteFile(path, []byte(DefaultConfigINI), 0o644)
	c := &Config{}
	c.setDefaults()
	c.loadFromFile(path)
	if c.Server.DefaultPort != 18088 || c.Server.ListenHost != "127.0.0.1" || c.Features.PortsEnabled || !c.Features.ServerEnabled {
		t.Fatalf("默认配置解析不符: %+v %+v", c.Server, c.Features)
	}
}

// 1.1.0 创建的 sokit.db（无 auto_start 列）应能直接打开并自动升级
func TestDatabaseUpgradeFrom110(t *testing.T) {
	path := filepath.Join(testDataDir, "sokit.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE transfer_records (id integer PRIMARY KEY AUTOINCREMENT, name varchar(255) NOT NULL,
		local_host varchar(255) NOT NULL, local_port varchar(10) NOT NULL, target_host varchar(255) NOT NULL,
		target_port varchar(10) NOT NULL, protocol varchar(10) NOT NULL, created_at datetime, updated_at datetime);
		INSERT INTO transfer_records (name, local_host, local_port, target_host, target_port, protocol, created_at, updated_at)
		VALUES ('旧转发', '0.0.0.0', '8080', '10.0.0.5', '80', 'TCP', datetime('now'), datetime('now'));`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}

	db := GetDatabase()
	recs, err := db.GetTransferRecords()
	if err != nil || len(recs) != 1 || recs[0].Name != "旧转发" || recs[0].AutoStart {
		t.Fatalf("旧数据读取不符: %+v %v", recs, err)
	}
	r := &TransferRecord{Name: "新", LocalHost: "127.0.0.1", LocalPort: "1", TargetHost: "h", TargetPort: "2", Protocol: "UDP", AutoStart: true}
	if err := db.SaveTransferRecord(r); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetTransferRecordByID(r.ID)
	if err != nil || !got.AutoStart {
		t.Fatalf("新列 auto_start 未生效: %+v %v", got, err)
	}
	db.Close()
}
