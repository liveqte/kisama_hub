package main

// registry.go — KNAME → agent 连接注册表（纯内存，hub 重启后 agent 自动重连重注册）。
//
// 抢占规则（docs/API.MD 十二）：槽位空闲（旧连接已断并注销）才可注册；
// 活跃连接在位 → name_taken，杜绝抢名战争；进程重启后旧 WS 已死可自然重占。

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var knameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// reservedKNames 与 hub 自有路由冲突的名字，禁止注册。
var reservedKNames = map[string]struct{}{
	"api": {}, "agents": {}, "health": {}, "tunnel": {}, "static": {}, "sub": {}, "favicon.ico": {},
}

// ValidateKName 校验并归一化 KNAME（小写化）。返回归一化名与错误信息（空串=合法）。
func ValidateKName(raw string) (string, string) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if name == "" {
		return "", "KNAME 未设置"
	}
	if !knameRe.MatchString(name) {
		return "", fmt.Sprintf("KNAME %q 非法: 限 2-63 字符小写字母/数字/连字符, 首位字母或数字", name)
	}
	if _, bad := reservedKNames[name]; bad {
		return "", fmt.Sprintf("KNAME %q 是保留名, 不可注册", name)
	}
	return name, ""
}

var publicURLRe = regexp.MustCompile(`^https?://\S+$`)

// ValidatePublicURL 校验并归一化 agent 注册时上报的公网基址（public_url 可选字段；
// agent 运维者最清楚面板实际访问 hub 的公网地址，可修正反代/隧道后 hub 自行推导不准）。
// 返回归一化值与错误信息（空串=合法；空值=合法缺省，条目回落 hub 全局推导）。
// scheme 白名单 http/https——该值会成为 /agents 页的 href，拒绝 javascript:/data: 等危险
// scheme；尾部斜杠剥离（与 HUB_PUBLIC_URL trimSlash 同惯例），上限 512 字符。
func ValidatePublicURL(raw string) (string, string) {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return "", ""
	}
	if len(u) > 512 {
		return "", fmt.Sprintf("public_url 过长 (%d > 512 字符)", len(u))
	}
	if !publicURLRe.MatchString(u) {
		return "", fmt.Sprintf("public_url %q 非法: 必须以 http:// 或 https:// 开头且无空白字符", u)
	}
	return u, ""
}

// groupRe 限定节点分组字符（小写字母/数字/连字符，1-63 字符，首位字母或数字）。
var groupRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidateGroup 校验并归一化 agent 注册帧的 group 可选字段（节点分组，0.6.10 起；
// 仅 /sub 订阅视图组织用，不是访问控制——hub 公开无认证，任何人都可按任意组名拉订阅）。
// 返回归一化值与错误信息（空串=合法；空值=合法缺省，条目挂根组）。
// 非法即拒（invalid_group）：与 public_url 同策略，hub 是帧校验的最后一道；
// agent 端已在配置层回退，正常运维不会命中。
func ValidateGroup(raw string) (string, string) {
	g := strings.ToLower(strings.TrimSpace(raw))
	if g == "" {
		return "", ""
	}
	if !groupRe.MatchString(g) {
		return "", fmt.Sprintf("group %q 非法: 限 1-63 字符小写字母/数字/连字符, 首位字母或数字", g)
	}
	return g, ""
}

// Agent 是一条已注册的隧道连接与其元数据。
type Agent struct {
	KName        string
	Version      string
	Ports        []int  // agent 注册时上报的 KHUB_PORTS 暴露端口（页面展示用）
	PublicURL    string // agent 注册时上报的公网基址修正值（订阅/页面/ack url 优先用它；HUB_BASE_PATH 非空时须以 /<前缀> 结尾才生效；空/不生效=按 hub 推导）
	Group        string // agent 注册时上报的节点分组（订阅 ?group= 过滤与页面展示用；空=根组）
	RegisteredAt time.Time
	relayCount   atomic.Int64
	lastSeenNano atomic.Int64 // 最近一次收到任意隧道帧（unix nano，读循环单写/快照多读）

	conn    *websocket.Conn
	writeMu sync.Mutex // gorilla conn 不允许并发写，全部出站帧经此串行

	pendingMu sync.Mutex
	pending   map[int64]chan *frame // HTTP 中继等待表（id → 应答通道）

	streamsMu sync.Mutex
	streams   map[int64]*wsStream // 终端 WS 流表（id → 流）
}

func (a *Agent) touch() { a.lastSeenNano.Store(time.Now().UnixNano()) }

