package main

// wsrelay_test.go — 终端 WS 中继集成测试：升级 → ws_open/ws_ack → ws_data 双向
// （binary/text 保真）→ ws_close 联动；ack 失败关闭码 3001；隧道断开 1011。

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dialWSClient(t *testing.T, url string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	return websocket.DefaultDialer.Dial(url, nil)
}

func TestWSTerminalRoundTrip(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	client, _, err := dialWSClient(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/demo1/api/ws/terminal?request_id=req-1&token=abc")
	if err != nil {
		t.Fatalf("client dial ws: %v", err)
	}
	defer client.Close()

	// 1. agent 收到 ws_open（path 保留 /api/ws/ 前缀 + query 原样透传）
	f := readTunnelFrame(t, agent, 3*time.Second)
	if f.T != "ws_open" || f.Path != "/api/ws/terminal" || f.Query != "request_id=req-1&token=abc" {
		t.Fatalf("ws_open 帧不符: %+v", f)
	}

	// 2. agent ack 成功
	if err := agent.WriteJSON(map[string]any{"t": "ws_ack", "id": f.ID, "ok": true}); err != nil {
		t.Fatalf("send ws_ack: %v", err)
	}

	// 3. 客户端 → agent（text 保真）
	if err := client.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatalf("client send: %v", err)
	}
	d := readTunnelFrame(t, agent, 3*time.Second)
	if d.T != "ws_data" || d.BT != "txt" || d.DataB64 != base64.StdEncoding.EncodeToString([]byte("hello")) {
		t.Fatalf("上行 ws_data 不符: %+v", d)
	}

	// 4. agent → 客户端（binary 保真）
	if err := agent.WriteJSON(map[string]any{
		"t": "ws_data", "id": f.ID, "bt": "bin",
		"data_b64": base64.StdEncoding.EncodeToString([]byte("world")),
	}); err != nil {
		t.Fatalf("send ws_data: %v", err)
	}
	mt, data, err := client.ReadMessage()
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	if mt != websocket.BinaryMessage || string(data) != "world" {
		t.Errorf("下行数据不符: mt=%d data=%q", mt, data)
	}

	// 5. agent 主动关闭 → 客户端收到 close 1000
	if err := agent.WriteJSON(map[string]any{"t": "ws_close", "id": f.ID, "ws_code": 1000, "reason": "bye"}); err != nil {
		t.Fatalf("send ws_close: %v", err)
	}
	_, _, err = client.ReadMessage()
	ce, ok := err.(*websocket.CloseError)
	if !ok || ce.Code != 1000 {
		t.Errorf("客户端应收到 close 1000, got %v", err)
	}
}

