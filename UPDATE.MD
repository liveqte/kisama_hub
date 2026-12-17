# Kisama Hub 更新日志

> 本文件为 kisama-hub 仓自身台账（2026-11-30 起 hub 仓改动登记于此，不再登记于上级仓 Kisama_agent 的 UPDATE.MD；上级仓台账只登记 agent 四端改动）。此前 hub 仓改动按"仓外顺带"惯例登记在上级仓，现迁录如下：0.0.1 首发前的批次均随 0.0.1 首个发布提交（root commit e2e8115）落地，版本号统一改按本仓 HubVersion 口径（原登记于上级仓 0.6.6 / 0.6.8 / 0.6.9 台账，日期与正文保持原样）；迁录条目中涉及上级仓文档（docs/API.MD 等）与 agent 四端的部分，仍以原样保留在上级仓台账。

## 更新版本: 0.0.2 (2026-12-17) 浏览器跨域头补全：Allow-Headers 增加 x-target-host 与现代 MCP 头

1、**背景**：面板内置 AI 助手直接经浏览器调用 agent 的 MCP 接口时，既可通过 PHP 反代节点（`host#target[/path]`，需携带 `x-target-host` 头）也可走 KMODE=3 hub 中继（`/{KNAME}/api/mcp`）。hub 的 `corsHeaders["Access-Control-Allow-Headers"]` 沿用 kpng worker.js 旧清单，只含 `authorization`/`Content-Type` 等业务头，缺少 `x-target-host` 与 MCP 现代协议头 `MCP-Protocol-Version`、`Mcp-Method`、`Mcp-Name`，浏览器预检被 hub 本地 204 拒绝，MCP 请求无法发出。agent 侧六端 MCP 专用 CORS 头见 Kisama_agent 仓 `UPDATE.MD` 同日条目；PHP 反代网关同步在仓外补齐。

2、**变更内容**：`main.go:38` 的 `corsHeaders["Access-Control-Allow-Headers"]` 在原有清单末尾追加 `, x-target-host, MCP-Protocol-Version, Mcp-Method, Mcp-Name`（其余 `Allow-Origin: *`、`Allow-Methods`、`Expose-Headers`、`Max-Age: 1728000`、预检本地 204、无 `Allow-Credentials` 语义全部不变）；`cors_test.go` 新增 `TestCORSAllowsTargetHostAndMCPHeaders`，对 `OPTIONS /demo1/api/mcp` 预检验证 `allow-headers` 含 `authorization`、`content-type`、`x-target-host`、`mcp-protocol-version`、`mcp-method`、`mcp-name`（大小写不敏感逐项比对）。

3、**测试与验收**：`go build -o dist/ ./... && go vet ./... && go test -count=1 ./...` 全绿（`ok kisama-hub 4.090s`）；未改协议帧/端点/容量，未动 `HubVersion`（维持 0.0.1）。

4、**影响面与遗留**：① 属暴露面（头处理放宽）改动，已按仓库安全规则在 Kisama_agent `docs/SECURITY-AUDIT.md` F15(f) 追加边界说明：仅放宽浏览器预检可携带的请求头，不改变认证与 `Allow-Origin: *`/无凭据语义；`x-target-host` 经 hub 分发后由 agent/反代网关自行忽略或处理，hub 不据此改道；未认证请求仍 401/403，不构成新越权面。可选收紧处置（`Allow-Origin` 面板域名白名单或按路径拆分头清单）已记录、未实施。② 协议契约未变化，无需四端同步改动；未 commit、未 push（保持已验证未提交），发布时随下次 release 提交。

## 更新版本: 0.0.1 (2026-11-30) 节点分组 group：注册帧可选字段 + /sub 按组过滤（0.6.10 前批，已验证未提交）

