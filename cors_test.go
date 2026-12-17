package main

// cors_test.go — 浏览器跨域：预检本地 204、自有端点响应头、中继剥上游 CORS 头、
// 无 Origin 的 OPTIONS 仍透传 agent。

import (
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCORSPreflightLocal204(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	// 预检在路由之前拦截：未知 agent 的中继路径同样本地应答，不消耗隧道往返
	for _, path := range []string{"/health", "/demo1/api/baseinfo"} {
		req, _ := http.NewRequest("OPTIONS", srv.URL+path, nil)
		req.Header.Set("Origin", "https://panel.example")
		req.Header.Set("Access-Control-Request-Method", "POST")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("preflight %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Errorf("%s: status = %d, want 204", path, resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("%s: allow-origin = %q, want *", path, got)
		}
		for _, h := range []string{"Access-Control-Allow-Methods", "Access-Control-Allow-Headers", "Access-Control-Max-Age"} {
			if resp.Header.Get(h) == "" {
				t.Errorf("%s: 缺少 %s", path, h)
			}
		}
	}
}

func TestCORSAllowsTargetHostAndMCPHeaders(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	req, _ := http.NewRequest("OPTIONS", srv.URL+"/demo1/api/mcp", nil)
	req.Header.Set("Origin", "https://panel.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("preflight: %v", err)
	}
	resp.Body.Close()
	allow := strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers"))
	for _, want := range []string{"authorization", "content-type", "x-target-host", "mcp-protocol-version", "mcp-method", "mcp-name"} {
		found := false
		for _, item := range strings.Split(allow, ",") {
			if strings.TrimSpace(item) == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Allow-Headers 缺少 %s: %q", want, allow)
		}
	}
}

func TestCORSHeadersOnPlainGET(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatalf("get /health: %v", err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("allow-origin = %q, want *", got)
	}
	if got := resp.Header.Get("Access-Control-Expose-Headers"); !strings.Contains(got, "ETag") {
		t.Errorf("expose-headers = %q, 应含 ETag", got)
	}
}

func TestCORSUpstreamHeadersStripped(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", []int{7788})

	type result struct {
		resp *http.Response
		body string
	}
	done := make(chan result, 1)
	go func() {
		resp, err := http.Get(srv.URL + "/demo1/api/baseinfo")
		if err != nil {
			done <- result{nil, err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		done <- result{resp, string(b)}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	resBody := base64.StdEncoding.EncodeToString([]byte(`{}`))
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers": map[string]string{
			"Access-Control-Allow-Origin":  "https://upstream.example",
			"Access-Control-Allow-Headers": "x-upstream-only",
		},
		"body_b64": resBody,
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}

	r := <-done
	if r.resp == nil {
		t.Fatalf("HTTP 请求失败: %s", r.body)
	}
	if got := r.resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("上游 CORS 头须剥除并统一为 hub 裁定值, allow-origin = %q", got)
	}
	if got := r.resp.Header.Get("Access-Control-Allow-Headers"); got != corsHeaders["Access-Control-Allow-Headers"] {
		t.Errorf("allow-headers = %q, want hub 统一值", got)
	}
}

func TestCORSOptionsWithoutOriginRelays(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	agent := dialFakeAgent(t, srv.URL, "demo1", "0.6.5-python", []int{7788})

	type result struct{ status int }
	done := make(chan result, 1)
	go func() {
		// 不带 Origin 的 OPTIONS 是真实请求（如 WebDAV 探测），必须照旧透传
		req, _ := http.NewRequest("OPTIONS", srv.URL+"/demo1/api/baseinfo", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- result{0}
			return
		}
		resp.Body.Close()
		done <- result{resp.StatusCode}
	}()

	f := readTunnelFrame(t, agent, 3*time.Second)
	if f.T != "req" || f.Method != "OPTIONS" {
		t.Fatalf("无 Origin 的 OPTIONS 必须透传 agent, got t=%s method=%s", f.T, f.Method)
	}
	resBody := base64.StdEncoding.EncodeToString([]byte(`{}`))
	if err := agent.WriteJSON(map[string]any{
		"t": "res", "id": f.ID, "status": 200,
		"headers":  map[string]string{"Content-Type": "application/json"},
		"body_b64": resBody,
	}); err != nil {
		t.Fatalf("send res: %v", err)
	}
	if r := <-done; r.status != 200 {
		t.Errorf("透传 OPTIONS status = %d, want 200", r.status)
	}
}
