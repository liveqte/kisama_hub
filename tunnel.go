package main

// tunnel.go — WS /tunnel：agent 唯一入口。首帧注册 → ack → 帧读循环。
//
// 读循环职责：心跳（任何帧重置读 deadline）、ping→pong、
// res/err → 唤醒在途 HTTP 中继、ws_ack/ws_data/ws_close → 转交对应终端流。
// 读循环退出（超时/网络错误）→ 注销 + 失败全部在途中继 + 关闭全部终端流。

import (
	"encoding/json"
	"log"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// tunnelUpgrader 用于 agent 隧道；clientWSUpgrader 用于终端客户端升级。
// 公开服务不校验 Origin：终端安全边界由 agent 端 Noise 握手/降级令牌与 API 验签保证
// （docs/SECURITY-AUDIT.md 设计特性记录）。
var (
	tunnelUpgrader = websocket.Upgrader{ReadBufferSize: 64 * 1024, WriteBufferSize: 64 * 1024, CheckOrigin: func(*http.Request) bool { return true }}
	clientWSUpgrader = websocket.Upgrader{ReadBufferSize: 64 * 1024, WriteBufferSize: 64 * 1024, CheckOrigin: func(*http.Request) bool { return true }}
)

var frameIDGen atomic.Int64

func nextFrameID() int64 { return frameIDGen.Add(1) }

// Hub 聚合配置与注册表，全部 handler 共用。
type Hub struct {
	cfg      *Config
	registry *Registry
}

func (h *Hub) serveTunnel(w http.ResponseWriter, r *http.Request) {
	conn, err := tunnelUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 失败时已写 HTTP 错误响应
	}
	defer conn.Close()
	h.serveTunnelConn(conn, r)
}

func (h *Hub) serveTunnelConn(conn *websocket.Conn, r *http.Request) {
	// 1. 首帧必须 register
	conn.SetReadDeadline(time.Now().Add(h.cfg.Heartbeat))
	_, data, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var f frame
	if jsonErr := json.Unmarshal(data, &f); jsonErr != nil || f.T != "register" {
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": "invalid_frame", "message": "first frame must be {t:\"register\"}"})
		return
	}
	name, nameErr := ValidateKName(f.KName)
	if nameErr != "" {
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": "invalid_name", "message": nameErr})
		return
	}
	if f.V != 1 {
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": "invalid_version", "message": "unsupported protocol version, want v=1"})
		return
	}
	// public_url 可选字段（agent 上报的公网基址修正值）：非法即拒绝注册，错误立即可见
	// （合法但为空 = 未上报，条目回落 hub 全局推导）
	publicURL, pubErr := ValidatePublicURL(f.PublicURL)
	if pubErr != "" {
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": "invalid_public_url", "message": pubErr})
		return
	}
	// group 可选字段（节点分组，0.6.10 起）：同 public_url 策略，非法即拒（agent 端已在配置层
	// 告警回退，正常运维不会命中；合法空 = 根组）
	group, groupErr := ValidateGroup(f.Group)
	if groupErr != "" {
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": "invalid_group", "message": groupErr})
		return
	}
	code, ag := h.registry.Register(name, f.Version, f.Ports, publicURL, group, conn)
	if code != "" {
		msg := map[string]string{
			"name_taken": "KNAME 已被活跃连接占用",
			"full":       "hub 注册容量已满",
		}[code]
		sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": false, "code": code, "message": msg})
		return
	}

	// 2. 注册成功：收尾例程 = 注销 + 失败全部在途中继 + 关闭全部终端流
	defer h.registry.Remove(name, conn)
	defer ag.failAllPending()
	defer ag.closeAllStreams()

	sendTunnelFrame(conn, map[string]any{"t": "ack", "ok": true, "kname": name, "url": agentBaseURL(h, r, ag) + "/" + name})
	log.Printf("[tunnel] agent 注册: %s version=%s ports=%v public_url=%q group=%q 远端=%s", name, f.Version, f.Ports, publicURL, group, clientIP(r))

	// 3. 帧读循环（单 goroutine 串行消费，天然避免下行帧乱序）
	var readErr error
	for {
		conn.SetReadDeadline(time.Now().Add(h.cfg.Heartbeat))
		_, data, err := conn.ReadMessage()
		if err != nil {
			readErr = err
			break
		}
		ag.touch()
		var f frame
		if jsonErr := json.Unmarshal(data, &f); jsonErr != nil {
			continue // 坏帧忽略，不断连
		}
		switch f.T {
		case "ping":
			_ = ag.send(map[string]any{"t": "pong"})
		case "pong":
			// 容忍（协议上 hub 不主动 ping agent）
		case "res", "err":
			if ch, ok := ag.takePending(f.ID); ok {
				select {
				case ch <- &f:
				default:
				}
			}
		case "ws_ack":
			h.deliverWSAck(ag, &f)
		case "ws_data":
			h.deliverWSData(ag, &f)
		case "ws_close":
			h.deliverWSClose(ag, &f)
		default:
			// 未知帧类型忽略（向前兼容）
		}
	}
	log.Printf("[tunnel] agent 断开: %s (%v)", name, readErr)
}

// sendTunnelFrame 注册完成前（尚无 Agent 包装）直接写裸 conn。
func sendTunnelFrame(conn *websocket.Conn, payload map[string]any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = conn.WriteMessage(websocket.TextMessage, data)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