1、**背景**：Owner 要求 agent 分组上报、不同组主机可分开订阅，默认无组=根组与原逻辑一致。三项拍板：/sub 不带参数=全量（现网面板订阅零影响）、`?group=<名>`=仅该组、`?group=`空值=仅根组；agent env 命名 `KHUB_GROUP`（对齐 KHUB_PUBLIC_URL 先例）；动态注册 POST /api/hub 同步支持 group。契约先在 Kisama_agent docs/API.MD 十二章定稿再动码（12.4 注册帧、12.3 端点、12.7 订阅、12.8 快照、12.9 动态注册、12.10 矩阵；docs/SECURITY-AUDIT.md **F22** 留档：节点分组仅订阅视图组织、**不是访问控制**）。agent 四端适配见上级仓 UPDATE.MD 同日条目，panel 仓适配见 kisama-panel 仓 UPDATE.md 2026-11-30 条目。

2、**变更内容**：① `protocol.go` 帧结构加 `Group string json:"group,omitempty"`（仿 public_url 样板）；② `registry.go`：`groupRe`（同 KNAME 正则但 1-63 字符）+ `ValidateGroup`（TrimSpace+小写归一，空=合法根组）+ `Agent.Group` 字段 + `Register` 加 group 参数；③ `tunnel.go`：ValidatePublicURL 之后插校验 → 失败 ack `invalid_group`（并入错误码枚举），注册日志带 group；ABA/Remove/name_taken 零改动——group 变更经断线重连自然生效；④ `sub.go`：`?group=` 三态过滤（`Query().Has` 判定 + `filterAgentsByGroup`：非空=归一化精确匹配、空值=仅根组、无参数=不过滤；text 与 `format=json` 共用过滤后切片，排序保持），`buildNodeShareLink` 加可选 group（`&group=<enc>` 空不写，旧版面板对未知参数静默忽略零破坏），json nodes additive `group`（仅非空）；⑤ `page.go`：/api/agents additive `group` 仅非空输出（仿 public_url 惯例）、/agents 页表格加"分组"列（空显示 —）与客户端复制串非空追加 `&group=`；⑥ 测试：registry_test/sub_test 调用点补参 + 新增 `group_test.go` 五套用例（ValidateGroup 校验矩阵 / 非法 group ack 拒绝且不进注册表 / group 驱动 /api/agents 与 /sub 两形态输出 / `?group=` 三态过滤与归一化 / BasePath 交互）；⑦ README 与 AGENTS.md 同步（AGENTS.md 契约对表更正："第十九节"→"第十二节"（2026-11-28 重组尾号对应）、"三份实现"→"四端 py/js/java/java11（go 不实现 KMODE）"）。

3、**测试与验收**：`go build -o dist/ ./... && go vet ./... && go test -count=1 ./...` 全绿。跨仓 E2E 最小闭环（本机，dist 二进制 :18099 + 双 py agent：e2egrp1 带 `KHUB_GROUP=edge1`、e2egrp2 无组）——/sub 全量两条且仅 e2egrp1 带 `&group=edge1`；`?group=edge1` 仅 e2egrp1、`?group=` 空值仅根组 e2egrp2、`?group=EDGE1` 归一化命中、未知组空输出；`/sub?format=json` 仅非空节点带 group 键；`/api/agents` 同口径；`/{KNAME}/api/baseinfo` 中继回归 200/200；`/agents` 页含分组列；agent 端 GET /api/hub 快照 `group="edge1"`。测试后进程全部清理。

4、**影响面与遗留**：① group 是自报元数据 + 订阅视图过滤，无新端点、无容量/头放宽，**不是访问控制**（F15 口径——hub 公开无认证，任何人可拉任意组名订阅，不得以组名表达访问控制意图）；旧 agent 不携带字段=根组，行为与 0.6.6 首批一致。② 未动 HubVersion（维持 0.0.1）；未 commit、未 push，保持已验证未提交。

## 更新版本: 0.0.1 (2026-11-28) 0.0.1 首发：git 仓库建立与 release 触发 GHCR 双架构镜像工作流

