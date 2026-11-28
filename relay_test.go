package main

// relay_test.go — HTTP 中继集成测试：httptest 起 hub + 假 agent 连 /tunnel，
// 覆盖 api/port 路由分派、req/res 全链路、头过滤与注入、err 码映射、超时、
// body 上限、字面路由优先（mux 具体度）。

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// startTestHub 起一个带假配置的 hub；cfg 传 nil 用缺省测试配置。
func startTestHub(t *testing.T, cfg *Config) (*httptest.Server, *Hub) {
	t.Helper()
	if cfg == nil {
		cfg = &Config{
			MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20,
			Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second,
		}
	}
	h := &Hub{cfg: cfg, registry: NewRegistry(cfg.MaxAgents)}
	srv := httptest.NewServer(buildMux(h))
	t.Cleanup(srv.Close)
	return srv, h
}

// dialFakeAgent 模拟 agent 连 /tunnel 注册并断言 ack（根路径形态）。
func dialFakeAgent(t *testing.T, srvURL, kname, version string, ports []int) *websocket.Conn {
	t.Helper()
	conn, _ := dialFakeAgentAt(t, srvURL, "", kname, version, ports)
	return conn
}

// dialFakeAgentAt 同 dialFakeAgent，pathPrefix 传 hub 路由前缀（如 "/hide1"，空=根路径）；
// 可变参 publicURL 非空时注册帧携带 public_url 字段（0.6.6 续批公网基址修正值）；
// 返回隧道连接与 ack 携带的 url（公网基址 + 前缀 + KNAME）。
func dialFakeAgentAt(t *testing.T, srvURL, pathPrefix, kname, version string, ports []int, publicURL ...string) (*websocket.Conn, string) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(srvURL, "http") + pathPrefix + "/tunnel"
	conn, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	reg := map[string]any{"t": "register", "v": 1, "kname": kname, "version": version, "ports": ports}
	if len(publicURL) > 0 && publicURL[0] != "" {
		reg["public_url"] = publicURL[0]
	}
	if err := conn.WriteJSON(reg); err != nil {
		t.Fatalf("send register: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var ack frame
	if err := conn.ReadJSON(&ack); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	if !ack.OK {
		t.Fatalf("register ack 失败: code=%s msg=%s", ack.Code, ack.Message)
	}
	return conn, ack.URL
}

// readTunnelFrame 读一帧（带超时）。
func readTunnelFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) *frame {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(timeout))
	var f frame
	if err := conn.ReadJSON(&f); err != nil {
		t.Fatalf("read tunnel frame: %v", err)
	}
	return &f
}

func TestRelayAPIRoundTrip(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", []int{7788})

	type result struct {
		resp *http.Response
		body string
	}
	done := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest("GET", srv.URL+"/demo1/api/baseinfo", nil)
		req.Header.Set("X-Kisama-Hub-Orig-Path", "/forged") // 外部注入必须被剥
		req.Header.Set("X-Nonce", "n1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- result{nil, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp, string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if f.T != "req" || f.Mode != "api" || f.Method != "GET" || f.Path != "/api/baseinfo" {
		t.Fatalf("agent 收到的 req 帧不符: %+v", f)
	}
	if _, ok := f.Headers["x-forwarded-for"]; !ok {
		t.Errorf("hub 必须注入 x-forwarded-for: %v", f.Headers)
	}
	if _, ok := f.Headers["x-kisama-hub-orig-path"]; ok {
		t.Errorf("内部注入头必须被剥除: %v", f.Headers)
	}
	if f.Headers["x-nonce"] != "n1" {
		t.Errorf("业务头应透传: %v", f.Headers)
	}

	resBody := base64.StdEncoding.EncodeToString([]byte(`{"ok":1}`))
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers": map[string]string{"Content-Type": "application/json", "X-Encrypted": "true"},
		"body_b64": resBody,
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}

	r := <-done
	if r.resp == nil {
		t.Fatalf("HTTP 请求失败: %s", r.body)
	}
	defer r.resp.Body.Close()
	if r.resp.StatusCode != 200 {
		t.Errorf("status = %d, want 200", r.resp.StatusCode)
	}
	if r.resp.Header.Get("X-Encrypted") != "true" || r.resp.Header.Get("Content-Type") != "application/json" {
		t.Errorf("响应头透传失败: %v", r.resp.Header)
	}
	if r.body != `{"ok":1}` {
		t.Errorf("body = %q", r.body)
	}
}

