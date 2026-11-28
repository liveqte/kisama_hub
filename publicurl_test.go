package main

// publicurl_test.go — agent 注册帧 public_url 可选字段（0.6.6 续批，公网基址修正值）：
// ValidatePublicURL 校验契约、invalid_public_url 拒绝、上报值驱动订阅/页面/ack url、
// 优先级矩阵（agent 上报 > HUB_PUBLIC_URL > 请求推导）与 HUB_BASE_PATH 交互
// （上报值须以 /<前缀> 结尾才原样使用，否则回落 hub 推导）。协议契约见 docs/API.MD 19.4/19.7。

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestValidatePublicURL(t *testing.T) {
	valid := map[string]string{ // 输入 → 归一化
		"https://pub.test":       "https://pub.test",
		"http://pub.test:9000":   "http://pub.test:9000",
		"https://gw.test/hub/":   "https://gw.test/hub",
		"https://gw.test/hub///": "https://gw.test/hub",
		"  https://pub.test  ":   "https://pub.test",
		"":                       "", // 未上报 = 合法缺省
		"   ":                    "",
	}
	for in, want := range valid {
		got, err := ValidatePublicURL(in)
		if err != "" || got != want {
			t.Errorf("ValidatePublicURL(%q) = (%q,%q), want (%q,<nil>)", in, got, err, want)
		}
	}
	// "https://" 剥尾斜杠后为 "https:"（scheme 后无 host）→ 拒绝而非归一化为空
	if got, err := ValidatePublicURL("https://"); err == "" {
		t.Errorf("ValidatePublicURL(%q) 应拒绝, got %q", "https://", got)
	}
	invalid := []string{
		"ftp://pub.test", "javascript:alert(1)", "data:text/html,x", "pub.test",
		"https://pu b.test", "https://" + strings.Repeat("a", 600) + ".test",
	}
	for _, in := range invalid {
		if got, err := ValidatePublicURL(in); err == "" {
			t.Errorf("ValidatePublicURL(%q) 应拒绝, got %q", in, got)
		}
	}
}

// dialFakeAgentRaw 模拟 agent 发送任意注册帧（不走 dialFakeAgentAt 的成功断言路径），
// 返回 ack 帧——invalid_public_url 拒绝路径专用。
func dialFakeAgentRaw(t *testing.T, srvURL string, reg map[string]any) *frame {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srvURL, "http")+"/tunnel", nil)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.WriteJSON(reg); err != nil {
		t.Fatalf("send register: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var ack frame
	if err := conn.ReadJSON(&ack); err != nil {
		t.Fatalf("read ack: %v", err)
	}
	return &ack
}

func TestPublicURLInvalidRejected(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	ack := dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "bad1", "version": "v", "public_url": "javascript:alert(1)",
	})
	if ack.OK || ack.Code != "invalid_public_url" {
		t.Errorf("非法 public_url 应 ack invalid_public_url, got ok=%v code=%q msg=%q", ack.OK, ack.Code, ack.Message)
	}
	if hub.registry.Count() != 0 {
		t.Error("被拒注册不应进入注册表")
	}
	// 合法值含路径前缀 → 正常注册
	ack2 := dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "ok1", "version": "v", "public_url": "https://pub.test/hub/",
	})
	if !ack2.OK {
		t.Fatalf("带尾斜杠的合法上报应注册成功: code=%q msg=%q", ack2.Code, ack2.Message)
	}
	if ack2.URL != "https://pub.test/hub/ok1" {
		t.Errorf("ack url 应为归一化上报值 + KNAME: got %q", ack2.URL)
	}
}

