package main

// page.go — hub 自有页面与 JSON API：/（落地页）、/agents（注册列表页）、
// /api/agents（JSON）、/health。
//
// 页面内页面/接口引用一律用相对路径（不带前导 /）：页面分别只挂在根模式 "/"
// 与 HUB_BASE_PATH 前缀模式 "/<前缀>/" 一个目录层级上，相对路径两种模式解析一致。
//
// XSS 防线：agent 上报字段（version/ports 等）只经 JSON 端点输出，页面 JS 用
// DOM textContent 渲染，不做任何 innerHTML 拼接——注册方无法经页面注入脚本。

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"
)

func (h *Hub) handleLanding(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(landingHTML))
}

func (h *Hub) handleAgentsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(agentsHTML))
}

func (h *Hub) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "ok", "hub_version": HubVersion, "agents": h.registry.Count(),
	})
}

func (h *Hub) handleAgentsJSON(w http.ResponseWriter, r *http.Request) {
	agents := h.registry.Snapshot()
	sort.Slice(agents, func(i, j int) bool { return agents[i].KName < agents[j].KName })
	items := make([]map[string]any, 0, len(agents))
	for _, a := range agents {
		ports := a.Ports
		if ports == nil {
			ports = []int{}
		}
		item := map[string]any{
			"kname":         a.KName,
			"version":       a.Version,
			"ports":         ports,
			"registered_at": a.RegisteredAt.UTC().Format(time.RFC3339),
			"last_seen":     a.lastSeen().UTC().Format(time.RFC3339),
			"relay_count":   a.relayCount.Load(),
			"url":           agentBaseURL(h, r, a) + "/" + a.KName,
		}
		if h.reportedPublicURLUsable(a.PublicURL) {
			item["public_url"] = a.PublicURL // additive: 上报值实际生效时才输出（标示 url 来源）
		}
		if a.Group != "" {
			item["group"] = a.Group // additive: 节点分组非空时才输出（0.6.10 起；空=根组）
		}
		items = append(items, item)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"hub_version": HubVersion, "count": len(items), "agents": items,
	})
}