func TestRelayPortModeRoundTrip(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", []int{7788})

	type result struct {
		status int
		body   string
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get(srv.URL + "/demo1/7788/dir/page.html?q=1&r=2")
		if err != nil {
			done <- result{-1, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp.StatusCode, string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if f.T != "req" || f.Mode != "port" || f.Port != 7788 || f.Path != "/dir/page.html" || f.Query != "q=1&r=2" {
		t.Fatalf("端口反代 req 帧不符: %+v", f)
	}
	resBody := base64.StdEncoding.EncodeToString([]byte("<h1>page</h1>"))
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers": map[string]string{"Content-Type": "text/html"}, "body_b64": resBody,
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}
	r := <-done
	if r.status != 200 || r.body != "<h1>page</h1>" {
		t.Errorf("port 反代结果不符: %d %q", r.status, r.body)
	}
}

func TestRelayPortNotAllowedMapping(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	type result struct {
		status int
		body   string
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get(srv.URL + "/demo1/9999/x")
		if err != nil {
			done <- result{-1, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp.StatusCode, string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if err := agent.WriteJSON(map[string]any{
		"t": "err", "id": f.ID, "code": "port_not_allowed", "message": "KHUB_PORTS 未放行 9999",
	}); err != nil {
		t.Fatalf("send err: %v", err)
	}
	r := <-done
	if r.status != 403 {
		t.Errorf("port_not_allowed 应映射 403, got %d", r.status)
	}
	if !strings.Contains(r.body, "port_not_allowed") {
		t.Errorf("错误体应含 code: %q", r.body)
	}
}

func TestRelayTimeout(t *testing.T) {
	srv, _ := startTestHub(t, &Config{MaxAgents: 8, RelayTimeout: 300 * time.Millisecond, MaxBody: 1 << 20, Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second})
	dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil) // 注册后故意不回 res

	resp, err := http.Get(srv.URL + "/demo1/api/baseinfo")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 504 {
		t.Errorf("不响应的 agent 应得到 504, got %d", resp.StatusCode)
	}
}

func TestRelayUnknownAgentAndInvalidPort(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	if resp, _ := http.Get(srv.URL + "/nope/api/baseinfo"); resp.StatusCode != 404 {
		t.Errorf("未注册 KNAME 应 404, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp, _ := http.Get(srv.URL + "/demo1/abc/x"); resp.StatusCode != 404 {
		t.Errorf("非数字端口段应 404, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp, _ := http.Get(srv.URL + "/demo1/70000/x"); resp.StatusCode != 404 {
		t.Errorf("越界端口应 404, got %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}

func TestRelayBodyLimit(t *testing.T) {
	srv, _ := startTestHub(t, &Config{MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 16, Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second})
	dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", nil)

	resp, err := http.Post(srv.URL+"/demo1/api/exec", "application/json", strings.NewReader(strings.Repeat("x", 100)))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 413 {
		t.Errorf("超限 body 应 413, got %d", resp.StatusCode)
	}
}

func TestMuxPrecedenceLiteralWins(t *testing.T) {
	// hub 自有字面路由必须优先于 kname 通配：/api/agents 永远是 hub JSON，
	// 即便有人试图注册名为 api 的 agent（注册侧保留名也会拒绝，双保险）。
	srv, _ := startTestHub(t, nil)
	resp, err := http.Get(srv.URL + "/api/agents")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Count != 0 {
		t.Errorf("初始 count 应为 0, got %d", out.Count)
	}
}

func TestAgentsJSONFields(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", []int{7788})

	resp, err := http.Get(srv.URL + "/api/agents")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	var out struct {
		Count  int `json:"count"`
		Agents []struct {
			KName      string `json:"kname"`
			Version    string `json:"version"`
			Ports      []int  `json:"ports"`
			RelayCount int64  `json:"relay_count"`
			URL        string `json:"url"`
		} `json:"agents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Count != 1 || len(out.Agents) != 1 {
		t.Fatalf("count 应为 1: %+v", out)
	}
	a := out.Agents[0]
	if a.KName != "demo1" || a.Version != "0.6.5-python" || len(a.Ports) != 1 || a.Ports[0] != 7788 {
		t.Errorf("agent 元数据不符: %+v", a)
	}
	if !strings.HasSuffix(a.URL, "/demo1") {
		t.Errorf("url 应为公网中继地址: %q", a.URL)
	}
	_ = hub
}
