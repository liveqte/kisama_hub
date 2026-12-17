package main

// main.go — kisama-hub 入口：装配路由并启动 HTTP 服务。
//
// 路由总表（Go 1.22 ServeMux，字面段优先于通配段）：
//   GET  /{$}                          落地页
//   GET  /agents                       注册列表页
//   GET  /api/agents                   JSON 列表
//   GET  /sub                          订阅（?format=json → 面板导入 JSON）
//   GET  /health                       健康检查
//   GET  /tunnel                       agent 隧道（WebSocket；根路径恒开放）
//   GET  /{kname}/api/ws/{rest...}     终端 WS 中继（帧级多路复用）
//   ANY  /{kname}/api/{rest...}        API 中继
//   ANY  /{kname}/{port}/{rest...}     端口反代（port 须 1-65535，agent 侧 KHUB_PORTS 校验）
//
// KNAME 保留名（api/agents/health/tunnel/static/sub/favicon.ico）在注册时拒绝，
// 因此字面路由永远先于通配路由命中，无路径歧义。
//
// HUB_BASE_PATH 设置时上表除根 /tunnel 外全部挂 "/<前缀>/" 下（根路径其余 404 隐藏；
// agent 可用根地址或带前缀 KHUB 连接，页面/中继仍只在前缀下）。
//
// 全部路由经 withCORS 包装：响应统一带跨域头（kpng 语义），带 Origin 的
// OPTIONS 预检本地 204；中继响应里上游的 Access-Control-* 头在 relay.go 剥除。

import (
	"log"
	"net/http"
	"strconv"
	"time"
)

// corsHeaders 是 hub 的浏览器跨域响应头（对齐 kpng worker.js 的 CORS 语义，
// 去掉 hub 不承接的 WebDAV 专有项）。hub 无 cookie/凭据，Allow-Origin 恒为 *，
// 不设 Allow-Credentials（与 * 组合在浏览器侧本就不成立）。
var corsHeaders = map[string]string{
	"Access-Control-Allow-Origin":   "*",
	"Access-Control-Allow-Methods":  "GET, POST, OPTIONS, PUT, DELETE, HEAD",
	"Access-Control-Allow-Headers":  "authorization, DNT, User-Agent, X-Requested-With, If-Modified-Since, If-Match, If-None-Match, Cache-Control, Content-Type, Range, x-nonce, x-timestamp, x-auth-token, x-aes-encrypted, x-dl-enc, x-file-path, x-file-name, x-chunk-id, x-total-chunks, x-target-host, MCP-Protocol-Version, Mcp-Method, Mcp-Name",
	"Access-Control-Expose-Headers": "ETag, Location, x-encrypted, x-agent-version, x-file-size, x-original-path",
}

// withCORS 为全部响应统一补跨域头；带 Origin 的 OPTIONS 是浏览器预检，本地 204
// 应答（不消耗隧道往返），不带 Origin 的 OPTIONS 照旧进入路由透传 agent
// （非浏览器客户端的 OPTIONS 语义不受影响）。
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range corsHeaders {
			w.Header().Set(k, v)
		}
		if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" {
			w.Header().Set("Access-Control-Max-Age", "1728000")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// buildMux 装配全部路由（main 与测试共用，保证测试覆盖的就是生产路由表），
// 整体经 withCORS 包装提供浏览器跨域支持。
// cfg.BasePath 非空时除根 /tunnel（agent 入口恒开放）外全部路由挂在 "/<前缀>" 下：
// 根路径与未挂前缀的其余路径 404 隐藏，"/<前缀>" 精确命中 301 到 "/<前缀>/"
// （子树兜底落地页；页面内引用均为相对路径，目录形态下解析正确）；
// 空时维持根路径路由不变。
func buildMux(h *Hub) http.Handler {
	mux := http.NewServeMux()
	pre := ""
	if h.cfg.BasePath != "" {
		pre = "/" + h.cfg.BasePath
	}
	// agent 入口根地址恒可用：KHUB 无需携带隐藏前缀即可注册（前缀模式额外保留
	// /<前缀>/tunnel 兼容既有带前缀配置）。
	mux.HandleFunc("GET /tunnel", h.serveTunnel)
	if pre == "" {
		mux.HandleFunc("GET /{$}", h.handleLanding)
	} else {
		// 子树兜底（不限方法）："/<前缀>/" 命中落地页，前缀下未命中的其余路径也落落地页
		// （中继/字面模式均为它的严格子集，按 mux 具体度规则优先命中，不冲突）；
		// "/<前缀>"（无尾斜杠）由 ServeMux 内建重定向到 "/<前缀>/"，不再显式注册
		// 精确模式——{$} 会连尾斜杠路径一并命中，导致自环重定向
		mux.HandleFunc(pre+"/", h.handleLanding)
		mux.HandleFunc("GET "+pre+"/tunnel", h.serveTunnel)
	}
	mux.HandleFunc("GET "+pre+"/agents", h.handleAgentsPage)
	mux.HandleFunc("GET "+pre+"/api/agents", h.handleAgentsJSON)
	mux.HandleFunc("GET "+pre+"/sub", h.handleSub)
	mux.HandleFunc("GET "+pre+"/health", h.handleHealth)
	mux.HandleFunc("GET "+pre+"/{kname}/api/ws/{rest...}", h.handleWSRelay)
	mux.HandleFunc(pre+"/{kname}/api/{rest...}", h.handleAPIRelay)
	mux.HandleFunc(pre+"/{kname}/{port}/{rest...}", h.handlePortRelay)
	return withCORS(mux)
}

func main() {
	cfg := LoadConfig()
	h := &Hub{cfg: cfg, registry: NewRegistry(cfg.MaxAgents)}

	addr := ":" + strconv.Itoa(cfg.Port)
	publicURL := cfg.PublicURL
	if publicURL == "" {
		publicURL = "(按请求推导)"
	}
	basePath := "(根路径)"
	if cfg.BasePath != "" {
		basePath = "/" + cfg.BasePath + "/"
	}
	log.Printf("[hub] kisama-hub %s 监听 %s | base_path=%s | max_agents=%d relay_timeout=%s max_body=%d heartbeat=%s ws_idle=%s public_url=%s",
		HubVersion, addr, basePath, cfg.MaxAgents, cfg.RelayTimeout, cfg.MaxBody, cfg.Heartbeat, cfg.WSIdle, publicURL)

	server := &http.Server{
		Addr:              addr,
		Handler:           buildMux(h),
		ReadHeaderTimeout: 15 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil {
		log.Fatalf("[hub] 服务退出: %v", err)
	}
}
