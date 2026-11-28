package main

// wsrelay.go — 终端 WS 中继：/{KNAME}/api/ws/* 的 WebSocket 帧级多路复用。
//
// 客户端升级后 hub 立即分配流 ID 发 ws_open；agent 拨本地 ws://127.0.0.1:PORT 同路径
// （Noise 握手/降级令牌字节级透传，端到端加密不变）。双向数据走 ws_data（binary/text
// 保真），任一侧关闭联动 ws_close。hub 对客户端 ping/pong 由 gorilla 默认 handler 自答，
// 不上隧道。流级空闲超时 HUB_WS_IDLE_TIMEOUT（任何帧重置）。

import (
	"encoding/base64"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

type bufferedClientFrame struct {
	msgType int
	data    []byte
}

type wsStream struct {
	id        int64
	agent     *Agent
	client    *websocket.Conn
	idle      time.Duration // 流级空闲超时（HUB_WS_IDLE_TIMEOUT），任何双向活动重置
	clientMu  sync.Mutex
	closeOnce sync.Once

	// 🛡️ ack 前缓冲: agent 侧回环拨号完成（ws_ack ok:true）前到达的客户端帧必须缓冲——
	// agent 的本地 WS 握手仍在 CONNECTING，提前下发会被其丢弃（Noise msg1 丢失 → 会话静默挂死）
	acked   atomic.Bool
	ackMu   sync.Mutex
	pending []bufferedClientFrame
}

func (s *wsStream) writeClient(msgType int, data []byte) error {
	s.clientMu.Lock()
	defer s.clientMu.Unlock()
	_ = s.client.SetWriteDeadline(time.Now().Add(10 * time.Second))
	// 下行活动同样重置读侧空闲判定（双向任一活动即续期）
	_ = s.client.SetReadDeadline(time.Now().Add(s.idle))
	return s.client.WriteMessage(msgType, data)
}

// closeClient 幂等关闭客户端 WS（先发 close frame 再 Close）。
// close 帧负载上限 125 字节（RFC 6455 控制帧）：code 2 字节 + reason ≤120，超长截断
// （gorilla 对超长 close payload 直接拒发 invalid control frame —— agent 拨号失败的
// 错误消息可能携带完整回环 URL，截断是唯一出口；截断点修 UTF-8 边界）。
func (s *wsStream) closeClient(code int, reason string) {
	s.closeOnce.Do(func() {
		if len(reason) > 120 {
			reason = reason[:120]
			for len(reason) > 0 && !utf8.ValidString(reason) {
				reason = reason[:len(reason)-1]
			}
		}
		s.clientMu.Lock()
		_ = s.client.SetWriteDeadline(time.Now().Add(5 * time.Second))
		err := s.client.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(code, reason), time.Now().Add(5*time.Second))
		s.clientMu.Unlock()
		if err != nil {
			log.Printf("[wsrelay] close frame 写入失败 (stream=%d code=%d): %v", s.id, code, err)
		}
		_ = s.client.Close()
	})
}

// handleWSRelay 处理 GET /{kname}/api/ws/{rest...}。
func (h *Hub) handleWSRelay(w http.ResponseWriter, r *http.Request) {
	ag := h.registry.Get(r.PathValue("kname"))
	if ag == nil {
		httpError(w, http.StatusNotFound, "unknown_agent", "该 KNAME 当前无注册 agent")
		return
	}
	rest := r.PathValue("rest")
	h.startWSStream(w, r, ag, "/api/ws/"+rest, 0)
}

// startWSStream 统一建立终端/端口反代 WS 流：升级客户端、下发 ws_open、启动读泵。
// port=0 → api 模式（agent 回环自身 /api/ws/*）；port>0 → 端口反代模式（agent 回环
// 127.0.0.1:port，白名单由 agent 侧 KHUB_PORTS 校验，拒绝时经 ws_ack 失败 → close 3001）。
func (h *Hub) startWSStream(w http.ResponseWriter, r *http.Request, ag *Agent, path string, port int) {
	clientConn, err := clientWSUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade 失败时已写 HTTP 错误响应
	}
	id := nextFrameID()
	s := &wsStream{id: id, agent: ag, client: clientConn, idle: h.cfg.WSIdle}
	ag.addStream(s)

	headers := filterRequestHeaders(r.Header)
	headers["x-forwarded-for"] = clientIP(r)
	payload := map[string]any{
		"t": "ws_open", "id": id, "path": path, "query": r.URL.RawQuery, "headers": headers,
	}
	if port > 0 {
		payload["port"] = port
	}
	err = ag.send(payload)
	if err != nil {
		ag.takeStream(id)
		s.closeClient(1011, "hub tunnel send failed")
		return
	}
	if port > 0 {
		log.Printf("[wsrelay] ws_open 已下发 stream=%d agent=%s path=%s port=%d (端口反代 WS)", id, ag.KName, path, port)
	} else {
		log.Printf("[wsrelay] ws_open 已下发 stream=%d agent=%s path=%s", id, ag.KName, path)
	}
	h.pumpClientWS(s)
}

