package webapp

import (
	"fmt"

	"sokit-go/network"
)

// notice 推送给界面的提示（写入日志面板）
type notice struct {
	Level   string `json:"level"` // info / warn / error
	Source  string `json:"source"`
	Message string `json:"message"`
}

func (a *App) pushNotice(level, source, key, message string) {
	ok, skipped := a.notices.allow(key)
	if !ok {
		return
	}
	if skipped > 0 {
		message = fmt.Sprintf("%s（另有 %d 条同类提示已合并）", message, skipped)
	}
	a.hub.broadcast("notice", notice{Level: level, Source: source, Message: message})
}

// setupManagerCallbacks 把网络层事件转换为统计更新与界面推送。
// 数据事件位于收发热路径：只做原子计数和批量入队，不在这里序列化或广播。
func (a *App) setupManagerCallbacks() {
	a.manager.OnClientEvent = func(inst *network.ClientInstance, event string, data interface{}) {
		switch event {
		case "data_received":
			payload, _ := data.([]byte)
			a.stats.RecordReceived(int64(len(payload)))
			a.batch.add("client_data", dataItem{Dir: "rx", Data: payload})
			return
		case "connected":
			a.stats.RecordConnection()
			a.logger.Info("客户端已连接 %s:%s (%s)", inst.Host, inst.Port, inst.Protocol)
		case "disconnected":
			a.stats.RecordDisconnection()
			a.logger.Info("客户端已断开 %s:%s", inst.Host, inst.Port)
		case "error":
			a.logger.Warn("客户端错误: %v", data)
		}
		a.hub.broadcast("client_status", inst)
	}

	a.manager.OnServerEvent = func(inst *network.ServerInstance, event string, data interface{}) {
		switch event {
		case "data_received":
			d, _ := data.(network.ServerData)
			a.stats.RecordReceived(int64(len(d.Data)))
			a.batch.add("server_data", dataItem{Dir: "rx", Conn: d.ConnID, Addr: d.Address, Data: d.Data})
		case "client_connected":
			a.stats.RecordConnection()
			a.hub.broadcast("server_conn_open", data)
		case "client_disconnected":
			a.stats.RecordDisconnection()
			a.hub.broadcast("server_conn_close", data)
		case "notice":
			a.pushNotice("warn", "server", "server:"+inst.ID, fmt.Sprint(data))
		default:
			if event == "error" {
				a.logger.Warn("服务端错误: %v", data)
			} else if event == "started" || event == "stopped" {
				a.logger.Info("服务端%s，端口 %s (%s)", map[string]string{"started": "已启动", "stopped": "已停止"}[event], inst.Port, inst.Protocol)
			}
			a.hub.broadcast("server_status", inst)
		}
	}

	a.manager.OnTransferBytes = func(_ *network.TransferInstance, n int64) {
		// 转发：从一端收到 n 字节并发往另一端
		a.stats.RecordReceived(n)
		a.stats.RecordSent(n)
	}

	a.manager.OnTransferEvent = func(inst *network.TransferInstance, event string, data interface{}) {
		switch event {
		case "conn_opened":
			a.stats.RecordConnection()
			a.transfersDirty.Store(true)
		case "conn_closed":
			a.stats.RecordDisconnection()
			a.transfersDirty.Store(true)
		case "conn_error":
			a.pushNotice("warn", "transfer", "transfer:"+inst.ID, fmt.Sprint(data))
		case "error":
			a.logger.Warn("转发 %s 启动失败: %v", inst.Name, data)
			a.pushNotice("error", "transfer", "transfer-fatal:"+inst.ID, fmt.Sprintf("转发「%s」出错: %v", inst.Name, data))
			a.transfersDirty.Store(true)
		default: // created / updated / started / stopped / deleted
			a.transfersDirty.Store(true)
		}
	}
}
