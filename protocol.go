package main

// protocol.go — 隧道帧协议（docs/API.MD 十二 同源契约）
//
// 单一 JSON 文本帧承载全部消息类型：register/ack/ping/pong（隧道控制）、
// req/res/err（HTTP 中继）、ws_open/ws_ack/ws_data/ws_close（终端 WS 流多路复用）。
// body/数据负载一律 base64 字段（body_b64/data_b64），大负载受 HUB_MAX_BODY 限制。

import (
	"fmt"
	"net/http"
	"strings"
)

// frame 是隧道入站帧的统一解析结构（出站用 map[string]any 按需构造）。
type frame struct {
	T string `json:"t"`
	ID int64  `json:"id"`

	// register
	V         int    `json:"v"`
	KName     string `json:"kname"`
	Version   string `json:"version"`
	Ports     []int  `json:"ports"`
	PublicURL string `json:"public_url,omitempty"` // 可选: agent 上报的公网基址修正值 (0.6.6 续批)
	Group     string `json:"group,omitempty"`      // 可选: agent 上报的节点分组 (0.6.10 起；空=根组，仅订阅视图组织)

	// ack
	OK      bool   `json:"ok"`
	URL     string `json:"url"`
	Code    string `json:"code"`
	Message string `json:"message"`

	// req/res/err
	Mode    string            `json:"mode"`
	Port    int               `json:"port"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Query   string            `json:"query"`
	Headers map[string]string `json:"headers"`
	BodyB64 string            `json:"body_b64"`
	Status  int               `json:"status"`

	// ws_open/ws_data/ws_close
	BT      string `json:"bt"`
	DataB64 string `json:"data_b64"`
	WSCode  int    `json:"ws_code"` // ws_close 关闭码（与 err 的字符串 code 区分，独立键名）
	Reason  string `json:"reason"`
}

// hopByHopHeaders 按 RFC 7230 不应跨代理透传的头（host 一并剥离，回环侧自行设置）。
var hopByHopHeaders = map[string]struct{}{
	"connection":          {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"te":                  {},
	"trailer":             {},
	"trailers":            {},
	"transfer-encoding":   {},
	"upgrade":             {},
	"host":                {},
}

// strippedHeaderPrefixes 是 hub 的内部头命名空间与转发注入头：外部客户端携带即剥除，
// agent 响应里出现也剥除（防伪造/防回流）。sec-websocket-* 是 WS 握手头，
// 透传会给 agent 侧回环拨号的压缩协商带来错乱（permessage-deflate），一并剥除。
var strippedHeaderPrefixes = []string{"x-kisama-hub-", "x-forwarded-", "sec-websocket-"}

func isStrippedHeader(lowerKey string) bool {
	if _, bad := hopByHopHeaders[lowerKey]; bad {
		return true
	}
	for _, p := range strippedHeaderPrefixes {
		if strings.HasPrefix(lowerKey, p) {
			return true
		}
	}
	return false
}

// filterRequestHeaders 把客户端请求头收敛为单值 map（多值取第一个），剥内部头。
func filterRequestHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for k, vv := range h {
		if len(vv) == 0 {
			continue
		}
		lk := strings.ToLower(k)
		if isStrippedHeader(lk) {
			continue
		}
		out[lk] = vv[0]
	}
	return out
}

// filterResponseHeaders 过滤 agent/目标服务响应头后再写回客户端。
func filterResponseHeaders(h map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range h {
		lk := strings.ToLower(k)
		if isStrippedHeader(lk) || lk == "content-length" {
			// content-length 由 Go http server 依据实际 body 自动补写
			continue
		}
		out[lk] = v
	}
	return out
}

// encodeURIComponent 对齐 JS encodeURIComponent 语义（面板 share-link.ts buildQuery 同源）：
// A-Z a-z 0-9 - _ . ! ~ * ' ( ) 保留字面，其余按 UTF-8 字节 %XX 大写转义（含 '+' → %2B）。
func encodeURIComponent(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '!' || c == '~' || c == '*' ||
			c == '\'' || c == '(' || c == ')' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
