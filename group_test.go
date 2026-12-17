package main

// group_test.go — agent 注册帧 group 可选字段（0.6.10 起，节点分组）：
// ValidateGroup 校验契约、invalid_group 拒绝、group 驱动 /api/agents 与 /sub 输出、
// /sub?group= 三态过滤（名=仅该组、空值=仅根组、不带=全量）与 BasePath 交互。
// 协议契约见 Kisama_agent docs/API.MD 12.4/12.7。

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestValidateGroup(t *testing.T) {
	valid := map[string]string{ // 输入 → 归一化
		"edge1": "edge1", "My-Group": "my-group", "  web  ": "web", "a": "a",
		"": "", // 未上报 = 合法缺省（根组）
		"   ":  "",
	}
	for in, want := range valid {
		got, err := ValidateGroup(in)
		if err != "" || got != want {
			t.Errorf("ValidateGroup(%q) = (%q,%q), want (%q,<nil>)", in, got, err, want)
		}
	}
	invalid := []string{
		"-abc", "ab_c", "ab.cd", "ab cd", "分组", strings.Repeat("a", 64),
	}
	for _, in := range invalid {
		if got, err := ValidateGroup(in); err == "" {
			t.Errorf("ValidateGroup(%q) 应拒绝, got %q", in, got)
		}
	}
}

func TestGroupInvalidRejected(t *testing.T) {
	srv, hub := startTestHub(t, nil)
	ack := dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "bad1", "version": "v", "group": "bad group!",
	})
	if ack.OK || ack.Code != "invalid_group" {
		t.Errorf("非法 group 应 ack invalid_group, got ok=%v code=%q msg=%q", ack.OK, ack.Code, ack.Message)
	}
	if hub.registry.Count() != 0 {
		t.Error("被拒注册不应进入注册表")
	}
	// 合法值归一化（大写→小写）→ 注册成功且 group 入库
	ack2 := dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "ok1", "version": "v", "group": "Edge1",
	})
	if !ack2.OK {
		t.Fatalf("合法 group 应注册成功: code=%q msg=%q", ack2.Code, ack2.Message)
	}
	if ag := hub.registry.Get("ok1"); ag == nil || ag.Group != "edge1" {
		t.Errorf("group 应归一化入库: got %+v", ag)
	}
}

func TestGroupDrivesOutputs(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo1", "version": "v", "group": "edge1",
	})
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo2", "version": "v", // 无 group = 根组
	})

	// 1. /api/agents: 有组条目 additive 输出 group，根组条目不输出
	resp, err := httpGet(srv.URL + "/api/agents")
	if err != nil {
		t.Fatalf("get /api/agents: %v", err)
	}
	var payload struct {
		Agents []map[string]any `json:"agents"`
	}
	if err := json.Unmarshal([]byte(resp), &payload); err != nil {
		t.Fatalf("decode agents: %v", err)
	}
	if len(payload.Agents) != 2 {
		t.Fatalf("应有两个 agent: %v", payload)
	}
	if payload.Agents[0]["group"] != "edge1" {
		t.Errorf("demo1 应输出 group=edge1: got %v", payload.Agents[0]["group"])
	}
	if _, ok := payload.Agents[1]["group"]; ok {
		t.Errorf("demo2 (根组) 不应输出 group 字段: %v", payload.Agents[1])
	}

	// 2. /sub 文本: 有组链接追加 &group=，根组链接不追加
	text, err := httpGet(srv.URL + "/sub")
	if err != nil {
		t.Fatalf("get /sub: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != 2 {
		t.Fatalf("应有两行订阅: %q", text)
	}
	if !strings.HasSuffix(lines[0], "&name=demo1&group=edge1") {
		t.Errorf("demo1 链接应携带 group: %q", lines[0])
	}
	if strings.Contains(lines[1], "group=") {
		t.Errorf("demo2 (根组) 链接不应携带 group: %q", lines[1])
	}

	// 3. /sub?format=json: nodes 条目 additive group（仅非空）
	jresp, err := httpGet(srv.URL + "/sub?format=json")
	if err != nil {
		t.Fatalf("get /sub?format=json: %v", err)
	}
	var export struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(jresp), &export); err != nil {
		t.Fatalf("decode sub json: %v", err)
	}
	if len(export.Nodes) != 2 {
		t.Fatalf("json 应有两条 nodes: %v", export.Nodes)
	}
	if export.Nodes[0]["group"] != "edge1" {
		t.Errorf("json demo1 应带 group: got %v", export.Nodes[0]["group"])
	}
	if _, ok := export.Nodes[1]["group"]; ok {
		t.Errorf("json demo2 (根组) 不应带 group 键: %v", export.Nodes[1])
	}
}

func TestGroupSubFilter(t *testing.T) {
	srv, _ := startTestHub(t, nil)
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo1", "version": "v", "group": "edge1",
	})
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo2", "version": "v",
	})

	count := func(url string) (int, string) {
		text, err := httpGet(srv.URL + url)
		if err != nil {
			t.Fatalf("get %s: %v", url, err)
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return 0, text
		}
		return strings.Count(text, "\n") + 1, text
	}

	// 不带参数 = 全量（现网订阅零影响）
	if n, _ := count("/sub"); n != 2 {
		t.Errorf("不带 group 参数应全量输出: got %d 行", n)
	}
	// 名 = 仅该组
	if n, text := count("/sub?group=edge1"); n != 1 || !strings.Contains(text, "demo1") {
		t.Errorf("?group=edge1 应仅 demo1: n=%d text=%q", n, text)
	}
	// 值大小写归一化
	if n, _ := count("/sub?group=EDGE1"); n != 1 {
		t.Errorf("group 过滤值应小写归一化: got %d 行", n)
	}
	// 空值 = 仅根组（无组 agent）
	if n, text := count("/sub?group="); n != 1 || !strings.Contains(text, "demo2") {
		t.Errorf("?group= 空值应仅根组 demo2: n=%d text=%q", n, text)
	}
	// 不存在的组 → 空输出
	if n, _ := count("/sub?group=nope"); n != 0 {
		t.Errorf("未知组应输出空: got %d 行", n)
	}

	// json 分支同样过滤
	resp, err := httpGet(srv.URL + "/sub?format=json&group=edge1")
	if err != nil {
		t.Fatalf("get /sub?format=json&group=edge1: %v", err)
	}
	var export struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal([]byte(resp), &export); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(export.Nodes) != 1 || export.Nodes[0]["name"] != "demo1" || export.Nodes[0]["group"] != "edge1" {
		t.Errorf("json 过滤应仅 demo1 且带 group: %v", export.Nodes)
	}
}

func TestGroupSubFilterBasePath(t *testing.T) {
	// BasePath 前缀模式下过滤语义不变（注册仍走恒开放的根 /tunnel）
	srv := newPrefixedTestHub(t, "hide1")
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo1", "version": "v", "group": "edge1",
	})
	dialFakeAgentRaw(t, srv.URL, map[string]any{
		"t": "register", "v": 1, "kname": "demo2", "version": "v",
	})
	text, err := httpGet(srv.URL + "/hide1/sub?group=edge1")
	if err != nil {
		t.Fatalf("get /hide1/sub?group=edge1: %v", err)
	}
	if strings.TrimSpace(text) == "" || !strings.Contains(text, "demo1") || strings.Contains(text, "demo2") {
		t.Errorf("前缀模式下按组过滤应仅 demo1: %q", text)
	}
}