func TestWSAckFailClosesClient(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	client, _, err := dialWSClient(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/demo1/api/ws/terminal?request_id=r")
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer client.Close()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if err := agent.WriteJSON(map[string]any{"t": "ws_ack", "id": f.ID, "ok": false, "message": "dial refused"}); err != nil {
		t.Fatalf("send ws_ack: %v", err)
	}
	_, _, err = client.ReadMessage()
	ce, ok := err.(*websocket.CloseError)
	if !ok || ce.Code != 3001 {
		t.Errorf("ack 失败应使客户端收到 close 3001, got %v", err)
	}
}

func TestWSUnknownAgentNotUpgraded(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	_, resp, err := dialWSClient(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/nope/api/ws/terminal")
	if err == nil {
		t.Fatal("无 agent 的 WS 连接应被拒绝")
	}
	if resp == nil || resp.StatusCode != 404 {
		t.Errorf("升级前拒绝应返回 HTTP 404, got %v", resp)
	}
}

func TestWSTunnelDisconnectClosesStreams(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	client, _, err := dialWSClient(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/demo1/api/ws/terminal?request_id=r")
	if err != nil {
		t.Fatalf("client dial: %v", err)
	}
	defer client.Close()
	f := readTunnelFrame(t, agent, 3*time.Second) // ws_open，不 ack
	_ = f

	// 隧道断开（模拟 agent 进程死亡）→ 客户端流以 1011 关闭
	agent.Close()
	client.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, _, err = client.ReadMessage()
	ce, ok := err.(*websocket.CloseError)
	if !ok || ce.Code != 1011 {
		t.Errorf("隧道断开后客户端应收到 close 1011, got %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for hub.registry.Count() > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if hub.registry.Count() != 0 {
		t.Error("隧道断开后 agent 应被注销")
	}
}

func TestHeartbeatTimeoutUnregisters(t *testing.T) {
	srv, hub := startTestHub(t, &Config{MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20, Heartbeat: 300 * time.Millisecond, WSIdle: 2 * time.Second})
	dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil) // 注册后不发心跳

	deadline := time.Now().Add(3 * time.Second)
	for hub.registry.Count() > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if hub.registry.Count() != 0 {
		t.Error("心跳超时后 agent 应被注销")
	}
}

func TestWSPortRelayRoundTrip(t *testing.T) {
	// 端口反代 WS 透传全链 (0.6.6 续批): 客户端 → hub(/demo1/7788/*) → agent 隧道 →
	// agent 回环拨 127.0.0.1:7788 echo 服务 → 双向保真。模拟 agent 端的透传行为。
	echoUp := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := echoUp.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			mt, m, e := c.ReadMessage()
			if e != nil {
				return
			}
			_ = c.WriteMessage(mt, append([]byte("echo:"), m...))
		}
	}))
	defer echoSrv.Close()

	srv, hub := startTestHub(t, &Config{MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20,
		Heartbeat: 10 * time.Second, WSIdle: 10 * time.Second})
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	// 模拟 agent 端: 收 ws_open(port=7788) → ack → 拨 echo → 双向透传
	go func() {
		for {
			agent.SetReadDeadline(time.Now().Add(20 * time.Second))
			var f frame
			if err := agent.ReadJSON(&f); err != nil {
				return
			}
			switch f.T {
			case "ping":
				_ = agent.WriteJSON(map[string]any{"t": "pong"})
			case "ws_open":
				_ = agent.WriteJSON(map[string]any{"t": "ws_ack", "id": f.ID, "ok": true})
				c2, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(echoSrv.URL, "http")+"/echo", nil)
				if err != nil {
					return
				}
				go func() {
					for {
						_, m, e := c2.ReadMessage()
						if e != nil {
							return
						}
						_ = agent.WriteJSON(map[string]any{"t": "ws_data", "id": f.ID, "bt": "bin",
							"data_b64": base64.StdEncoding.EncodeToString(m)})
					}
				}()
				for {
					agent.SetReadDeadline(time.Now().Add(20 * time.Second))
					var df frame
					if err := agent.ReadJSON(&df); err != nil {
						return
					}
					if df.T == "ws_data" && df.ID == f.ID {
						d, _ := base64.StdEncoding.DecodeString(df.DataB64)
						_ = c2.WriteMessage(websocket.BinaryMessage, d)
					} else if df.T == "ws_close" && df.ID == f.ID {
						return
					}
				}
			}
		}
	}()

	client, _, err := dialWSClient(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/demo1/7788/echo-path")
	if err != nil {
		t.Fatalf("client dial port-ws: %v", err)
	}
	defer client.Close()
	if err := client.WriteMessage(websocket.BinaryMessage, []byte("hello-port")); err != nil {
		t.Fatalf("client send: %v", err)
	}
	client.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err := client.ReadMessage()
	if err != nil {
		t.Fatalf("client read: %v", err)
	}
	if string(data) != "echo:hello-port" {
		t.Errorf("端口反代 WS 回显不符: %q", data)
	}
	client.WriteMessage(websocket.TextMessage, []byte("text-frame"))
	client.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, data, err = client.ReadMessage()
	if err != nil || string(data) != "echo:text-frame" {
		t.Errorf("text 帧回显不符: err=%v data=%q", err, data)
	}
	_ = hub
}


func TestHeartbeatKeepsAlive(t *testing.T) {
	srv, hub := startTestHub(t, &Config{MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20, Heartbeat: 800 * time.Millisecond, WSIdle: 2 * time.Second})
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
				_ = agent.WriteJSON(map[string]any{"t": "ping"})
			}
		}
	}()

	time.Sleep(1500 * time.Millisecond)
	if hub.registry.Count() != 1 {
		t.Error("持续心跳下 agent 应保持在线")
	}
}
