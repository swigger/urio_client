# 验证记录

## Windows 构建与客户端身份整理（2026-12-09）

- Windows amd64 使用 Go 1.27.4、MinGW CGO 编译；从 `swigger/ip-sel-library` 构建 MSVC `ipsel.dll`，真实 C ABI smoke 和 Go 动态库测试通过。
- 实网启动已验证账户登录及 Wintun/虚拟 DNS 初始化，尚未验证出口可用性、UDP 往返和手机热点共享。按用户要求暂停实网检查，启动实例和等待共享的辅助进程均已结束；未执行热点共享变更。
- 启动诊断先后观察到 `Client limit exceeded` 和套餐并发客户端限制。经用户授权清理了 449 个历史 `urio-client` 记录；后续旧版重试留下的 6 个本次客户端记录尚未进一步处理。
- 新增每次运行一个顶层设备、探测/传输共用子客户端注册的管理逻辑；清理使用独立上下文，失败的子客户端在退出时重试。启动注册错误直接报告，避免只表现为出口探测超时。
- 回归测试覆盖并发探测共用父身份、取消后的清理、清理失败重试、退出顺序、重复关闭和账户限制错误。`go test ./...`、`go vet ./...`、`go test -race ./internal/tunnel -run '^TestSessionCredentials' -count=1` 和 Windows CGO 构建通过；修正版实际出口连接与 UDP 验证留待下次。

验证日期：2026-11-22。

- `go test ./...`、`go vet ./...` 通过。
- Windows 上使用 MinGW 和 `CGO_ENABLED=1`，auth、config、platform、jump、proxy 的 `go test -race` 通过。
- Windows Credential Manager 真实写入、读取、删除临时测试凭据通过；没有保留测试凭据。
- 使用 task.txt 提供的测试账户登录并查询 Singapore 在线城市成功。
- 真实 HTTP 转发、HTTPS CONNECT、SOCKS5 请求成功；出口来自 ur.io。客户端严格请求 Singapore 的城市 ID。
- 在指定 Linux 测试服务器上运行临时跳板，本机经跳板登录、查询城市、代理 HTTP/HTTPS 成功。服务器连接表确认存在跳板至 ur.io 的连接。
- Windows 原生 Wintun 成功创建。默认配置前后比较原有 IPv4 路由，无变化。临时加入单个测试目标的主机路由，原始 UDP DNS 查询通过 TUN / ur.io 返回匹配事务 ID 的响应，随后删除该测试路由。
- Linux 在 `unshare -n` 隔离网络命名空间内运行原生 TUN 测试，验证自动路由安装、内核 UDP → TUN → 内核 UDP 往返及关闭后的路由恢复；默认关闭自动路由时未安装默认路由。
- TUN 创建错误返回退出码 1；缺失密码和真实密码错误的非交互调用返回退出码 1。
- Linux 原生运行 jump、proxy、tunnel 测试二进制通过。跳板测试包含错误 PSK、篡改、重放、半关闭、完整转发和取消清理；代理测试包含 HTTP、SOCKS5、UDP ASSOCIATE 和 CONNECT 预读数据。
- Windows amd64、Linux amd64/arm64、macOS amd64/arm64 构建。macOS 当前仅做交叉编译检查，未在真实 Mac 上运行 TUN/Keychain；CI 已配置三系统运行测试。

测试进程、远程临时跳板、临时主机路由和包含凭据的本地测试配置在验证结束后清理。测试使用的账户密码没有写入示例、源码或本文。

## 固定出口追加要求

- 默认启用上游 Fixed IP profile，所有协议共用一个 quality 窗口；窗口及严格准入上限均为 1，关闭备用窗口和定时轮换。
- 禁用 IPv6 能力补齐引起的主动换节点，保留节点失效检测和故障重选。
- 实测三轮共 12 次 HTTP、HTTPS CONNECT 和 SOCKS5 请求，访问不同回显站点，均返回同一个出口 IPv4。
- 针对上游的 `TestSticky*` 测试覆盖：健康出口不轮换、无备用出口分流、传输故障重连原节点、节点消失后重选，以及平台不可达时保留原节点重试。

## 城市 ID 启动校验修复

- 复现 London 搜索结果包含 `018c8210-ce07-0f65-f306-5338d75314d6`，但默认城市列表不包含该 ID，导致旧版启动误报无节点。
- 显式 `exit.location_id` 改为通过 `/network/find-providers2` 按 ID 严格查询节点；使用与实际固定出口相同的能力选择条件，不再依赖默认列表。
- 回归测试覆盖搜索结果 → ID 校验、ID 大小写规范化、ID 优先于旧名称字段、真实无节点、拒绝地区回退及区分 API 故障。
- 使用现有 London 配置实际启动并通过 HTTPS CONNECT 访问外网成功。用户配置未修改，测试实例已停止。
- 全部项目测试、`go vet ./...` 和 Windows/Linux/macOS 构建通过。