1、**背景**：Owner 要求给 kisama-hub 仓建立 git 与发布链路：构建对象 linux amd64 + arm64 Docker 镜像，构建时机为发布 release 时，镜像发布到 GitHub Container Registry，并发布 0.0.1。kisama-hub 此前无 commit、无 remote、无 tag（HubVersion 0.1.0 从未发布过），本次为该仓首发。三项 Owner 拍板：仓库 public、命名 kisama_hub、白名单最小集回加（Dockerfile 与 .github/ 必须跟踪，README/AGENTS/LICENSE 继续沿用"只留 Go 源码与配置"忽略）。

2、**变更内容**：① `.gitignore` 白名单回加 `!/.gitignore`、`!/Dockerfile`、`!/.github/`——其中 `!/.gitignore` 实为修复既有缺陷：0.6.9 早期台账描述的 `!/.gitignore` 条目实际缺失，`.gitignore` 自身一直被 `/*` 规则误伤未跟踪，新 clone 将完全没有忽略规则。② 新增 `.github/workflows/release.yml`：`release: published` 触发；test job（setup-go 按 go.mod，`go build -o dist/ ./...`、`go vet`、`go test -count=1`）门禁全绿后进 docker job（qemu arm64 + buildx，platforms linux/amd64 + linux/arm64，metadata-action images=ghcr.io/${{ github.repository }} tags=release tag + latest，GHA 缓存，permissions contents:read + packages:write，GITHUB_TOKEN 登录 ghcr.io）。③ Dockerfile 零改动：沿用 golang:1.22-alpine 多阶段 → alpine:3.20 非 root（CGO_ENABLED=0 静态二进制），天然支持 buildx 双架构。④ `config.go` HubVersion 0.1.0 → 0.0.1 单行 bump，对齐首个发布 tag；全仓 grep 无 0.1.0 残留。⑤ 发布链路：root commit `e2e8115`（22 文件，`feat(hub): 仓库初始化与 release 触发 GHCR 双架构镜像工作流，0.0.1 发布`，正文分条）→ `gh repo create liveqte/kisama_hub --public --source=. --push`（origin 建好，main 推送）→ `gh release create 0.0.1 --target main`（tag=0.0.1 pre=false，公告含镜像名与 docker run 示例）。

3、**测试与验收**：本地 `go build -o dist/ ./... && go vet ./... && go test -count=1 ./...` 全绿（ok kisama-hub 2.829s）；CI Release 工作流 run 46144364806 success（release 触发一次过，test 门禁与 docker 双架构构建均绿）；匿名 registry API 拉 `ghcr.io/v2/liveqte/kisama_hub/manifests/0.0.1` 与 `/manifests/latest` 均 HTTP 200，manifest index 含 linux/amd64 与 linux/arm64 两平台（镜像 public 可匿名拉取）；提交后 `git status --porcelain` 干净，AGENTS.md/README/LICENSE/.tmp/dist 确认仍被 `/*` 规则命中。

4、**影响面与遗留**：① 镜像随仓库 public，任何人可匿名 `docker pull ghcr.io/liveqte/kisama_hub:0.0.1`（或 latest）——hub 本体"公开无认证服务"性质不变，本批未动协议/端点/头/容量，无新增暴露面，不触发 SECURITY-AUDIT F15 追加拍板。② Actions 有 Node.js 20 deprecation 注解（checkout@v4/setup-go@v5 被强制跑 Node 24），功能无影响，官方发新版后再升。③ 本机 gh token 无 read:packages scope，包管理（删版本/改可见性）需网页或补 scope。④ kisama-hub 仓回到"已验证未提交"常态；其协议改动仍须四端同步纪律不变（迁录时"三处"表述按现行 AGENTS.md 口径更正为四端）。

## 更新版本: 0.0.1 (2026-11-28) 构建产物统一输出 dist/（AGENTS.md/README 同步，无源码改动）

1、**背景**：上一批产物归档后，仓规范命令 `go build ./...`（单 main 包）仍会把 `kisama-hub.exe` 落在仓根，与"产物只进 dist/"冲突；Owner 要求新构建的产物自动生成在 dist/。Go 无全局输出目录配置，只能以命令约定落实。

