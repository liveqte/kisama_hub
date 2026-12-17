package main

// registry_test.go — KNAME 校验、注册冲突、ABA 注销保护、容量上限。

import (
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestValidateKName(t *testing.T) {
	valid := map[string]string{ // 输入 → 归一化
		"abc": "abc", "a1": "a1", "my-host-2": "my-host-2", "ABC": "abc", "  Demo1  ": "demo1",
	}
	for in, want := range valid {
		got, err := ValidateKName(in)
		if err != "" || got != want {
			t.Errorf("ValidateKName(%q) = (%q,%q), want (%q,<nil>)", in, got, err, want)
		}
	}
	invalid := []string{"", "a", "-abc", "ab_c", "ab.c", "ab cd", "api", "agents", "sub", "tunnel", "health", "static", "favicon.ico"}
	for _, in := range invalid {
		if got, err := ValidateKName(in); err == "" {
			t.Errorf("ValidateKName(%q) 应拒绝, got %q", in, got)
		}
	}
}

func TestRegisterConflictAndABA(t *testing.T) {
	r := NewRegistry(8)
	c1, c2 := &websocket.Conn{}, &websocket.Conn{}

	code, a1 := r.Register("demo", "0.6.5-python", []int{7788}, "", "", c1)
	if code != "" || a1 == nil {
		t.Fatalf("首次注册应成功: code=%q", code)
	}
	if code2, _ := r.Register("demo", "0.6.5-js", nil, "", "", c2); code2 != "name_taken" {
		t.Errorf("重复注册应 name_taken, got %q", code2)
	}

	// ABA 保护：c1 正常注销释放槽位 → c2 抢注 → c1 的迟到收尾例程再次 Remove
	// 不得误删 c2 的条目（conn 指针比对）。
	r.Remove("demo", c1)
	code3, a2 := r.Register("demo", "0.6.5-js", nil, "", "", c2)
	if code3 != "" || a2 == nil {
		t.Fatalf("槽位释放后重注册应成功: %q", code3)
	}
	r.Remove("demo", c1)
	cur := r.Get("demo")
	if cur == nil || cur.Version != "0.6.5-js" {
		t.Fatal("ABA: 旧 conn 的迟到 Remove 不应误删新条目")
	}
	r.Remove("demo", c2)
	if r.Get("demo") != nil {
		t.Fatal("Remove 正确 conn 后应查无此 agent")
	}
}

func TestRegisterFull(t *testing.T) {
	r := NewRegistry(1)
	if code, _ := r.Register("a", "v", nil, "", "", nil); code != "" {
		t.Fatalf("首个注册应成功: %q", code)
	}
	if code, _ := r.Register("b", "v", nil, "", "", nil); code != "full" {
		t.Errorf("容量满应返回 full, got %q", code)
	}
}

func TestAgentLastSeenAndRelayCount(t *testing.T) {
	r := NewRegistry(8)
	_, a := r.Register("demo", "v", nil, "", "", nil)
	before := a.lastSeen()
	time.Sleep(5 * time.Millisecond)
	a.touch()
	if !a.lastSeen().After(before) {
		t.Fatal("touch 后 lastSeen 应前进")
	}
	a.relayCount.Add(3)
	if a.relayCount.Load() != 3 {
		t.Fatal("relayCount 计数错误")
	}
}
