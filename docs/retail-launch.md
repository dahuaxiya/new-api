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

## 单机资源与维护

中转站的 Nginx `server` 块引入 `deploy/retail/nginx-static.conf`，安装路径为 `/etc/nginx/snippets/luobocode-retail-static.conf`。仅 `/static/` 下的公开资源开启 gzip；有预压缩文件时优先使用，否则动态压缩。带内容哈希的资源缓存一年，普通文件继续重新校验；缺失资源返回 404，不能回落为 HTML。首页、发布信息、登录和 API/SSE 保持原策略。修改配置先运行 `nginx -t`，再平滑 reload，不需要重启应用。

容器绑定回环地址，TLS 入口交给 Nginx。模板限制 256 MiB 内存、0.75 CPU，设置 Go 内存目标及 Docker 日志轮转。这些是资源隔离设置，不是容量承诺；上线后以实际 RSS、延迟、在途请求和错误率决定并发数。

`POST /v1/responses` 和 `POST /v1/messages` 按解压后的完整 JSON 执行 `MAX_REQUEST_BODY_MB`（默认 128 MiB），包括 Base64 图片、历史消息和工具输出，不另设单图或累计图片字节限额。图片来源、格式与像素校验保持生效。旧变量 `RETAIL_RESPONSES_IMAGE_TOTAL_MIB` 不再生效。升级时在零售域名和独立端口给两个端点分别配置精确匹配的 `location`，将 `client_max_body_size` 与应用预算对齐，默认 `128m`，其余入口不变。运行 `nginx -t` 后平滑 reload。Nginx 限制收到的请求体，应用仍检查解压后的大小。

日志目录和 SQLite 数据位于独立持久化目录。备份使用 SQLite backup API 生成一致快照，不直接复制正在写入的 DB 主文件。升级保留前一版镜像和前端目录，先排空请求；代码回滚不得用旧数据库覆盖新写入。

供货白名单配置通过只读目录挂载，修改前校验后原子替换 `retail.json`。不要把容器单文件挂载当作可热更新配置。所有发布包保留源码、revision 与 SHA-256；切换前核对现场版本并取得后端、前端发布锁。

### 更换零售后端时保留入口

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
