package main

// relay.go — HTTP 中继：API 模式（/{KNAME}/api/* → agent 自身 /api/*）与
// 端口反代模式（/{KNAME}/{PORT}/* → agent 回环 127.0.0.1:PORT）共用同一 envelope。
// 端口允许清单由 agent 侧 KHUB_PORTS 校验（hub 无状态转发，agent 是唯一权威）。

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (h *Hub) handleAPIRelay(w http.ResponseWriter, r *http.Request) {
	ag := h.registry.Get(r.PathValue("kname"))
	if ag == nil {
		httpError(w, http.StatusNotFound, "unknown_agent", "该 KNAME 当前无注册 agent")
		return
	}
	h.relayRequest(w, r, ag, "api", 0, "/api/"+r.PathValue("rest"))
}

func (h *Hub) handlePortRelay(w http.ResponseWriter, r *http.Request) {
	port, err := strconv.Atoi(r.PathValue("port"))
	if err != nil || port < 1 || port > 65535 {
		httpError(w, http.StatusNotFound, "invalid_port", "端口段须为 1-65535 的数字")
		return
	}
	ag := h.registry.Get(r.PathValue("kname"))
	if ag == nil {
		httpError(w, http.StatusNotFound, "unknown_agent", "该 KNAME 当前无注册 agent")
		return
	}
	// 0.6.6 续批: 端口反代支持 WS 透传——升级请求分流到 WS 流（agent 回环拨目标端口,
	// KHUB_PORTS 白名单由 agent 侧校验, 拒绝时经 ws_ack 失败 → close 3001）
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		rest := r.PathValue("rest")
		if rest == "" {
			rest = ""
		} else {
			rest = "/" + rest
		}
		h.startWSStream(w, r, ag, rest, port)
		return
	}
	rest := r.PathValue("rest")
	if rest == "" {
		rest = ""
	} else {
		rest = "/" + rest
	}
	h.relayRequest(w, r, ag, "port", port, rest)
}

func (h *Hub) relayRequest(w http.ResponseWriter, r *http.Request, ag *Agent, mode string, port int, path string) {
	// 读请求体（HUB_MAX_BODY 上限，超限直接 413，不消耗隧道往返）
	var reqBody []byte
	if r.Body != nil {
		var err error
		reqBody, err = io.ReadAll(http.MaxBytesReader(w, r.Body, h.cfg.MaxBody))
		if err != nil {
			httpError(w, http.StatusRequestEntityTooLarge, "body_too_large", "请求体超过 HUB_MAX_BODY 上限")
			return
		}
	}

	headers := filterRequestHeaders(r.Header)
	headers["x-forwarded-for"] = clientIP(r)

	id := nextFrameID()
	ag.relayCount.Add(1)
	ch := make(chan *frame, 1)
	ag.setPending(id, ch)
	defer func() { ag.takePending(id) }() // 幂等：成功路径已被读循环消费

	err := ag.send(map[string]any{
		"t": "req", "id": id, "mode": mode, "port": port,
		"method": r.Method, "path": path, "query": r.URL.RawQuery,
		"headers":  headers,
		"body_b64": base64.StdEncoding.EncodeToString(reqBody),
	})
	if err != nil {
		httpError(w, http.StatusBadGateway, "tunnel_write_failed", "隧道写入失败: "+err.Error())
		return
	}

	select {
	case f := <-ch:
		if f.T == "err" {
			httpError(w, relayErrStatus(f.Code), f.Code, f.Message)
			return
		}
		body, decErr := base64.StdEncoding.DecodeString(f.BodyB64)
		if decErr != nil {
			httpError(w, http.StatusBadGateway, "bad_envelope", "agent 响应帧解码失败")
			return
		}
		for k, v := range filterResponseHeaders(f.Headers) {
			if strings.HasPrefix(k, "access-control-") {
				// 跨域头由 hub 统一裁定（withCORS），剥上游同名头防覆盖与重复头
				continue
			}
			w.Header().Set(k, v)
		}
		status := f.Status
		if status < 100 || status > 599 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(body)
	case <-time.After(h.cfg.RelayTimeout):
		httpError(w, http.StatusGatewayTimeout, "relay_timeout", "agent 响应超时 (HUB_RELAY_TIMEOUT)")
	}
}

// relayErrStatus 把 agent err 帧的 code 映射为 HTTP 状态码。
func relayErrStatus(code string) int {
	switch code {
	case "port_not_allowed":
		return http.StatusForbidden
	case "body_too_large":
		return http.StatusRequestEntityTooLarge
	case "ws_unsupported", "loopback_unreachable":
		return http.StatusBadGateway
	case "relay_timeout":
		return http.StatusGatewayTimeout
	default:
		return http.StatusBadGateway
	}
}

func httpError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "message": msg})
}
