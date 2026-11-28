package main

// protocol_test.go — 帧协议工具：encodeURIComponent 语义、头过滤。

import (
	"net/http"
	"testing"
)

func TestEncodeURIComponent(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello", "hello"},
		{"hello world", "hello%20world"},
		{"a+b", "a%2Bb"}, // 面板解析不做 '+'→空格，必须 %2B
		{"https://hub.example.com/demo1", "https%3A%2F%2Fhub.example.com%2Fdemo1"},
		{"a~b!c*d'e(f)g-h_i.j", "a~b!c*d'e(f)g-h_i.j"}, // JS 保留字符全集
		{"名字", "%E5%90%8D%E5%AD%97"},
		{"", ""},
		{"a\"b<c>d", "a%22b%3Cc%3Ed"},
	}
	for _, c := range cases {
		if got := encodeURIComponent(c.in); got != c.want {
			t.Errorf("encodeURIComponent(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFilterRequestHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Connection", "keep-alive")
	h.Set("Upgrade", "websocket")
	h.Set("Transfer-Encoding", "chunked")
	h.Set("Host", "evil.example.com")
	h.Set("X-Kisama-Hub-Orig-Path", "/forged") // 内部头命名空间必须剥除
	h.Set("X-Forwarded-For", "1.2.3.4")        // 转发注入头必须剥除（hub 自己重设）
	h.Set("Content-Type", "application/json")
	h.Set("X-Nonce", "nonce-1")
	h.Set("X-Auth-Token", "token-1")
	got := filterRequestHeaders(h)
	for _, bad := range []string{"connection", "upgrade", "transfer-encoding", "host", "x-kisama-hub-orig-path", "x-forwarded-for"} {
		if _, ok := got[bad]; ok {
			t.Errorf("request headers 不应包含 %q: %v", bad, got)
		}
	}
	if got["content-type"] != "application/json" || got["x-nonce"] != "nonce-1" || got["x-auth-token"] != "token-1" {
		t.Errorf("业务头应保留: %v", got)
	}
}

func TestFilterResponseHeaders(t *testing.T) {
	in := map[string]string{
		"Content-Type":      "application/json",
		"Content-Length":    "123",    // hub 按 body 实长重写
		"X-Encrypted":       "true",   // agent 协议头必须透传
		"X-Agent-Version":   "0.6.5",  // 面板特性路由依赖
		"X-Forwarded-Proto": "https",  // 注入头不回流
		"X-Kisama-Hub-Any":  "1",      // 内部命名空间不回流
		"Connection":        "close",  // hop-by-hop
	}
	got := filterResponseHeaders(in)
	for _, bad := range []string{"content-length", "x-forwarded-proto", "x-kisama-hub-any", "connection"} {
		if _, ok := got[bad]; ok {
			t.Errorf("response headers 不应包含 %q: %v", bad, got)
		}
	}
	if got["content-type"] != "application/json" || got["x-encrypted"] != "true" || got["x-agent-version"] != "0.6.5" {
		t.Errorf("业务响应头应保留: %v", got)
	}
}
