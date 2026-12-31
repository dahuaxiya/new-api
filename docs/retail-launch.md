# 中转站首版运行说明

本版使用独立 `SITE_MODE=retail` 进程、数据库、会话密钥和文件目录。首批充值采用兑换码，支付宝不配置。部署模板在 `deploy/retail/`，真实凭据不得写入仓库。正式构建与发布遵守根目录 `AGENTS.md`；模板本身不代表已经部署。

## 不配域名时的入口

可在同一 IP 上使用不同 HTTPS 端口，证书必须包含该 IP 并正常续期。托管站保留原有 Cookie 名，中转站使用 `new_api_retail_refresh` / `new_api_retail_has_session`，避免登录和退出互相覆盖。Cookie 名称不是跨应用安全沙箱，两站仍由同一运营者管理；独立数据库和会话密钥不可省略。

## 首批模型与价格

2026-11-15 核对 [OpenAI 官方价格页](https://developers.openai.com/api/docs/pricing) 的 Standard 档。金额单位为 USD / 百万 token：

| 模型 | 输入 | 输出 | 缓存读取 | 长上下文输入 / 输出 / 缓存 |
| --- | ---: | ---: | ---: | --- |
| gpt-6.1-sol | 2 | 10 | 0.1 | 4 / 15 / 0.2 |
| gpt-6-sol | 2 | 10 | 0.2 | 4 / 15 / 0.4 |
| gpt-6-astra | 10 | 50 | 1 | 20 / 75 / 2 |
| gpt-5.6-sol | 4 | 20 | 0.4 | 8 / 30 / 0.8 |
| gpt-5.6-terra | 2 | 12 | 0.2 | 4 / 18 / 0.4 |

总输入超过 272,000 token 时整笔请求使用长上下文价，缓存不能降低档位。通用缓存写入按输入价的 1.25 倍计；未验收 12 小时缓存保留和 Fast / Flex 等服务档，不将其宣称为已支持。GPT-5.6 Sol 是截至 2026-11-30 的官方促销价，期限后需重新核对，程序不会自动猜测新价。

模型价格使用现有表达式编辑器；销售分组 `retail` 的倍率默认 1，可在分组设置调整。例如 1.2 表示所有基础费用乘 1.2。请求预留时冻结价格与倍率，修改不追溯已结算账单。管理员已有显式定价不被新增默认价覆盖。

渠道只登记已核对定价、协议和供货归属的模型。上游列出模型不证明有余额或调用成功；未验收的聊天别名及图片生成模型不加入首批可售列表。

## 运营入口

- 渠道页：创建/修改上游；“供货总览”检查白名单资格；“中转账务”查看客户账单、上游调用和采购成本，按完整请求 ID 核对。
- 中转账务：三类记录独立翻页。`reserved` 不是收入，未知成本不是 0。超过 24 小时未更新的预留，核实无在途请求且上游未计费后才可填写原因释放；失败时保留审核内容，由服务器核对金额和状态。
- 兑换码页：管理员先在支付设置中自行确认项目现有的收费声明，再生成兑换码。兑换码金额是本站钱包额度，不会替上游账户充值。
- 用户钱包页：兑换后创建余额计费 API Key，使用本站 `/v1` 地址调用。上游无余额、请求失败时核对预留释放和钱包余额。
- 首版采购成本查看和核对已提供；成本登记继续使用 `docs/retail-api.md` 的 root API，未提供利润估算或自动账单导入。

### 访问统计与用户体验监控（可选）

以下统计仅在 `https://luobo.world` 生效，浏览器开启 Do Not Track 时不加载。页面地址只保留路由模板，不带查询参数和 Hash。OAuth、密码重置、钱包和支付回调不记 PV。

- Umami（`VITE_UMAMI_WEBSITE_ID`）自动统计首访、站内导航和前进后退。业务事件只发给 Umami，包括注册成功 `registration_success`、创建密钥 `key_created`、首次调用模型 `first_model_call`、充值到账 `topup_success`。这些事件的载荷不含账号、密钥、模型名、订单或金额。
- 百度统计（`VITE_BAIDU_TONGJI_ID`）在独立的 `/retail-analytics.html` 中自动记录首个可统计页面，之后由路由补报 SPA 浏览。发布时要保留这个静态文件，不能让它回退到主应用。
- 阿里云 RUM 使用原生 History、性能、静态资源、点击和 API 采集器。PV 单独发送，其他指标批量发送。除上述敏感页面外，登录和注册页也暂停 RUM。只保留允许的同站 API 路径、方法和性能指标、控件类别、JS 错误类型和行列号，不发送请求或响应正文、控件文本、原始报错和调用栈，不开启会话回放。RUM 使用匿名访客和会话标识，阿里云根据请求出口 IP 解析地域。
- GA4（`VITE_GA4_MEASUREMENT_ID`）只记录首页、模型广场和文档页。

**关联登录账号**在零售站确认登录后默认开启，无需用户逐项操作。`privacy_policy_enabled` 只控制设置页是否显示隐私政策链接。运营方需另行处理告知和适用的同意要求。前端不会将默认开启记作用户同意。

用户可在「账户安全 → 关联账号与页面访问记录」按平台关闭。关闭记录只对当前账号和浏览器有效，退出并重新登录仍会保留，清除浏览器站点数据后恢复默认值。未恢复登录、无法确认零售站模式、存储不可用或用户关闭关联时，新访问不附加相应账号标识。关闭关联不会删除平台已有数据。

开启后，Umami 的 Distinct ID 和阿里云 RUM 的单条页面浏览记录 `user.name` 使用用户名。百度统计使用页面级变量 `luobo_username`，保留原有访客标识码，免费版能否在明细展示须另行核对。邮箱、手机号等敏感格式的用户名不发送。用户名变更可能使同一账号的记录分开。GA4 仅使用站内数字账号编号作为 `user_id`。前端不补报历史访问，各平台仍按自身规则合并会话。

首次调用和充值依赖同一浏览器观察到的服务端结果，首次读取只设基线，不追报历史。工作台完成任务或账号累计请求数从零变为正数时记首次调用。确认新入账流水才记充值。站外调用、跨设备付款或两次刷新之间的多笔入账可能延迟、合并或漏记，统计不能代替服务端用量和账单。

零售站构建时通过 `VITE_ALIYUN_RUM_ENDPOINT` 注入杭州工作空间 `luobo` 应用的 Web v2 上报地址。只使用控制台生成的浏览器端地址，不要填写 AccessKey 或将地址提交到仓库。清空该变量后重新构建、发布即可停用 RUM。

发布后在云监控 2.0 → 杭州工作空间 → 用户体验监控 → `luobo` 核对新会话、路由和地域。登录回调没有 PV 是预期行为，登录结果仍以服务端审计日志为准。

## 单机资源与维护

中转站的 Nginx `server` 块引入 `deploy/retail/nginx-static.conf`，安装路径为 `/etc/nginx/snippets/luobocode-retail-static.conf`。仅 `/static/` 下的公开资源开启 gzip；有预压缩文件时优先使用，否则动态压缩。带内容哈希的资源缓存一年，普通文件继续重新校验；缺失资源返回 404，不能回落为 HTML。首页、发布信息、登录和 API/SSE 保持原策略。修改配置先运行 `nginx -t`，再平滑 reload，不需要重启应用。

容器绑定回环地址，TLS 入口交给 Nginx。模板限制 256 MiB 内存、0.75 CPU，设置 Go 内存目标及 Docker 日志轮转。这些是资源隔离设置，不是容量承诺；上线后以实际 RSS、延迟、在途请求和错误率决定并发数。

`POST /v1/responses` 和 `POST /v1/messages` 按解压后的完整 JSON 执行 `MAX_REQUEST_BODY_MB`（默认 128 MiB），包括 Base64 图片、历史消息和工具输出，不另设单图或累计图片字节限额。图片来源、格式与像素校验保持生效。旧变量 `RETAIL_RESPONSES_IMAGE_TOTAL_MIB` 不再生效。升级时在零售域名和独立端口给两个端点分别配置精确匹配的 `location`，将 `client_max_body_size` 与应用预算对齐，默认 `128m`，其余入口不变。运行 `nginx -t` 后平滑 reload。Nginx 限制收到的请求体，应用仍检查解压后的大小。

日志目录和 SQLite 数据位于独立持久化目录。备份使用 SQLite backup API 生成一致快照，不直接复制正在写入的 DB 主文件。升级保留前一版镜像和前端目录，先排空请求；代码回滚不得用旧数据库覆盖新写入。

供货白名单配置通过只读目录挂载，修改前校验后原子替换 `retail.json`。不要把容器单文件挂载当作可热更新配置。所有发布包保留源码、revision 与 SHA-256；切换前核对现场版本并取得后端、前端发布锁。

### 零售双实例蓝绿发布

蓝槽 `127.0.0.1:3002`、绿槽 `127.0.0.1:3003`，每次只将一个槽位作为新请求的目标。预热期间旧版照常服务。入口平滑切换后，新连接直接到新版，不使用准入队列，也不重放 POST。已由旧 worker 接收的请求、正在上传的请求体、SSE 和已升级的 WebSocket 留在原实例；同一条 WS 后续发送的帧不会迁移。HTTP keep-alive 可能重连。**切流成功和旧版回收分别记时**，后者可能晚很多。

**启用条件。** 仅支持同一 Linux 主机上的本地 SQLite WAL、固定的 `SESSION_SECRET` / `CRYPTO_SECRET`、只读私有目录、关闭批量更新和内存缓存。预留两套容器的内存、CPU、文件句柄和磁盘空间；不能复制一份 DB 分别写。两版必须已在临时库验证可并发读写同一结构、兼容钱包预留和结算、前后端协议和权限策略。候选以 `NODE_TYPE=slave` 启动，跳过主节点自动迁移和策略初始化。除下述已验证的增量变更外，需要改表、迁移配置、更新内置权限、依赖单进程锁或要求跨实例精确限流的版本不能直接使用。缺少兼容性证据时停止发布，不自动退回单容器模式。

**rc.53 兼容迁移。** 发布机及演练镜像的 Python 需支持 `sqlite3`。核对备份、挂载和 WAL 配置后，发布器在发布锁内、启动候选前以写事务补齐 `quota_data` 的 `cache_read_tokens` 和 `cache_creation_tokens`（默认 0），以及 `idx_system_tasks_type_id`、`idx_audit_time_event` 两个索引。建索引期间会占用写锁，须先在相近规模的副本上核对写入延迟。遇旧敏感词配置、结构冲突或拿不到锁时停止，不能手工删配置绕过检查。预热后切流前再次只读核对；预热失败或回退版本时保留已提交的新列、索引及其中的数据。

**请求响应日志。** 管理员打开详情时，先查看每段最多 16 KiB 的预览和最多 256 个内嵌图片索引。一次只取选中的一张位图；远程 URL 不会由服务器代取。预览截断或失败时可手动下载留存的完整 JSON，采集时的脱敏和保留期限不变。此功能只减少查看详情的传输量，不改变用户上传或上游请求大小。

**首次安装须另行授权。** 仍按根目录规范核对已推送的 `release`、线上祖先、现场版本、入口、摘要、其他站点和四把锁。保留原容器及原配置备份，不重启应用。

1. 先确认现有准入片段是 `DIRECT`、没有排队探针、没有强制 `worker_shutdown_timeout`、`3003` 空闲。保留原来的准入片段文件供状态检查，创建 root 所有的 `/var/lib/luobo-retail-admission`。在 `/opt/new-api-retail/private/retail-task-owner` 写一行 `blue <当前实际 VERSION>`，以换行结尾，容器仅可读。旧的 `new-api-retail` 是首次蓝槽；后续容器分别为 `new-api-retail-green` 和 `new-api-retail-blue`。
2. 安装 `deploy/retail/luobo-retail-backend.conf` 到 `/etc/nginx/snippets/`。将两个零售入口及共用片段中相邻的 `include .../luobo-retail-admission.conf;` 和 `proxy_pass http://127.0.0.1:3002;` **一起**换成 `include /etc/nginx/snippets/luobo-retail-backend.conf;`，不改变鉴权、WS、缓冲、超时、请求体或其他站点。核对 `nginx -T` 中所有实际零售路径后 `nginx -t`、平滑 reload，分别实测 `443` 和 `11443` 仍指向原版。原来的示例 `nginx-proxy.conf` 仅供单容器模式。
3. 保留 `compose.yaml` 和 `compose.override.yaml` 作为已审阅的基础配置，确认 Compose 支持 `!override`。发布器生成独立项目的 `compose.blue.yaml` / `compose.green.yaml`，只覆盖镜像、容器名、回环端口、版本和节点角色。以后读取活动片段、容器 ID、进程启动时间和 `release.json` 判断线上基线，不能再固定检查原容器名、`3002` 或原 override 中的镜像。不要运行默认项目 `compose up/down`。

**发布器接入。** 从候选源码包提取并校验 `retail_blue_green.py` 和 `retail_cutover.py`，由原发布器调用，不提供免校验的独立切换命令。`acquire_locks()` 是发布器已有的上下文管理器，按 `PUBLISH_LOCKS` 的顺序取得后端、前端四把锁并返回文件句柄，离开时释放。`image_id` 是经核实的本地 Docker image ID，不是 tag。

```python
from retail_blue_green import BlueGreen

release = BlueGreen()
with acquire_locks() as locks:
    receipt = release.promote(locks, old_version, version, image, image_id, verify, revision=revision)

retired = release.retire_when_drained(acquire_locks, version, verify, seconds=600)
```

现场发布器预先准备并校验 `/var/www/new-api-retail/<version>`，其中 `release.json` 的 `branch` 为 `release`，`revision` 和 `backend_revision` 均为候选完整提交号，`frontend_revision` 如实记录前端版本。发布器实现 `verify(phase, container_name)`，任一不符须抛异常。`ingress`、`published` 和 `retire` 三个阶段完成其他检查后，调用 `return release.read_ingresses({443: domain_name, 11443: port_entry_host})`。两个参数分别取自已核对的域名和独立端口证书对应的域名或 IP，不带协议或端口。探针只连本机 Nginx，校验证书和主机名，返回两个实际版本。使用私有 CA 时指定 `cafile`，保留公网独立复核。

- `baseline`：启动候选前复核远端 SHA、线上祖先、当前指针、镜像和可执行文件、配置、挂载、资源、同库兼容性、其他站点和现场发布锁。首次从旧单实例切入时须确认无在途 Studio 后台生成，原进程没有等待脱离 HTTP 的生成任务的能力。
- `candidate`：切流前再次核对基线和候选实际进程、容器配置差异、版本以及依赖。零售蓝绿实例启动时开启全部 Key 的失败采样，关闭指定会话采样。切流前后直连回环端口读取 `/health/ready` 的 `X-Retail-Capture: failures-only`，仅当当前内存策略完全匹配时才有该头。Nginx 不转发该头。各槽位分别保存诊断文件，切流后旧样本不在新版列表中。
- `ingress` 核对流式访问、其他站点和候选目录摘要，用两个入口的新连接检查 `/health/ready` 及 `/api/status` 的零售模式和精确版本。通过后 `BlueGreen` 原子切换前端指针。
- `published` 复核管理后台、前端资源、失败采样运行态及两个入口，按版本幂等保存正式发布回执。
- `retire`：重新验证已发布前后端和两处入口，确认旧实例没有未处理的脱离 HTTP 的工作。共享 Nginx 的旧 worker 全部退出、旧端口没有活动连接后才对原 ID 执行不限时的优雅停止。旧版正常退出后才原子更新任务指针；新版接管调度、清理及刷新任务，不再启动第二份定时任务。旧容器退出前，同一 Studio 任务的内存增量与取消操作不能跨进程转移，轮询等旧版写入终态。保留前一版本源码、镜像及前端。

**异常和续跑。** 预热不通过，入口仍指向旧版。核对未接流候选的 ID、版本和配置后仅处理该候选。`blue-green.json` 位于上述状态目录，存在时禁止覆盖槽位。`switching` 表示实际接管结果未确认，`frontend` 表示前端指针切换或验收尚未确认。保留两版，核对现场后在锁内调用 `release.confirm_ingress(locks, version, verify)`。它会重新核实两处入口、worker、容器身份和启动时间，已切换的指针只做验收。`draining` / `stopping` 可用相同版本继续调用 `retire_when_drained`。等待期间释放发布锁。返回 `False` 时保留回执，安排再次收尾，不强杀旧进程。共用 Nginx 的其他站点长连接也可能延后回收。容器重启、异常退出、前端发布失败或任务交接未确认须人工核对，不能自行回滚、切换任务归属或恢复旧库。

**隔离演练。** 在下节的 VM 中进入 `deploy/retail`，另设 `RETAIL_HANDOFF_TEST_BINARY` 为匹配 VM 架构的 Linux New API 绝对路径，运行 `python3 -B -m unittest -v test_retail_blue_green test_retail_cutover test_retail_safe_release`。合成服务覆盖旧 SSE、WS 和新版 POST 重叠、预热失败、入口验收异常、退出失败和中断续跑。应用用例使用临时 SQLite，连续切换三次。设置 `RETAIL_HANDOFF_TEST_LEGACY_BINARY` 可指定首次交接前的旧版二进制，否则全程使用同一次构建的不同 `VERSION`。就绪检查和任务接管通过不能证明所有业务兼容。

### 更换零售后端时保留入口

> **旧单容器方案，仅供识别迁移前的配置和隔离测试。禁止用于萝卜零售生产发布。** 如蓝绿发布的前提不满足，保持现网不动，不执行以下安装、切换或重试步骤。

正常运行时准入片段只有一行注释，请求仍由 Nginx 直接发给原来的 `127.0.0.1:3002`。只有换版时，新请求才等待一个**没有客户请求头和正文**的内部 `GET /health/ready`；排队的是探针，不是模型请求。旧连接仍能完成。旧 worker 或直连后端的连接在 8 秒内没有排空，就放弃本次换版、让排队请求继续走旧版，不强断 WebSocket 或 SSE。共用 Nginx 的其他站点有长连接时也可能延期。已有额外 `auth_request` 鉴权、`satisfy any` 或会强制关闭旧连接的 `worker_shutdown_timeout` 时，不启用这套流程；不要为了发布杀 worker 或删除访问控制。

首次启用须单独授权安装，**不更换容器**：

1. 从已推送 `release` 的确切提交安装 `deploy/retail/retail_cutover.py` 到 `/usr/local/libexec/luobo-retail-cutover.py`，两个 `luobo-retail-admission.{service,socket}` 到 `/etc/systemd/system/`，两个 `luobo-retail-*.conf` 到 `/etc/nginx/snippets/`。文件归 root、模式 `0644`。创建 root 所有的 `/var/lib/luobo-retail-admission`（`0755`）及空 `gate.lock`（`0644`）；版本标记由发布器写入。确认回环 `13002` 空闲、Nginx 有 `http_auth_request_module`、系统有 `/usr/lib/systemd/systemd-socket-proxyd`。
2. 在**每个零售 server 块**引入 `luobo-retail-release-probe.conf`；每个 `proxy_pass http://127.0.0.1:3002;` **紧前**引入 `luobo-retail-admission.conf`。保留现有 WS Upgrade、SSE、请求体上限、静态文件和超时配置；托管站 `3001` 不变。不要拿示例覆盖现场 Nginx 配置。执行 `systemctl daemon-reload`，只启用并启动 `luobo-retail-admission.socket`；先 `nginx -t` 再平滑 reload。对域名和旧端口分别验证真实 `/health/ready`、原版本及内部路径从公网不可访问。
3. 以后由原发布器在校验远端 `origin/release`、线上祖先、镜像/源码摘要、四把发布锁和批准的 Compose 差异之后，**用下面的调用替换原先的 `os.replace` + `docker compose up`**，不要再二次运行 Compose。把本次源码包内已核验的 `deploy/retail/retail_cutover.py` 按原名放在本次发布脚本旁供导入；不要改写上次发布回执里的脚本。`candidate` 为 `/opt/new-api-retail/.override-<VERSION>.yaml`。检查运行镜像、进程 SHA、前端指针、收据及公网流式请求的步骤照旧。

```python
from retail_safe_release import release_retail
attempts = release_retail(locks, old_version, version, candidate, expected_config, verify)
```

一并从同一源码包提取并校验 `deploy/retail/retail_safe_release.py`。`verify()` 必须在持锁期间复核现场基线和远端 `release` SHA，任何变化都要抛出异常。每轮先保持直通，最多等 20 秒寻找零售端口空闲窗口，随后由 `retail_cutover.py` 保护交接。只有排空超时、候选文件仍在、旧版健康且恢复直通、上一轮探针代理退出后才重新择时，最多三轮。三轮仍忙就延期，不自动断连。替换已开始时禁止自动重试。回执保存实际尝试次数。

切换失败时，先核对正在运行的镜像和站点版本。替换开始后闸门只允许记录的新版本，不自动切回旧镜像，也不恢复旧数据库；发布进程意外退出也遵守这条规则。如果新版随后恢复健康，已启用的闸门会放行就绪探针。操作员在发布锁内重新验证实际版本和 `/health/ready`，再将准入片段恢复为随版本交付的 `luobo-retail-admission.conf`、执行 `nginx -t` 和平滑 reload。不能通过直接关闭闸门跳过版本核对。

这是单写部署。发布器从激活 socket 起给排空、换容器和验证新版共用 45 秒；入口探针的监听队列上限为 256，读取超时为 55 秒。客户端自己的超时可能更短，队列满或新版迟迟不就绪时仍可能报错。耗时迁移、持续不退出的连接或不能在这段时间内启动的版本，需要另约维护窗口。

发布演练只在隔离的 Linux VM 运行。以 root 运行 `python3 deploy/retail/test_retail_cutover.py -v`，须设置 `RETAIL_HANDOFF_TEST_NGINX` 为测试 Nginx 可执行文件的绝对路径，`RETAIL_HANDOFF_TEST_IMAGE` 为 VM 内已有且含 Python 3 标准库的测试镜像，并安装 systemd、`ss` 和 Docker Compose。演练使用临时端口与合成请求，不读取客户钱包，也不调用模型供应商；少了镜像会跳过换容器用例，不能算完整通过。