func (a *Agent) lastSeen() time.Time { return time.Unix(0, a.lastSeenNano.Load()) }

// send 把一帧 JSON 发给 agent（串行化）。hub 侧写入失败视为隧道死亡，由读循环收尾。
func (a *Agent) send(payload map[string]any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	// 每次写前刷新 write deadline (gorilla 的 deadline 是连接级一次性绝对时间,
	// 沿用旧时间点会让后续所有写入立即 i/o timeout)
	_ = a.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return a.conn.WriteMessage(websocket.TextMessage, data)
}

func (a *Agent) setPending(id int64, ch chan *frame) {
	a.pendingMu.Lock()
	a.pending[id] = ch
	a.pendingMu.Unlock()
}

func (a *Agent) takePending(id int64) (chan *frame, bool) {
	a.pendingMu.Lock()
	ch, ok := a.pending[id]
	delete(a.pending, id)
	a.pendingMu.Unlock()
	return ch, ok
}

func (a *Agent) addStream(s *wsStream) {
	a.streamsMu.Lock()
	a.streams[s.id] = s
	a.streamsMu.Unlock()
}

func (a *Agent) takeStream(id int64) *wsStream {
	a.streamsMu.Lock()
	s := a.streams[id]
	delete(a.streams, id)
	a.streamsMu.Unlock()
	return s
}

func (a *Agent) getStream(id int64) *wsStream {
	a.streamsMu.Lock()
	s := a.streams[id]
	a.streamsMu.Unlock()
	return s
}

// closeAllStreams 隧道断开时关闭该 agent 名下全部客户端 WS（1011 = 内部错误）。
func (a *Agent) closeAllStreams() {
	a.streamsMu.Lock()
	all := make([]*wsStream, 0, len(a.streams))
	for id, s := range a.streams {
		all = append(all, s)
		delete(a.streams, id)
	}
	a.streamsMu.Unlock()
	for _, s := range all {
		s.closeClient(1011, "hub tunnel disconnected")
	}
}

// failAllPending 隧道断开时唤醒全部在途 HTTP 中继（合成 err 帧 → 502）。
func (a *Agent) failAllPending() {
	a.pendingMu.Lock()
	all := make([]chan *frame, 0, len(a.pending))
	for id, ch := range a.pending {
		all = append(all, ch)
		delete(a.pending, id)
	}
	a.pendingMu.Unlock()
	for _, ch := range all {
		select {
		case ch <- &frame{T: "err", Code: "agent_disconnected", Message: "tunnel closed while relaying"}:
		default:
		}
	}
}

// Registry 是全体在线 agent 的并发安全注册表。
type Registry struct {
	mu     sync.Mutex
	agents map[string]*Agent
	limit  int
}

func NewRegistry(limit int) *Registry {
	return &Registry{agents: map[string]*Agent{}, limit: limit}
}

// Register 注册一条新隧道；返回错误码（""=成功），与 ack 帧的 code 字段一一对应。
func (r *Registry) Register(name, version string, ports []int, publicURL, group string, conn *websocket.Conn) (string, *Agent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.agents[name]; exists {
		return "name_taken", nil
	}
	if len(r.agents) >= r.limit {
		return "full", nil
	}
	ag := &Agent{
		KName:        name,
		Version:      version,
		Ports:        ports,
		PublicURL:    publicURL,
		Group:        group,
		RegisteredAt: time.Now(),
		conn:         conn,
		pending:      map[int64]chan *frame{},
		streams:      map[int64]*wsStream{},
	}
	ag.touch()
	r.agents[name] = ag
	return "", ag
}

// Remove 注销指定连接；带 conn 指针比对，防止旧连接的收尾例程误删新注册同名条目（ABA）。
func (r *Registry) Remove(name string, conn *websocket.Conn) {
	r.mu.Lock()
	if cur, ok := r.agents[name]; ok && cur.conn == conn {
		delete(r.agents, name)
	}
	r.mu.Unlock()
}

func (r *Registry) Get(name string) *Agent {
	r.mu.Lock()
	a := r.agents[name]
	r.mu.Unlock()
	return a
}

func (r *Registry) Count() int {
	r.mu.Lock()
	n := len(r.agents)
	r.mu.Unlock()
	return n
}

// Snapshot 返回全体 agent 的浅拷贝切片（页面/JSON/订阅用，避免持锁遍历）。
func (r *Registry) Snapshot() []*Agent {
	r.mu.Lock()
	all := make([]*Agent, 0, len(r.agents))
	for _, a := range r.agents {
		all = append(all, a)
	}
	r.mu.Unlock()
	return all
}