## 连接日志与热点 DNS

- Windows 实机确认 ICS 的公用接口为 `utun88`、专用接口为 Wi-Fi 热点，IPv4 转发已启用。
- 旧版未提供 DNS 服务；查询宿主 TUN 地址 `172.31.255.1` 失败，宿主 UDP 53 端口由 SharedAccess 占用。
- 在热点和 TUN 双接口抓包，观察到手机向公共 DNS 的查询被 NAT 为 TUN 源地址，响应也经 TUN 返回。公共 DNS 地址本身不表示绕过隧道。
- 新增 TUN 虚拟 DNS 地址，默认在 `172.31.255.1/30` 网段使用 `.2`。UDP/TCP 监听位于 gVisor 网络栈，不占宿主端口；上游 HTTPS 也通过 ur.io 网络栈拨号。
- 独立临时 Wintun 接口实测：UDP 查询 example.com、TCP 查询 example.org 成功，同实例 HTTPS CONNECT 成功；未停止用户原有实例，测试实例和临时配置已清理。
- 实测普通 DNS 上游的 TCP 53 在所选节点超时，因此默认使用 `https://1.1.1.1/dns-query`，UDP/TCP 客户端查询均通过该 HTTPS 上游。
- 新增测试覆盖真实双用户态栈 UDP/TCP 往返、双向 IP/传输层校验和转换、UDP 响应截断、TCP 完整响应、取消关闭、上游失败 SERVFAIL、错误事务 ID、HTTPS DNS、TCP DNS 分段/乱序/重传、日志级别和出口切换日志。
- `go test ./...`、`go vet ./...`，以及 tunnel/proxy/config 的 `go test -race` 通过。Windows amd64、Linux amd64/arm64、macOS amd64/arm64 构建成功。
- 用户重启新版后，在实际 `utun88` 上再次验证 UDP/TCP DNS 成功。热点抓包确认手机向 `172.31.255.2` 发出查询并收到成功响应；同窗口未观察到物理网卡直接连接 `1.1.1.1:443`，urio 宿主进程连接为 URnetwork 443 通道。

## 随机选择、健康时保持出口

- 首次发现与故障重选请求最多 256 个候选，经过原有严格城市/平台可用性过滤后，用 `crypto/rand` 均匀抽取一个。去重并再次检查故障排除名单，保留 TCP/UDP 能力偏好。
- 关闭多候选并行评价；每次只测试抽中的一个，避免最快节点反复赢得启动竞争。按节点 ID 重连原出口的请求直接透传，不参与随机选择。
- 测试覆盖不同质量排名均能被选中、输入与响应元数据保留、城市回退拒绝、失败节点及中间节点排除、去重、原节点重连、空池和随机源/API 错误。
- 真实 London 发现返回 255 个符合要求的候选，三次独立抽取选中了三个不同节点。
- 两个独立用户态客户端分别获得 `82.108.110.231` 与 `5.101.150.223`，每个客户端连续两次 HTTPS 请求的节点及出口 IP 均保持一致。测试未创建原生 TUN，未修改配置、系统路由或用户运行中的实例。
- 全部项目测试、`go vet ./...`、tunnel 的 `go test -race` 通过；Windows amd64、Linux amd64/arm64、macOS amd64/arm64 构建成功。
- 上游 `TestSticky*` 回归通过，包含保持健康出口、关闭备用/定时轮换、传输中断重连原节点及节点消失后重新发现。
- 可选实网复测：`URIO_TEST_LIVE_RANDOM=1 go test ./internal/tunnel -run '^TestLiveRandomExitSelection$' -v -count=1`，使用当前配置/系统凭据（也可用 `URIO_TEST_CONFIG` 指定配置路径）。

## macOS 实机与 IP 分级选择（2026-11-24，首版记录）

此节记录首版的逐 IP 选择验证；现行批量选择行为见下一节。