2、**变更内容**：仓规范构建命令统一改为 `go build -o dist/ ./...`（Go 1.26 实测 `dist/` 不存在时自动创建，新 clone 无需 mkdir）：AGENTS.md「测试与验证」验证命令与「禁止手改产物」条目改为指向 `dist/`；README 部署示例改 `go build -o dist/ .` + `./dist/kisama-hub`、开发节同步 `-o dist/ ./...`。根目录遗留的 `kisama-hub.exe`（规范验证命令所落）移入 `dist/`。源码零改动。

3、**测试与验收**：`go build -o dist/ ./... && go vet ./... && go test ./...` 全绿，`dist/kisama-hub.exe` 按新命令重建（时间戳为本次验证），仓根无任何 exe；另实测 `go build -o <不存在目录>/ ./...` 与 `go build -o <不存在目录>/name.exe ./...` 均自动建目录成功（临时产物已清理）。

4、**影响面与遗留**：① 产物落点变化仅限本仓规范与文档，无协议/接口/暴露面变化；② 仓外若有按旧命令 `go build ./...` 的脚本/习惯，需同步改 `-o dist/`，否则 exe 仍落仓根（白名单 .gitignore 会将其隐藏，不致误入 git）；③ 未 commit、未 push，工作树保持已验证未提交，HubVersion 不动。

## 更新版本: 0.0.1 (2026-11-28) 构建产物归档 dist/ 与 .gitignore 白名单化（无代码改动）

1、**背景**：kisama-hub 仓根散落 `go build` 产物（kisama-hub.exe、kisama-hub-linux-amd64、kisama-hub-linux-amd64.gz），且 .gitignore 为黑名单式、对新增杂项覆盖滞后；Owner 要求产物统一归档 dist/，git 只跟踪 Go 源码与配置，其余（AGENTS.md、README.md、LICENSE、Dockerfile、.tmp/ 等）全部忽略。