const landingHTML = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>kisama-hub</title>
<style>
  body{font-family:ui-monospace,Consolas,monospace;background:#0d1117;color:#c9d1d9;margin:0;padding:48px 24px}
  .card{max-width:640px;margin:0 auto;background:#161b22;border:1px solid #30363d;border-radius:10px;padding:28px}
  h1{color:#58a6ff;font-size:22px;margin:0 0 8px}
  p{line-height:1.7;font-size:14px}
  a{color:#58a6ff;text-decoration:none}
  .stat{color:#7ee787}
  code{background:#21262d;padding:2px 6px;border-radius:4px;font-size:13px}
</style>
</head>
<body>
<div class="card">
  <h1>kisama-hub <span class="stat" id="ver"></span></h1>
  <p>kisama-agent 公网汇聚服务：内网 agent 经出站隧道借本机公网线路开放
     <code>/api</code>、指定端口 HTTP 服务与终端。</p>
  <p>当前在线 agent：<span class="stat" id="count">…</span></p>
  <p><a href="agents">→ 注册列表（/agents）</a> ·
     <a href="sub">订阅连接串（/sub）</a> ·
     <a href="health">健康检查</a></p>
</div>
<script>
fetch('api/agents').then(function(r){return r.json()}).then(function(d){
  document.getElementById('count').textContent = d.count;
});
fetch('health').then(function(r){return r.json()}).then(function(d){
  document.getElementById('ver').textContent = 'v' + d.hub_version;
});
</script>
</body>
</html>
`

const agentsHTML = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>kisama-hub · 注册列表</title>
<style>
  body{font-family:ui-monospace,Consolas,monospace;background:#0d1117;color:#c9d1d9;margin:0;padding:40px 24px}
  .wrap{max-width:1080px;margin:0 auto}
  h1{color:#58a6ff;font-size:20px}
  .bar{display:flex;gap:16px;align-items:center;margin:12px 0 18px;font-size:13px}
  .bar button,.bar a{background:#21262d;color:#58a6ff;border:1px solid #30363d;border-radius:6px;
    padding:6px 14px;font-family:inherit;font-size:13px;cursor:pointer;text-decoration:none}
  table{width:100%;border-collapse:collapse;font-size:13px;background:#161b22;border:1px solid #30363d;border-radius:10px}
  th,td{padding:9px 12px;border-bottom:1px solid #21262d;text-align:left;vertical-align:top}
  th{color:#8b949e;font-weight:normal;background:#1c2129}
  tr:last-child td{border-bottom:none}
  .copy{font-size:12px;padding:3px 9px}
  .muted{color:#8b949e}
  .ok{color:#7ee787}
  .port{color:#d2a8ff;font-size:12px}
  .empty{padding:28px;text-align:center;color:#8b949e}
</style>
</head>
<body>
<div class="wrap">
  <h1>kisama-hub 注册列表</h1>
  <div class="bar">
    <span>在线 agent：<span class="ok" id="count">…</span></span>
    <span class="muted">每 10s 自动刷新</span>
    <span style="flex:1"></span>
    <a id="dl" href="sub?format=json" download="kisama-hub-nodes.json">下载导入 JSON</a>
    <button onclick="location.href='sub'" title="查看文本订阅">文本订阅</button>
  </div>
  <table>
    <thead><tr>
      <th>KNAME</th><th>分组</th><th>版本</th><th>端口入口</th><th>中继 URL</th>
      <th>注册时间</th><th>最近心跳</th><th>中继计数</th><th>连接串</th>
    </tr></thead>
    <tbody id="rows"></tbody>
  </table>
  <p class="empty" id="empty" style="display:none">暂无已注册的 kisama-agent</p>
</div>
<script>
function el(tag, text){
  var n = document.createElement(tag);
  if (text !== undefined && text !== null) n.textContent = text;
  return n;
}
function fmtTime(iso){
  if (!iso) return '-';
  return iso.replace('T',' ').replace(/\.\d+Z$/,'Z');
}
async function refresh(){
  try{
    var res = await fetch('api/agents');
    var data = await res.json();
    document.getElementById('count').textContent = data.count;
    var tb = document.getElementById('rows');
    tb.textContent = '';
    document.getElementById('empty').style.display = data.count ? 'none' : '';
    data.agents.forEach(function(a){
      var tr = document.createElement('tr');
      tr.appendChild(el('td', a.kname));
      tr.appendChild(el('td', a.group || '-'));
      tr.appendChild(el('td', a.version || '-'));
      var tdPorts = document.createElement('td');
      (a.ports || []).forEach(function(p, i){
        if (i) tdPorts.appendChild(document.createElement('br'));
        var s = el('span', a.kname + '/' + p + '/');
        s.className = 'port';
        tdPorts.appendChild(s);
      });
      if (!(a.ports || []).length) tdPorts.appendChild(el('span', '-'));
      tr.appendChild(tdPorts);
      var tdURL = document.createElement('td');
      tdURL.appendChild(el('a', a.url)).href = a.url;
      tr.appendChild(tdURL);
      tr.appendChild(el('td', fmtTime(a.registered_at)));
      tr.appendChild(el('td', fmtTime(a.last_seen)));
      tr.appendChild(el('td', String(a.relay_count)));
      var tdLink = document.createElement('td');
      var share = 'kisama://node?domain=' + encodeURIComponent(a.url) + '&name=' + encodeURIComponent(a.kname);
      if (a.group) share += '&group=' + encodeURIComponent(a.group);
      var btn = el('button', '复制');
      btn.className = 'copy';
      btn.onclick = function(){
        navigator.clipboard.writeText(share).then(function(){ btn.textContent = '已复制 ✓'; setTimeout(function(){ btn.textContent = '复制'; }, 1500); });
      };
      btn.title = share;
      tdLink.appendChild(btn);
      tr.appendChild(tdLink);
      tb.appendChild(tr);
    });
  }catch(e){ /* 刷新失败静默，下一轮重试 */ }
}
setInterval(refresh, 10000);
refresh();
</script>
</body>
</html>
`