// pumpClientWS 客户端→agent 方向读泵（每流一个 goroutine）。
func (h *Hub) pumpClientWS(s *wsStream) {
	defer func() {
		// 流收尾：通知 agent 侧关闭 + 关客户端（均幂等）
		if s.agent.getStream(s.id) == s {
			s.agent.takeStream(s.id)
		}
		_ = s.agent.send(map[string]any{"t": "ws_close", "id": s.id, "code": 1005, "reason": "client disconnected"})
		s.closeClient(1000, "")
	}()
	for {
		_ = s.client.SetReadDeadline(time.Now().Add(h.cfg.WSIdle))
		msgType, data, err := s.client.ReadMessage()
		if err != nil {
			code, reason := 1005, "client disconnected"
			if ce, ok := err.(*websocket.CloseError); ok {
				code, reason = ce.Code, ce.Text
			}
			_ = s.agent.send(map[string]any{"t": "ws_close", "id": s.id, "ws_code": code, "reason": reason})
			return
		}
		// ack 前缓冲客户端帧（deliverWSAck 收到 ok:true 后由本循环 flush，保持顺序）
		s.ackMu.Lock()
		if !s.acked.Load() {
			s.pending = append(s.pending, bufferedClientFrame{msgType: msgType, data: append([]byte(nil), data...)})
			s.ackMu.Unlock()
			continue
		}
		s.ackMu.Unlock()
		s.forwardToAgent(msgType, data)
	}
}

// forwardToAgent 把一帧客户端数据打包 ws_data 写入隧道。
func (s *wsStream) forwardToAgent(msgType int, data []byte) {
	bt := "txt"
	if msgType == websocket.BinaryMessage {
		bt = "bin"
	}
	if err := s.agent.send(map[string]any{
		"t": "ws_data", "id": s.id, "bt": bt, "data_b64": base64.StdEncoding.EncodeToString(data),
	}); err != nil {
		// 隧道写失败，隧道读循环会统一收尾
	}
}

// ---- 以下三个 deliver 由隧道读循环（单 goroutine）串行调用 ----

func (h *Hub) deliverWSAck(ag *Agent, f *frame) {
	if f.OK {
		// 流就绪: 置 acked 并主动 flush 缓冲帧（仅靠"下一客户端帧触发 flush"会在
		// "客户端发完即等响应"的场景死锁——msg1 缓冲后客户端在等 msg2 不再发帧）
		// 顺序论证: 缓冲帧(msg1)物理上先于 ack 后的新帧(msg3 依赖 agent 对 msg1 的响应 msg2),
		// flush 与 pump 新帧并发经 agent.send 的 writeMu 串行写隧道, 不产生协议乱序
		s := ag.getStream(f.ID)
		if s != nil {
			s.ackMu.Lock()
			s.acked.Store(true)
			pending := s.pending
			s.pending = nil
			s.ackMu.Unlock()
			for _, bf := range pending {
				s.forwardToAgent(bf.msgType, bf.data)
			}
		}
		return
	}
	msg := f.Message
	if msg == "" {
		msg = "agent dial failed"
	}
	if s := ag.takeStream(f.ID); s != nil {
		s.closeClient(3001, msg)
	}
}

func (h *Hub) deliverWSData(ag *Agent, f *frame) {
	s := ag.getStream(f.ID)
	if s == nil {
		return
	}
	data, err := base64.StdEncoding.DecodeString(f.DataB64)
	if err != nil {
		return
	}
	msgType := websocket.TextMessage
	if f.BT == "bin" {
		msgType = websocket.BinaryMessage
	}
	_ = s.writeClient(msgType, data)
}

func (h *Hub) deliverWSClose(ag *Agent, f *frame) {
	if s := ag.takeStream(f.ID); s != nil {
		code := f.WSCode
		if code == 0 {
			code = 1000
		}
		s.closeClient(code, f.Reason)
	}
}