2、**变更内容**：① 三个构建产物移入 `dist/`（均未入过 git，纯文件移动，dist/ 不跟踪）；② `.gitignore` 重写为白名单：`/*` 全忽略后仅回加 `!/.gitignore`、`!/*.go`、`!/go.mod`、`!/go.sum`，原 hub/hub.exe/*.exe/*.log/.env/*~ 等黑名单条目全部由白名单覆盖取代；③ 源码零改动。

3、**测试与验收**：`go build ./... && go vet ./... && go test ./...` 全绿（`ok kisama-hub`）；`git status` 未跟踪列表仅剩 .gitignore、17 个 .go、go.mod、go.sum；`git check-ignore -v` 证实 AGENTS.md/README.md/LICENSE/Dockerfile/.tmp/dist 产物均命中 `/*` 规则。

4、**影响面与遗留**：① Dockerfile 随之转入忽略，发布镜像需依赖本地副本或届时以 `!/Dockerfile` 回加跟踪（按 Owner"只留 Go 源码与配置"拍板执行）；② 白名单下未来新增需跟踪的非 Go 文件或子目录包须显式回加 `!` 条目；③ 未 commit、未 push，工作树保持已验证未提交，HubVersion 不动。

## 更新版本: 0.0.1 (2026-11-25) 根 /tunnel 恒开放（隐藏前缀与 agent 连接地址解耦）

1、**背景**：Owner 要求确认 `HUB_BASE_PATH` 是否把连接地址也纳入隐藏路径——核实为是：hub 原实现将 `/tunnel` 一并挂到 `/<前缀>/` 下、根路径 404，README/API.MD 均要求 agent 的 `KHUB` 带前缀，隐藏路径因此进入 agent 配置。Owner 指示根目录也要允许 agent 连接，使 agent 无需暴露路由前缀即可接入 hub。

2、**变更内容**：① **hub 仓**：`main.go` buildMux 恒注册根 `GET /tunnel`（前缀模式下另保留 `/<前缀>/tunnel` 兼容既有带前缀 KHUB），其余路由仍只在前缀下；`sub.go` 新增 `reportedPublicURLUsable`——`HUB_BASE_PATH` 非空时 agent 上报的 `public_url` 须以 `/<前缀>` 结尾才原样采用，否则回落 hub 全局推导（根接入 agent 缺省上报 KHUB 根基址即此形态），保证 ack url / `/sub` / `/agents` 始终带前缀；`page.go` `/api/agents` 仅在生效时输出 `public_url`；`basepath_test.go` 新增根 `/tunnel` 注册 + 前缀中继闭环 + 订阅/agents URL 带前缀 + 显式带前缀上报原样采用用例，`publicurl_test.go` 交互用例改为"不含前缀回落 / 带前缀采用 / 近似前缀不匹配"；README 与 config/registry 注释同步。② **文档**（上级仓）：`docs/API.MD` 19.2 KHUB、19.3 端点与环境变量、19.4 ack url、19.7 优先级补前缀约束；`README.md` KMODE=3 环境变量表 KHUB 行；`docs/SECURITY-AUDIT.md` F15 追加 (h) 暴露面边界。③ **agent 四端零代码改动**：KHUB→WS 地址为字符串拼接，根地址天然可用；注册帧协议零改动。

3、**测试与验收**：`go build ./... && go vet ./... && go test ./...` 全绿（新增/改写用例覆盖根接入注册、前缀中继、URL 生成与 public_url 回落）；实机烟测（HUB_PORT=18107 HUB_BASE_PATH=hide1）：根 `/tunnel` 返回 400（非 WS 升级，路由已命中，原为 404）、根 `/health` 仍 404、`/hide1/health` 200。协议帧零改动，py/js agent 单测无需回归（agent 源码未动）。

4、**影响面与遗留**：① **暴露面变化**：根 `/tunnel` 恒开放后隐藏前缀不再保护 agent 入口，扫描器可直接发现并注册（注册本就无认证），且 ack url 带前缀使根接入客户端可获知前缀——已按 AGENTS.md 安全条款在 SECURITY-AUDIT F15(h) 如实登记；隐藏前缀仍保护页面/中继路由，属轻微混淆非认证的定位不变。② **行为变化仅限 `HUB_BASE_PATH` 非空**：根 `/tunnel` 可用、不含前缀的 agent `public_url` 不再直接生效（回落 hub 推导）；未设置前缀时行为不变。③ **遗留**：agent 端 `/api/hub` 快照的 `url` 仍按 KHUB 派生（根接入时为根地址，不含前缀）——agent 不知道隐藏前缀，面板展示/订阅请以 hub `/sub`、`/api/agents` 为准；如需 agent 侧显示带前缀 URL，可后续改为消费 ack `url`（需四端同步，未实施）。④ `HubVersion` 与各端 `AGENT_VERSION` 均不 bump（随下次发布统一）；kisama-hub 仓日常保持"已验证未提交"。

## 更新版本: 0.0.1 (2026-11-17) 路由前缀（HUB_BASE_PATH 路径隐藏）

1、**背景**：Owner 指示 hub 加一个配置"可以隐藏首页，把首页路由隐藏到/xxxx/中，其他路由也会一并隐藏，连接时也必须带上前缀，不设置时和先前一样放在根路径下"——hub 支持可选路径前缀，部署于共享域名/反代子路径或需要低调部署时使用。**四端兼容性核实（零 agent 改动）**：py `agent.py:8055-8061` / js `agent.js:558-564` / java/java11 `deriveHubWsUrl`（kisama.java:2524-2528 同构）的 KHUB→WS 地址推导均为纯字符串拼接（基址去尾斜杠 + `/tunnel`），KHUB 带路径前缀天然透传，agent 端无需任何修改。

2、**变更内容**（四处源码 + 一新测试文件，协议帧零改动）：① config.go：新增 `HUB_BASE_PATH` 配置与 `normalizeBasePath` 归一化（剥首尾 `/`、支持多段 a/b；段限字母/数字/连字符/下划线防怪字符混进 mux 模式；非法回退根路径，沿用"解析失败回退缺省并打日志不 fatal"惯例）；② main.go：buildMux 按前缀装配——`cfg.BasePath` 非空时全部路由（自有端点/tunnel/中继通配）挂 `"/<前缀>"` 下，根路径与未挂前缀路径 404 隐藏；落地页注册为前缀子树 `/<前缀>/`（不限方法兜底，中继/字面模式均为其严格子集按 mux 具体度规则优先命中不冲突），`/<前缀>`（无尾斜杠）由 ServeMux 内建重定向到 `/<前缀>/`——**实现教训：不可显式注册 `GET /<前缀>/{$}` 精确模式做 301，Go 1.22 mux 的 `{$}` 连尾斜杠路径也命中会自环重定向（muxprobe 最小程序实测定位）**；启动日志加 `base_path=` 段；③ sub.go：publicBaseURL 统一拼接前缀（ack url/订阅 domain/agents JSON url 三处生成口径一致，`HUB_PUBLIC_URL` 语义定为不含前缀基址）；④ page.go：两页 HTML 内页面/接口引用全部改为相对路径（根模式与前缀模式下页面分别只挂 `/` 与 `/<前缀>/` 一个目录层级，相对路径两模式解析一致，免模板化注入）；⑤ basepath_test.go 新增 4 用例：根路径与原路由全部 404（含 /tunnel 与中继通配）、`/<前缀>` 3xx 重定向 + `/<前缀>/` 落地页（带 CORS 头、页面引用为相对路径断言）、前缀形态注册 + 中继闭环 + ack url/订阅 domain/agents url 带前缀、normalizeBasePath 合法/非法/多段矩阵。

3、**测试与验收**：① `go build ./... && go vet ./... && go test ./...` 全绿（新增 4 用例，全量既有回归无破坏）；② go build 实机烟测（HUB_PORT=18101 HUB_BASE_PATH=hide1）：`/`与`/health` 404 隐藏、`/hide1` 307→`/hide1/`、`/hide1/health` 200 JSON、`/hide1/` 落地页正常；③ **E2E 实机**（hub + py agent DEBUG 模式 tools/keys 测试密钥 + python -m http.server 7788）：py agent 以**带前缀 KHUB**（`http://127.0.0.1:18101/hide1`）KMODE=3 注册成功 → `/hide1/api/agents` 出现 e2ebp（url 字段带前缀）→ `/hide1/e2ebp/api/baseinfo` 200 中继（py 日志实锤）→ `/hide1/e2ebp/7788/` 200 端口反代 → 无前缀 `/e2ebp/api/baseinfo` 404 隐藏 → `/hide1/sub` 订阅串 domain 含 `/hide1/e2ebp`；测试进程与临时产物全部清理（残留监听 0）。

4、**影响面与遗留**：① 暴露面定性：前缀隐藏属**轻微混淆非认证**（未经认证的路径枚举/反代日志/浏览器历史仍可发现前缀），已在 API.MD 如实标注；不设置时行为与先前完全一致（根路径路由逐字节不变）；② 行为变化仅限设置 `HUB_BASE_PATH` 时：全部响应多 `base_path` 前缀路由、根路径 404、`HUB_PUBLIC_URL` 需为不含前缀基址（前缀由 hub 统一拼接）；③ 文档同步：kisama-hub README（环境变量表 + 注册成功后）、上级仓 docs/API.MD 十九章 KHUB 行（须带前缀）与 hub 环境变量段（顺带补记 0.6.6 CORS 批次的 API.MD 缺口——hub 全响应 CORS 头与预检语义此前仅登记 README/SECURITY-AUDIT F15(f)）；④ 协议帧零改动、agent 四端零改动，py/js hub 单测无需回归；⑤ 遗留：面板侧 domain 含多段路径的导入兼容未实测（kisama-panel 仓，本轮未覆盖，domain 拼接语义与单段 `/myhost` 同源理论兼容）。

## 更新版本: 0.0.1 (2026-11-17) 浏览器跨域支持（CORS，kpng 语义对齐）

1、**背景**：kisama-hub 无任何 CORS 响应头，浏览器 JS 跨域读取 hub 端点（/api/agents、/sub 面板导入、/{KNAME}/api/*、/{KNAME}/{PORT}/*）被同源策略阻止；且上游 agent 服务返回的 Access-Control-* 头经 hub 原样透传，与 hub 侧头并存会触发浏览器"重复 CORS 头"报错。Owner 指示："hub 不需要 WebDAV，只要解决浏览器跨域这个问题，修改越小越好。"参考实现取 kpng worker.js 与 kisamaproxy 转发器（go/handlers/proxy.go）的同款 CORS 语义；CORS 属响应头处理放宽（暴露面），按 AGENTS.md 安全条款向 Owner 说明机制/影响面/可选处置后拍板落地，边界登记上级仓 docs/SECURITY-AUDIT.md F15(f)。

2、**变更内容**（两处源码 + 一新测试文件，协议帧零改动）：① main.go：新增 `corsHeaders` 常量表（Allow-Origin 恒 `*`——hub 无 cookie/凭据不设 Allow-Credentials，与 * 组合在浏览器侧本就不成立；Methods 保留 GET/POST/OPTIONS/PUT/DELETE/HEAD；Allow-Headers/Expose-Headers 取 kpng 清单去 WebDAV 项，Expose 含 ETag/Location/x-encrypted/x-agent-version/x-file-size/x-original-path）与 `withCORS` 包装中间件（全部响应统一补跨域头；带 Origin 的 OPTIONS 判为浏览器预检本地 204 + Max-Age 1728000，不消耗隧道往返）——buildMux 返回值改为包装后的 http.Handler（main 与测试共用同一装配，测试覆盖即生产路由表）；② relay.go：relayRequest 响应头回写循环剥除上游 `access-control-*` 头（跨域头由 hub 统一裁定）；③ cors_test.go 新增 4 用例：预检本地 204（自有端点与未知 agent 中继路径均在路由前拦截）、普通 GET 带跨域头、中继剥上游 CORS 头、**无 Origin 的 OPTIONS 照旧透传 agent**（与 kisamaproxy"一律本地拦截"的刻意偏差：非浏览器客户端如 WebDAV OPTIONS 探测语义不受影响）。

3、**测试与验收**：① `go build ./... && go vet ./... && go test ./...` 全绿（含新增 4 用例，全量既有回归无破坏）；② go build 实机烟测（127.0.0.1:18099）：GET /health 响应带全套跨域头（Allow-Origin: * 等 4 项），OPTIONS+Origin → 204 No Content + Max-Age 1728000，测试二进制已清理；③ 协议帧零改动，py/js 契约无需同步（上级仓 tests/py/test_hub_tunnel.py、tests/js/test_hub_tunnel.js 不受影响）。

4、**影响面与遗留**：① 暴露面定性：CORS 放开"任意网站浏览器 JS 可跨域读取 hub 响应"一层；hub 本为无认证公开服务（B-14），非浏览器访问不受限且无凭据可携带（不设 Allow-Credentials，跨站请求无凭据自动携带，无 CSRF 新增面），登记上级仓 SECURITY-AUDIT.md F15 追加 (f) 项；② 行为变化两处：全部响应多 4 个 Access-Control-* 头（对 WS 升级 101 响应无害，浏览器不按 CORS 校验 WS）、带 Origin 的预检 OPTIONS 不再到达 agent（无 Origin 的仍透传）；③ hub README"注册成功后"补 CORS 说明一行；④ 遗留：凭据型跨域（Origin 反射 + Allow-Credentials，kisamaproxy 转发器语义）当前不支持，出现真实需求再按该语义补反射，暂留 `*` 最简形态。
