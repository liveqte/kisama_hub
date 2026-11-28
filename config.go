package main

// config.go — kisama-hub 环境变量配置（docs 见 README.md）
//
// 全部键均可省略，使用缺省值；解析失败回退缺省并打日志（不 fatal，保证 hub 可启动）。

import (
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// HubVersion 是 kisama-hub 自身的版本号（独立于 Kisama_agent 各端 AGENT_VERSION）。
const HubVersion = "0.0.1"

type Config struct {
	Port         int           // HUB_PORT 监听端口
	MaxAgents    int           // HUB_MAX_AGENTS 注册容量上限
	RelayTimeout time.Duration // HUB_RELAY_TIMEOUT HTTP 中继整请求超时
	MaxBody      int64         // HUB_MAX_BODY 请求/响应 body 上限（字节）
	Heartbeat    time.Duration // HUB_HEARTBEAT_TIMEOUT 隧道读空闲超时（agent 20s 一跳）
	WSIdle       time.Duration // HUB_WS_IDLE_TIMEOUT 终端 WS 流级空闲超时
	PublicURL    string        // HUB_PUBLIC_URL 全局兜底公网基址（/sub、/agents 页与 ack url 用，不含路径前缀）。url 三级优先级：agent 注册上报的 public_url > 本值 > 请求推导（X-Forwarded-Proto+Host）——仅对未上报 public_url 的条目生效
	BasePath     string        // HUB_BASE_PATH 路由前缀（如 hide1 → 页面/中继挂 /hide1/ 下，根路径除 /tunnel 外 404 隐藏；agent KHUB 可带前缀或直接用根地址），空=根路径
}

func LoadConfig() *Config {
	cfg := &Config{
		Port:         envInt("HUB_PORT", 8080),
		MaxAgents:    envInt("HUB_MAX_AGENTS", 256),
		RelayTimeout: time.Duration(envInt("HUB_RELAY_TIMEOUT", 30)) * time.Second,
		MaxBody:      int64(envInt("HUB_MAX_BODY", 64*1024*1024)),
		Heartbeat:    time.Duration(envInt("HUB_HEARTBEAT_TIMEOUT", 60)) * time.Second,
		WSIdle:       time.Duration(envInt("HUB_WS_IDLE_TIMEOUT", 600)) * time.Second,
		PublicURL:    trimSlash(os.Getenv("HUB_PUBLIC_URL")),
		BasePath:     normalizeBasePath(os.Getenv("HUB_BASE_PATH")),
	}
	return cfg
}

// basePathSegRe 限定前缀段字符（字母/数字/连字符/下划线），防怪字符混进 mux 模式与 URL。
var basePathSegRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// normalizeBasePath 归一化 HUB_BASE_PATH：剥首尾 '/'，支持多段（a/b）。
// 非法回退根路径（沿用"解析失败回退缺省并打日志"惯例，不 fatal 保证 hub 可启动）。
func normalizeBasePath(raw string) string {
	s := strings.Trim(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	for _, seg := range strings.Split(s, "/") {
		if !basePathSegRe.MatchString(seg) {
			log.Printf("[config] ⚠️ HUB_BASE_PATH=%q 非法 (段限字母/数字/连字符/下划线), 回退根路径", raw)
			return ""
		}
	}
	return s
}

func envInt(key string, def int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		log.Printf("[config] ⚠️ %s=%q 非法, 回退缺省 %d", key, raw, def)
		return def
	}
	return v
}

func trimSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}
