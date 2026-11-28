package main

// basepath_test.go — HUB_BASE_PATH 路由前缀：除根 /tunnel（agent 入口恒开放）外
// 根路径与原路由全部隐藏、前缀路由可用（落地页/健康检查/订阅/隧道/中继闭环）、
// ack url 与订阅 domain 均带前缀。

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newPrefixedTestHub(t *testing.T, basePath string) *httptest.Server {
	t.Helper()
	cfg := &Config{
		MaxAgents: 8, RelayTimeout: 2 * time.Second, MaxBody: 1 << 20,
		Heartbeat: 2 * time.Second, WSIdle: 2 * time.Second, BasePath: basePath,
	}
	h := &Hub{cfg: cfg, registry: NewRegistry(cfg.MaxAgents)}
	srv := httptest.NewServer(buildMux(h))
	t.Cleanup(srv.Close)
	return srv
}

// noRedirectClient 不跟随 3xx，用于断言重定向响应本身。
var noRedirectClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func TestBasePathHidesRootRoutes(t *testing.T) {
	srv := newPrefixedTestHub(t, "hide1")

	// 原根路径全部隐藏（根 /tunnel 例外：agent 入口恒开放，见下个用例）
	for _, p := range []string{"/", "/health", "/agents", "/api/agents", "/sub", "/demo1/api/baseinfo"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatalf("get %s: %v", p, err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 (前缀模式下隐藏)", p, resp.StatusCode)
		}
	}

	// "/前缀"（无尾斜杠）→ ServeMux 内建重定向到 "/前缀/"（3xx）
	resp, err := noRedirectClient.Get(srv.URL + "/hide1")
	if err != nil {
		t.Fatalf("get /hide1: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode < 300 || resp.StatusCode > 399 {
		t.Errorf("/hide1: status = %d, want 3xx 重定向", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); !strings.HasSuffix(loc, "/hide1/") {
		t.Errorf("/hide1: Location = %q, 应指向 /hide1/", loc)
	}

	// "/前缀/" 落地页可用且带 CORS 头；页面内引用须为相对路径（两种模式下都可解析）
	resp, err = http.Get(srv.URL + "/hide1/")
	if err != nil {
		t.Fatalf("get /hide1/: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/hide1/: status = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("/hide1/: 缺少 CORS 头")
	}
	html := string(b)
	if !strings.Contains(html, "fetch('api/agents')") || strings.Contains(html, "fetch('/api/agents')") {
		t.Errorf("落地页引用应为相对路径")
	}

	// 前缀下自有端点可用
	resp, err = http.Get(srv.URL + "/hide1/health")
	if err != nil {
		t.Fatalf("get /hide1/health: %v", err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"status":"ok"`) {
		t.Errorf("/hide1/health: status=%d body=%s", resp.StatusCode, b)
	}
}

func TestBasePathRootTunnelAllowed(t *testing.T) {
	srv := newPrefixedTestHub(t, "hide1")

	// 根 /tunnel 可注册：agent 只需知道 hub 根地址（KHUB 不带隐藏前缀）。
	// 缺省上报的 public_url 为根基址（不含前缀）→ hub 回落自身推导（含前缀）。
	agent, ackURL := dialFakeAgentAt(t, srv.URL, "", "root1", "0.6.5-python", []int{7788}, "https://pub.test")
	if !strings.HasSuffix(ackURL, "/hide1/root1") {
		t.Errorf("根接入 ack url 应回落 hub 推导并带前缀: got %q", ackURL)
	}

	// 中继仍只在前缀下可达（开放根 /tunnel 不等于放开根路径中继）
	type result struct {
		status int
		body   string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get(srv.URL + "/hide1/root1/api/baseinfo")
		if err != nil {
			done <- result{err: err}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{status: resp.StatusCode, body: string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers":  map[string]string{"Content-Type": "application/json"},
		"body_b64": base64.StdEncoding.EncodeToString([]byte(`{"ok":1}`)),
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}
	r := <-done
	if r.err != nil || r.status != 200 || r.body != `{"ok":1}` {
		t.Errorf("前缀中继闭环失败: status=%d body=%q err=%v", r.status, r.body, r.err)
	}

	resp, err := http.Get(srv.URL + "/root1/api/baseinfo")
	if err != nil {
		t.Fatalf("get root relay: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("根路径中继应保持 404 隐藏: status=%d", resp.StatusCode)
	}

	// 根接入的 agent 不覆盖展示基址：/sub 仍生成带前缀的 domain
	resp, err = http.Get(srv.URL + "/hide1/sub?format=json")
	if err != nil {
		t.Fatalf("get /hide1/sub: %v", err)
	}
	var sub struct {
		Nodes []struct{ Domain string } `json:"nodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sub); err != nil {
		t.Fatalf("decode sub json: %v", err)
	}
	resp.Body.Close()
	if len(sub.Nodes) != 1 || !strings.HasSuffix(sub.Nodes[0].Domain, "/hide1/root1") {
		t.Errorf("根接入的订阅 domain 应带前缀: %+v", sub.Nodes)
	}

	// /api/agents 的 url 同样带前缀；不生效的上报值不输出 public_url（避免误标来源）
	resp, err = http.Get(srv.URL + "/hide1/api/agents")
	if err != nil {
		t.Fatalf("get /hide1/api/agents: %v", err)
	}
	var ags struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ags); err != nil {
		t.Fatalf("decode agents json: %v", err)
	}
	resp.Body.Close()
	if len(ags.Agents) != 1 || !strings.HasSuffix(ags.Agents[0]["url"].(string), "/hide1/root1") {
		t.Errorf("根接入的 agents url 应带前缀: %+v", ags.Agents)
	}
	if _, ok := ags.Agents[0]["public_url"]; ok {
		t.Errorf("不生效的上报值不应输出 public_url: %+v", ags.Agents[0])
	}

	// 显式上报带前缀的 public_url 仍原样采用（agent 运维者明确指定时优先）
	_, ack2 := dialFakeAgentAt(t, srv.URL, "", "root2", "v", nil, "https://pub.test/hide1")
	if ack2 != "https://pub.test/hide1/root2" {
		t.Errorf("带前缀上报值应原样采用: got %q", ack2)
	}
}

func TestBasePathTunnelRelayAndURLs(t *testing.T) {
	srv := newPrefixedTestHub(t, "hide1")
	agent, ackURL := dialFakeAgentAt(t, srv.URL, "/hide1", "demo1", "0.6.5-python", []int{7788})

	// ack url 带前缀（公网基址 + /hide1 + /KNAME）
	if !strings.HasSuffix(ackURL, "/hide1/demo1") {
		t.Errorf("ack url = %q, 应含前缀 /hide1", ackURL)
	}

	// 经前缀的中继闭环
	type result struct {
		resp *http.Response
		body string
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get(srv.URL + "/hide1/demo1/api/baseinfo")
		if err != nil {
			done <- result{nil, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp, string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	resBody := base64.StdEncoding.EncodeToString([]byte(`{"ok":1}`))
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers":  map[string]string{"Content-Type": "application/json"},
		"body_b64": resBody,
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}

	r := <-done
	if r.resp == nil {
		t.Fatalf("HTTP 请求失败: %s", r.body)
	}
	if r.resp.StatusCode != 200 || r.body != `{"ok":1}` {
		t.Errorf("中继闭环失败: status=%d body=%q", r.resp.StatusCode, r.body)
	}

	// 订阅 domain 与 agents JSON url 均带前缀
	resp, err := http.Get(srv.URL + "/hide1/sub?format=json")
	if err != nil {
		t.Fatalf("get /hide1/sub: %v", err)
	}
	var sub struct {
		Nodes []struct{ Domain string } `json:"nodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sub); err != nil {
		t.Fatalf("decode sub json: %v", err)
	}
	resp.Body.Close()
	if len(sub.Nodes) != 1 || !strings.HasSuffix(sub.Nodes[0].Domain, "/hide1/demo1") {
		t.Errorf("订阅 domain 应含前缀: %+v", sub.Nodes)
	}

	resp, err = http.Get(srv.URL + "/hide1/api/agents")
	if err != nil {
		t.Fatalf("get /hide1/api/agents: %v", err)
	}
	var ags struct {
		Agents []struct{ URL string } `json:"agents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&ags); err != nil {
		t.Fatalf("decode agents json: %v", err)
	}
	resp.Body.Close()
	if len(ags.Agents) != 1 || !strings.HasSuffix(ags.Agents[0].URL, "/hide1/demo1") {
		t.Errorf("agents url 应含前缀: %+v", ags.Agents)
	}
}

func TestBasePathNormalize(t *testing.T) {
	// 合法值保留（剥首尾斜杠、支持多段），非法值回退空（根路径，不 fatal）
	for raw, want := range map[string]string{
		"hide1": "hide1", "/hide1/": "hide1", "/a/b/": "a/b", "": "",
		"hide 1": "", "a//b": "", "a/b c": "", "..": "",
	} {
		if got := normalizeBasePath(raw); got != want {
			t.Errorf("normalizeBasePath(%q) = %q, want %q", raw, got, want)
		}
	}
}
