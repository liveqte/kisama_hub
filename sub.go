package main

// sub.go — 订阅生成（/sub）：把全体注册 agent 输出为面板可导入的 kisama:// 连接串。
//
// 契约对齐 kisama-panel share-link.ts buildNodeShareLink（share-link.ts:114-127）：
//   kisama://node?domain=<enc>&name=<enc>
// 值编码用 encodeURIComponent 语义（'+' 必须转 %2B，解析侧不做 '+'→空格）；
// 可选字段为空不写（本处无 forcenoise/incognito/relay 需求，全部省略）；
// 不携带任何私钥字段——连接串里的 ecdsaprikey/eciesprikey 是面板私钥，
// hub 不可能持有；面板落库后由其全局密钥兜底（agent-client.ts 节点级 || 全局）。
//
// 两种输出：
//   GET /sub               → text/plain，每行一条 kisama://node 链接
//   GET /sub?format=json   → 面板 NodeConfigExport 批量导入格式（useNodes.ts importConfig 消费）

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// buildNodeShareLink 生成单条 node 连接串（group 非空时追加 &group=<enc>，0.6.10 起；
// 旧版面板对未知参数静默忽略，零破坏）。
func buildNodeShareLink(domain, name, group string) string {
	var b strings.Builder
	b.WriteString("kisama://node?domain=")
	b.WriteString(encodeURIComponent(domain))
	b.WriteString("&name=")
	b.WriteString(encodeURIComponent(name))
	if group != "" {
		b.WriteString("&group=")
		b.WriteString(encodeURIComponent(group))
	}
	return b.String()
}

// publicBaseURL 订阅/ack 用的公网基址（含 HUB_BASE_PATH 路径前缀）：
// HUB_PUBLIC_URL 优先（生产反代后建议显式设置，语义为不含前缀的基址），
// 否则 X-Forwarded-Proto + Host 推导；路径前缀统一由本函数拼接，
// 保证 ack url / 订阅 domain / agents JSON url 三处生成口径一致。
func (h *Hub) publicBaseURL(r *http.Request) string {
	var base string
	if h.cfg.PublicURL != "" {
		base = h.cfg.PublicURL
	} else {
		scheme := "http"
		if fp := r.Header.Get("X-Forwarded-Proto"); fp != "" {
			scheme = fp
		} else if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	if h.cfg.BasePath != "" {
		base += "/" + h.cfg.BasePath
	}
	return base
}

// agentBaseURL 该 agent 条目的公网基址（订阅/页面/ack url 统一入口）：
// agent 注册时上报的 public_url 优先（完整基址原样使用——agent 运维者最清楚面板实际
// 访问的公网地址，已含需要的路径前缀，不再叠加 HUB_BASE_PATH）；否则 hub 全局推导
// （publicBaseURL：HUB_PUBLIC_URL / X-Forwarded-Proto+Host + HUB_BASE_PATH 前缀）。
//
// HUB_BASE_PATH 非空时，上报值须以 "/<前缀>" 结尾才直接采用：根 /tunnel 接入的 agent
// 缺省上报 KHUB 根基址（不含隐藏前缀），若原样用于 /sub、/agents 页会生成缺前缀的坏
// 链接；此类上报值回落 hub 全局推导（由 hub 补上它自己掌握的前缀）。
func agentBaseURL(h *Hub, r *http.Request, a *Agent) string {
	if h.reportedPublicURLUsable(a.PublicURL) {
		return a.PublicURL
	}
	return h.publicBaseURL(r)
}

// reportedPublicURLUsable 见 agentBaseURL 注释。
func (h *Hub) reportedPublicURLUsable(publicURL string) bool {
	if publicURL == "" {
		return false
	}
	if h.cfg.BasePath == "" {
		return true
	}
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return strings.HasSuffix(u.Path, "/"+h.cfg.BasePath)
}

// filterAgentsByGroup 按节点分组过滤快照（want 已归一化；空 = 仅根组）。
func filterAgentsByGroup(agents []*Agent, want string) []*Agent {
	out := make([]*Agent, 0, len(agents))
	for _, a := range agents {
		if a.Group == want {
			out = append(out, a)
		}
	}
	return out
}

func (h *Hub) handleSub(w http.ResponseWriter, r *http.Request) {
	agents := h.registry.Snapshot()
	sort.Slice(agents, func(i, j int) bool { return agents[i].KName < agents[j].KName })

	// ?group= 过滤（0.6.10 起）：名=仅该组（归一化后精确匹配）、空值=仅根组（无组 agent）、
	// 不带参数=全量（现网订阅零影响）；text 与 format=json 两形态共用同一过滤结果
	if r.URL.Query().Has("group") {
		want := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("group")))
		agents = filterAgentsByGroup(agents, want)
	}

	if r.URL.Query().Get("format") == "json" {
		nodes := make([]map[string]any, 0, len(agents))
		for _, a := range agents {
			node := map[string]any{
				"id":        "hub-" + a.KName,
				"name":      a.KName,
				"domain":    agentBaseURL(h, r, a) + "/" + a.KName,
				"createdAt": a.RegisteredAt.UTC().Format(time.RFC3339),
				"updatedAt": a.lastSeen().UTC().Format(time.RFC3339),
			}
			if a.Group != "" {
				node["group"] = a.Group
			}
			nodes = append(nodes, node)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":    1,
			"exportedAt": time.Now().UTC().Format(time.RFC3339),
			"nodes":      nodes,
		})
		return
	}

	var lines []string
	for _, a := range agents {
		lines = append(lines, buildNodeShareLink(agentBaseURL(h, r, a)+"/"+a.KName, a.KName, a.Group))
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(strings.Join(lines, "\n")))
}
