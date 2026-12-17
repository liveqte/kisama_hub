package main

// sub_test.go — 订阅契约：kisama:// 链接编码对齐面板 share-link.ts、
// /sub 文本与 ?format=json（NodeConfigExport）结构、公网基址推导。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var defaultClient = &http.Client{}

func TestBuildNodeShareLink(t *testing.T) {
	got := buildNodeShareLink("https://hub.example.com/demo1", "demo1", "")
	want := "kisama://node?domain=https%3A%2F%2Fhub.example.com%2Fdemo1&name=demo1"
	if got != want {
		t.Errorf("link = %q, want %q", got, want)
	}
	// '+' 必须转 %2B（面板解析不做 '+'→空格）
	if got := buildNodeShareLink("http://127.0.0.1:8080/a+b", "a+b", ""); !strings.Contains(got, "a%2Bb") {
		t.Errorf("'+' 应转义为 %%2B: %q", got)
	}
}

func TestSubTextAndJSON(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	hub.registry.Register("demo1", "0.6.5-python", []int{7788}, "", "", nil)
	hub.registry.Register("demo2", "0.6.5-js", nil, "", "", nil)

	// 文本订阅：每行一条链接，按 kname 排序
	resp, err := httpGet(srv.URL + "/sub")
	if err != nil {
		t.Fatalf("get /sub: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(resp), "\n")
	if len(lines) != 2 {
		t.Fatalf("应有两行订阅: %q", resp)
	}
	if !strings.HasPrefix(lines[0], "kisama://node?domain=") || !strings.Contains(lines[0], "demo1") {
		t.Errorf("第一行应为 demo1 链接: %q", lines[0])
	}

	// JSON 订阅：NodeConfigExport 信封
	respJSON, err := httpGet(srv.URL + "/sub?format=json")
	if err != nil {
		t.Fatalf("get /sub json: %v", err)
	}
	var out struct {
		Version    int    `json:"version"`
		ExportedAt string `json:"exportedAt"`
		Nodes      []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Domain   string `json:"domain"`
			CreatedAt string `json:"createdAt"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(respJSON), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Version != 1 || out.ExportedAt == "" {
		t.Errorf("信封字段缺失: %+v", out)
	}
	if len(out.Nodes) != 2 || out.Nodes[0].ID != "hub-demo1" || out.Nodes[0].Name != "demo1" {
		t.Errorf("nodes 内容不符: %+v", out.Nodes)
	}
	if !strings.HasSuffix(out.Nodes[0].Domain, "/demo1") {
		t.Errorf("domain 应为公网中继地址: %q", out.Nodes[0].Domain)
	}
}

func TestPublicBaseURL(t *testing.T) {
	// 1. HUB_PUBLIC_URL 优先
	h := &Hub{cfg: &Config{PublicURL: "https://hub.example.com"}}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8080/sub", nil)
	if got := h.publicBaseURL(r); got != "https://hub.example.com" {
		t.Errorf("PublicURL 优先失败: %q", got)
	}

	// 2. X-Forwarded-Proto + Host 推导
	h2 := &Hub{cfg: &Config{}}
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Host = "hub2.example.com"
	if got := h2.publicBaseURL(r); got != "https://hub2.example.com" {
		t.Errorf("XFP 推导失败: %q", got)
	}

	// 3. 无任何线索 → 请求 scheme
	r2 := httptest.NewRequest("GET", "http://example.com/sub", nil)
	r2.Header.Del("X-Forwarded-Proto")
	if got := h2.publicBaseURL(r2); got != "http://example.com" {
		t.Errorf("缺省推导失败: %q", got)
	}
}

func TestSubEmpty(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	resp, err := httpGet(srv.URL + "/sub")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if strings.TrimSpace(resp) != "" {
		t.Errorf("无注册时订阅应为空: %q", resp)
	}
}

// httpGet 是 io.ReadAll 的小封装（测试里高频使用）。
func httpGet(url string) (string, error) {
	resp, err := defaultClient.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