- Apple Silicon macOS 本机完成 bootstrap、CGO 构建、`go test ./...`、`go vet ./...`；auth/config/ipsel/tunnel/proxy/jump 的 race 检查通过。
- macOS Keychain 临时凭据的写入、读取、删除通过；使用提供的账户完成实际登录，账户密码由交互登录保存至 Keychain。API Key 放在 Git 忽略的 `ipsel.json`，权限为 0600；源码、示例和文档未包含实际凭据。
- 通过 `dlopen` 加载真实 `libipsel.dylib` 并调用 C ABI。测试覆盖结构体布局、结果字段、线程局部错误、并发访问、关闭、非法类别和缺失动态库；C ABI fixture 在子进程中执行，避免 Windows 已加载 DLL 阻止测试目录清理。
- macOS amd64 CGO 构建并通过 Rosetta 运行；使用匹配的 x86_64 dylib 通过 ipsel/config/tunnel 测试。Windows amd64、Linux amd64 完成无 CGO 编译检查（此构建只能检查其他代码的可编译性，不能运行 IP 评级）；原生 CGO 动态库测试由三系统 CI 配置覆盖，本次未在 Windows/Linux 上实机运行新版。
- 保留严格城市、失败节点/中间节点排除、TCP/UDP 能力偏好和固定健康出口策略。逐个建立临时隧道测量真实 IPv4，再用 `ipsel_select` 评级；平台 tier 与城市仅用于交错检查，不能代替 IP 类别。
- 实网在第 8 个候选找到 1 级出口 `99.43.111.226` 并提前结束该轮。HTTP 转发、HTTPS CONNECT、SOCKS5 请求均返回该出口 IPv4。
- 回归覆盖 1/2 级提前停止、3/4/5 级按序回退、6 级/探测失败排除、同 IP 去重、数量/时间预算、取消、原出口重连，以及健康出口和连接建立期间的预取。SDK 的列举节点和获取连接参数分两阶段执行，两者复用同一个已评级候选。
- 最终实网回归使用单候选检查预算，验证无高质量候选时回退，连续两次请求使用同一节点及 IP，期间没有额外评级；测试通过后关闭客户端。
- 启动先等首个出口可用，再处理代理请求；同步 C 查询只能在候选之间停止。SDK 的发现、获取候选和重建超时均适配评级时间预算，健康检查间隔保持原值。
- 在 `/Users/xungeng/work.test/ip-sel` 增加可选 `http_proxy` JSON 字段，标准 C ABI 不变。urio 的回环代理复用绑定物理接口/加密跳板的拨号函数，只允许三家配置服务目标。Rust 测试覆盖显式代理转发、失败不回退直连、参数校验、代理地址变化不重置 API 额度作用域；27 个测试、clippy、真实 C ABI 与 C 编译链接运行检查通过，ARM64/Intel macOS 动态库已重建。
- 示例配置不再覆盖 macOS 的 `utun` 默认名称，补充 utunN 校验与实际接口名日志。IPv4/IPv6 utun 帧头、短帧和空包回归通过。当前用户没有免密 sudo，原生 utun 创建设备/路由的管理员实机测试未执行；本次没有修改系统路由或 DNS。


## 批量收集、选一与提前停止（2026-11-24）

- Go 先收集一批出口 IPv4 并去重，再调用新增的 `ipsel_select_best` C 接口；结果携带输入下标，精确映射回同一节点。默认最多 16 次节点探测；选择时间预算前半段用于收集，保留后半段用于评级，慢探测不丢弃已收集的 IP。
- ip-sel 使用最多 100 IP 的 ip-api 预筛批次，然后逐个完成风险检查，遇到首个 1/2 级立即返回一个结果；不开始后续候选风险检查或下一预筛批次。已发送的本批预筛不可撤回；当前 IP 的已配置风险服务仍全部检查，以保留原有分类规则。
- 新鲜 1/2 级缓存可免网络选用；无缓存优先于过期缓存。无 1/2 级时稳定回退至 3/4/5，重复 IP、非法 IP、离线排除、额度、证据复用及过期缓存降级规则保留。旧 `ipsel_select_many` 的全量评级行为不变。
- Rust 本地 HTTP mock 验证 201 IP 输入仅预筛首批 100 个即停止、首批无优质候选才进入下一批、风险查询在第一个 1/2 级停止、后续服务的不良信号不会被提前接受的结果掩盖。34 个 Rust 测试及 `cargo clippy --all-targets -- -D warnings` 通过。
- Go `go test ./...`、`go vet ./...` 通过；ipsel/tunnel 的 race 检查通过，覆盖先收集再单次提交、IP 去重及节点映射、收集预算、取消、健康出口、连接建立期间复用与错误结果拒绝。旧动态库缺少新符号时明确提示升级。
- 新接口真实 C ABI smoke、C 编译/链接/运行通过；Go 使用真实 ARM64 dylib 的测试通过，Intel dylib 的 ipsel/tunnel 测试经 Rosetta 通过。两种 macOS dist 已重建，`bin/urio` 和 `bin/libipsel.dylib` 已更新。
- 实网批量回归 `TestLiveRankedExitSelection` 通过（72.24 秒）：本轮探测 8 个节点、收集 2 个唯一 IP，仅一次批量选择；未找到 1/2 级，回退至 4 级 `23.246.184.30`，连续两次请求保持同一节点和出口 IP。客户端在测试结束后关闭。1/2 级提前停止与实际 HTTP 请求数量由本地 mock 验证，本次实网未遇到 1/2 级。