func TestPublicURLDrivesURLs(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	const pub = "https://pub.test/hub"
	agentConn, _ := dialFakeAgentAt(t, srv.URL, "", "demo1", "0.6.5-python", []int{7788}, pub)

	// 1. /api/agents: url 用上报值 + public_url 字段可见
	resp, err := httpGet(srv.URL + "/api/agents")
	if err != nil {
		t.Fatalf("get /api/agents: %v", err)
	}
	var payload struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal([]byte(resp), &payload); err != nil {
		t.Fatalf("decode agents: %v", err)
	}
	if len(payload.Agents) != 1 {
		t.Fatalf("应有一个 agent: %v", payload)
	}
	a := payload.Agents[0]
	if a["url"] != pub+"/demo1" {
		t.Errorf("url 应用上报值: got %v", a["url"])
	}
	if a["public_url"] != pub {
		t.Errorf("public_url 字段应输出: got %v", a["public_url"])
	}

	// 2. /sub 文本: domain 编码自上报值
	text, err := httpGet(srv.URL + "/sub")
	if err != nil {
		t.Fatalf("get /sub: %v", err)
	}
	if !strings.Contains(text, "pub.test") || !strings.Contains(text, "hub%2Fdemo1") {
		t.Errorf("订阅链接应用上报基址: %q", text)
	}

	// 3. /sub?format=json: domain 用上报值
	jresp, err := httpGet(srv.URL + "/sub?format=json")
	if err != nil {
		t.Fatalf("get /sub?format=json: %v", err)
	}
	var export struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(jresp), &export); err != nil {
		t.Fatalf("decode sub json: %v", err)
	}
	if len(export.Nodes) != 1 || export.Nodes[0]["domain"] != pub+"/demo1" {
		t.Errorf("json domain 应用上报基址: %v", export.Nodes)
	}

	hub.registry.Remove("demo1", agentConn)
}

func TestPublicURLPrecedence(t *testing.T) {
	// 矩阵: agent 上报 > HUB_PUBLIC_URL > 请求推导
	srv, _ := startTestHub(t, &Config{
		MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20,
		Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second,
		PublicURL: "https://hub-global.test",
	})
	// agent 未上报 → 用 HUB_PUBLIC_URL
	_, urlNoReport := dialFakeAgentAt(t, srv.URL, "", "no1", "v", nil)
	if urlNoReport != "https://hub-global.test/no1" {
		t.Errorf("未上报应回落 HUB_PUBLIC_URL: got %q", urlNoReport)
	}
	// agent 上报 → 上报值压过 HUB_PUBLIC_URL
	_, urlReported := dialFakeAgentAt(t, srv.URL, "", "yes1", "v", nil, "https://pub.test/override")
	if urlReported != "https://pub.test/override/yes1" {
		t.Errorf("上报值应优先于 HUB_PUBLIC_URL: got %q", urlReported)
	}
}

func TestPublicURLBasePathInteraction(t *testing.T) {
	// HUB_BASE_PATH 非空时，上报值须以 "/<前缀>" 结尾才原样使用；
	// 否则视为 agent 只知道 hub 根地址（根 /tunnel 接入的缺省上报形态），
	// 回落 hub 推导（含前缀）——避免 /sub、/agents 页生成缺前缀的坏链接。
	srv, _ := startTestHub(t, &Config{
		MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20,
		Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second, BasePath: "hide1",
	})
	derived := "http://" + srv.Listener.Addr().String() + "/hide1"
	_, urlReported := dialFakeAgentAt(t, srv.URL, "/hide1", "p1", "v", nil, "https://pub.test/hub")
	if urlReported != derived+"/p1" {
		t.Errorf("不含前缀的上报值应回落 hub 推导: got %q", urlReported)
	}
	_, urlPrefixed := dialFakeAgentAt(t, srv.URL, "/hide1", "p2", "v", nil, "https://pub.test/hide1")
	if urlPrefixed != "https://pub.test/hide1/p2" {
		t.Errorf("带前缀上报值应原样使用: got %q", urlPrefixed)
	}
	_, urlDerived := dialFakeAgentAt(t, srv.URL, "/hide1", "p3", "v", nil)
	if urlDerived != derived+"/p3" {
		t.Errorf("未上报仍按 hub 推导 (含 BasePath): got %q", urlDerived)
	}
	// 仅字符串前缀相近（hide10）不算匹配，同样回落
	_, urlNear := dialFakeAgentAt(t, srv.URL, "/hide1", "p4", "v", nil, "https://pub.test/hide10")
	if urlNear != derived+"/p4" {
		t.Errorf("近似前缀不应视为匹配: got %q", urlNear)
	}
	// 带 query/fragment 的上报值不能作为可拼接基址，回落
	_, urlQuery := dialFakeAgentAt(t, srv.URL, "/hide1", "p5", "v", nil, "https://pub.test/hide1?x=1")
	if urlQuery != derived+"/p5" {
		t.Errorf("带 query 的上报值应回落: got %q", urlQuery)
	}
}
