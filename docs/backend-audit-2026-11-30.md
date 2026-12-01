# 后端现状核查（G-0）

> 核查日期：2026-11-30。<br>
> 核查对象：`PezMax/PezMax-Go` 基线 `upstream/main@0c6c4c4`（`build(desktop): macOS 仅发布 Apple Silicon 版本`）。<br>
> 方法：本机真实起 PostgreSQL 16 / Redis 7 / MinIO + `k_admin`，用 curl、psql、redis-cli 与独立桌面仓静态调用交叉核对；每条结论只落在「已验证 / 未实现 / 文档过期 / 假绿」四类。<br>
> 重跑脚本：`bash deploy/tests/audit.sh`（凭据全部读 `.env` / `k_admin/.env`，不写死密码；`--keep`、`--stop-redis`、`--skip-manifest` 可选；停 Redis 的 CACHE-04~08 段默认跳过，需显式 `--stop-redis`，本次运行使用了该参数）。<br>
> 「文档原话」列的行号指向基线 `0c6c4c4` 的文档；本次校正后行号会变化，复核时以基线为准。<br>
> 核查报告不影响业务代码、schema 与 CI；发现的问题只登记，不在本卡修复。

## 1. 汇总

- 抽检条目：**57** 条。
- **已验证 33** 条；**未实现 14** 条；**文档过期 7** 条；**假绿 3** 条。
- 假绿清单（为零也要写零，本次非零）：
  1. `GET /exam-file-audit/reported` 被举报复审队列：正常流程不可达。举报提交不改变 `file_status`，而队列要求 `file_status=3` 且存在待处理举报；`/datum/report/audit` 判属实时直接把文件置 3 并结案同一条举报，队列仍为空。
  2. `POST /exam-file-audit/audit` 复审端点：正常流程不可达（要求 `file_status=3` 且仍有待处理举报，二者互斥），只有人工改库造出前置状态才能调通。
  3. 「datum 七大子模块…已全部落地并通过 E2E」：审核工作台没有任何测试文件，CI 只跑默认单测，需要 `KADMIN_TEST_LIVE_URL` 的真库回归在 CI 中不会执行。
- 编号说明：§7 的 `STAT-*` 是报告条目编号，与 `audit.sh` 断言编号是两套体系（如报告 STAT-04=ETL 对应脚本 STAT-08）；完整对照表见 §7 开头。
- 启动与偏差：
  - compose 起 `postgres` / `redis` / `minio` / `minio-init`；`kadmin` 用 `cd k_admin && go run .` 跑在 `127.0.0.1:9033`，环境变量与 compose 对齐。原因是 `docker compose --profile app build kadmin` 在 apt 安装 LibreOffice 阶段退出码 100（基础镜像已拉到本地），与业务代码无关。
  - `minio/minio:latest` 已从公开镜像仓移除，compose 原样启动会拉取失败；本次用 `cgr.dev/chainguard/minio:latest`（内含 `mc`，MinIO RELEASE.2026-11-23）本地重打 `minio/minio:latest` 标签完成启动。该偏差本身是核查发现，见 `STAT-05`。
  - 测试账号/文件/举报/下载记录由脚本建随机后缀数据并在退出时清理；MinIO 对象保留在本地一次性桶（脚本注释已说明，`docker compose down -v` 可清空）。
  - 桌面端只做契约核对：从独立仓 `PezMax-Desktop@95931ad`（2026-10-24）提取实际调用路径并逐条打后端，未启动 Electron UI；`PezMax-Desktop/`、`PezMax-Agent/` 内嵌副本未作为核查对象。

### 抽检明细（按类别）

证据列优先给出 `文件:行`、curl 或 psql；计数/键值类条目另附 find/grep/redis-cli 的实际输出，作为可复核补充。`audit.sh → ID` 均指 `bash deploy/tests/audit.sh` 对应断言的实际输出。

## 2. 认证与会话

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| AUTH-01 注册与登录 | 桌面端认证子模块「已全部落地并通过 E2E」（`docs/pezmax-remaining-tasks.md:10`） | 随机账号注册 200，验证码+密码登录 200，返回不透明会话 token | `audit.sh → AUTH-01/05`；`curl -X POST /datum/user/register` → 200；`POST /datum/user/login` → `data.token` 非空 | 已验证 |
| AUTH-02 无会话 401 | datum 会话鉴权（`docs/pezmax-next-tasks.md:11`） | 不带 `Authorization` 请求 `getInfo` 返回 401 | `audit.sh → AUTH-08`；`curl /datum/user/getInfo` → HTTP 401 | 已验证 |
| AUTH-03 会话 TTL | `datumSessionTTLDefault = 120 * time.Hour`（`k_admin/internal/kadmin/datum_user_auth.go:25`），注释「five-day TTL」 | Redis 会话键 TTL=431997 秒（约 120 小时） | `k_admin/internal/kadmin/datum_user_auth.go:25`；`redis-cli TTL kadmin:vbenapi:auth:datum:datum:session:<sha256>` → `431997`；`audit.sh → AUTH-06` | 已验证 |
| AUTH-04 密码/密保重置 | 认证子模块已落地（`docs/pezmax-remaining-tasks.md:10`） | 验证码换密保问题 → 提交三组答案 → 重置密码 200；新密码登录 200 | `audit.sh → AUTH-09/11`；`curl /datum/user/securityQuestions` → 200；`curl -X POST /datum/user/resetPasswordBySecurity` → 200 | 已验证 |
| AUTH-05 改密使旧会话失效 | 会话值绑定密码哈希（`k_admin/internal/kadmin/datum_user_auth.go:438-458`） | 改密后同一旧 token 立即 401 | `audit.sh → AUTH-10`；`curl /datum/user/getInfo`（旧 token）→ HTTP 401 | 已验证 |
| AUTH-06 封号后存量会话失效 | 「封号必须即时生效。当前两处缺口…存量 datum 会话不失效」（`docs/pezmax-remaining-tasks.md:77-82`） | 管理端封号后同一 token 的 getInfo 立即 401「账号已被停用」；上传/下载/通知同链 401 | `audit.sh → AUTH-14`；`PUT /api/platform-users/{id}` status=0 → 200；随后旧 token `GET /datum/user/getInfo` → 401 `账号已被停用`；`k_admin/internal/kadmin/datum_user_auth.go:438-458` 每请求回查 `status='0'` 并 revoke | 文档过期（缺口已实现，旧清单需改口） |
| AUTH-07 封号后重新登录 | 封号需即时生效（`docs/pezmax-remaining-tasks.md:79`） | 封号账号带正确密码+验证码登录 403 | `audit.sh → AUTH-15`；`curl -X POST /datum/user/login` → HTTP 403 | 已验证 |
| AUTH-08 审核联动封禁 `banUser` | 「`POST /datum/report/audit/:reportId`…只有『属实→文件下架 status 3 + type-4 通知』，无封禁分支」（`docs/pezmax-remaining-tasks.md:81`） | 仍无封禁分支，举报审核只改文件状态与通知 | `k_admin/internal/kadmin/datum_report.go:286-327`（仅 `SetStatus`/通知）；`grep -rn "banUser" k_admin` → 0 命中；`audit.sh → REPORT-03` | 未实现 |
| AUTH-09 会话反向索引 | 任务五.4 建议 `SET <prefix>:datum:user:<uid> → token 列表` 或 SCAN（`docs/pezmax-next-tasks.md:156`） | Redis 只有按 token 哈希的会话键，没有 user→tokens 索引；封号靠每请求回查数据库而不是批量 DEL | `k_admin/internal/kadmin/datum_user_auth.go:57-62`（仅 `<prefix>:datum:session:<tokenHash>`）；`redis-cli --scan --pattern '*datum*'` → `…:datum:datum:session:<sha256>`、`…:datum:rank-state`、`…:datum:tree-state`，无 `datum:user:*` | 未实现 |

## 3. 下载链路

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| DL-01 Range 续传 | 「Range 断点续传 + ETag」（`docs/pezmax-next-tasks.md:10`） | `Range: bytes=0-9` 返回 206，`Content-Range: bytes 0-9/69` | `audit.sh → DOWNLOAD-01`；`curl -H 'Range: bytes=0-9' '/datum/download/file?fileId=<id>'` → 206 | 已验证 |
| DL-02 强 ETag | 同上（`docs/pezmax-next-tasks.md:10`） | `ETag: "datum-<fileId>-<size>"`，可供客户端 If-Range | `audit.sh → DOWNLOAD-02`；响应头 `ETag: "datum-1016-69"`；`k_admin/internal/kadmin/datum_activity.go:562-572` | 已验证 |
| DL-03 下载记录落库 | 「`ptmj_file_download` 记录」（`docs/pezmax-next-tasks.md:10`） | Range 下载后记录数 1 | `audit.sh → DOWNLOAD-03`；`psql -c "SELECT count(*) FROM ptmj_file_download WHERE user_id=<id> AND file_id=<id>"` → `1`；写入点 `datum_activity.go:548` | 已验证 |
| DL-04 服务端代理、无 presigned / 无边缘缓存 | 「无 presigned URL、无 X-Accel-Redirect」「零 `proxy_cache`」（`docs/pezmax-next-tasks.md:10`） | 下载由 Go 读 MinIO 对象后 `http.ServeContent` 输出；边缘模板无 `proxy_cache` | `k_admin/internal/kadmin/datum_activity.go:520-575`；`grep -c proxy_cache deploy/nginx.conf.template` → 0；`audit.sh → STAT-06` | 已验证 |

## 4. 审核链路

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| AUD-01 待审队列 | 审核工作台承载试卷/书签审核与批量过审（`docs/pezmax-remaining-tasks.md:104`） | `GET /api/exam-file-audit/pending` 可见新上传（`file_status=0`） | `audit.sh → AUDIT-01`；`curl …/pending?fileName=<name>` → 200 `data.total=1`；查询条件 `exam_file_audit.go:103-129` | 已验证 |
| AUD-02 批量通过 | 同上（`docs/pezmax-remaining-tasks.md:104`） | `POST /approve` 将 0→1，返回 `approved=1` | `audit.sh → AUDIT-02`；`psql "SELECT file_status …"` → `1`；`exam_file_audit.go:300-335` | 已验证 |
| AUD-03 按用户一键通过 | `approve-user` 端点（`k_admin/internal/kadmin/exam_file_audit.go:354-385`） | 一次通过该用户 2 个待审文件 | `audit.sh → AUDIT-04`；响应 `data.approved=2`；`psql` 两个文件均 `file_status=1` | 已验证 |
| AUD-04 驳回与通知 | 驳回原因必填并通知用户（`exam_file_audit.go` 路由注释） | 0→2，并生成 `notify_type='4'` 通知 | `audit.sh → AUDIT-03`；`psql "SELECT count(*) FROM ptmj_notification WHERE notify_type='4' AND material_id=<id>"` → `1` | 已验证 |
| AUD-05 菜单与权限码 | 「菜单自注册 + 权限种子」（`k_admin/internal/kadmin/bootstrap/permissions.go:68-69,366-371`） | 菜单 1 条、权限码 2 条均已入库 | `audit.sh → PERM-01`；`psql "SELECT count(*) FROM goadmin_menu WHERE uri='/exam-file-audit'"` → `1`；`psql "…slug IN ('system:file:audit:view','system:file:audit')"` → `2` | 已验证 |
| AUD-06 无权限 403 | 审核读写分别要求两条权限码（`bootstrap/permissions.go:366-371`） | operator 账号访问审核队列 403 | `audit.sh → PERM-02`；`curl -H "Authorization: Bearer <operator>" …/pending` → HTTP 403 | 已验证 |
| AUD-07 审核专用页面 | 「预计在 admin-web 重建一个审核专用页面…（见 P2 #15）」（`docs/pezmax-remaining-tasks.md:30`）；#15「计划重建」（`:104`） | 页面、端点、菜单、权限均已实装：`FileAuditView.vue` 1051 行，6 条路由 | `wc -l k_admin/admin-web/apps/web-antd/src/views/kadmin/components/FileAuditView.vue` → `1051`；`exam_file_audit.go:29-41` 注册 6 条；`audit.sh → STAT-07` | 文档过期 |
| AUD-08 被举报复审队列 | 队列＝`file_status=3` 且存在待处理举报（`exam_file_audit.go:18`） | 举报提交不改状态（仍为 1），队列 total=0；举报审核判属实后状态 3 但举报已结案，队列仍 0 | `audit.sh → REPORT-01/02/03/04`；`POST /datum/report` 后 `psql file_status` → `1`、`reported total=0`；`POST /datum/report/audit/{id}` 后 `file_status=3`、举报 `result=1`、`reported total=0` | 假绿 |
| AUD-09 被举报复审端点 | `POST /exam-file-audit/audit`（`exam_file_audit.go:442-527`） | 正常流程返回 400「该文件没有待处理的举报」；人工 `UPDATE ptmj_report SET result='0'` 后同端点 200，文件恢复 1、举报置 2 | `audit.sh → REPORT-05/06/07`；`curl …/audit` → HTTP 400；强制前置后 → 200 | 假绿（仅状态机不可达，端点本身可用） |
| AUD-10 审核工作台测试 | 「审核工作台的实装也没有自动化背书」（本卡背景） | 6 个端点、1051 行页面、0 个测试文件 | `k_admin/internal/kadmin/exam_file_audit.go:34-41`（6 条路由）；`audit.sh → STAT-04`；`grep -rl exam-file-audit k_admin --include='*_test.go'` → 0 | 未实现 |
| AUD-11 E2E 结论 | 「datum 七大子模块…已全部落地并通过 E2E」（`docs/pezmax-remaining-tasks.md:10`） | CI 只跑 `go test ./internal/kadmin/...`；真库回归 `TestDatumLiveDisableAfterLogin` 需 `KADMIN_TEST_LIVE_URL`，默认 `t.Skip`，CI 未设置该变量 | `.github/workflows/ci.yml:32`；`k_admin/internal/kadmin/datum_session_live_test.go:29-31`；`audit.sh → STAT-05` | 假绿 |

## 5. 缓存与降级

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| CA-01 Redis 用途 | 「共 5 类用途——JWT 刷新/黑名单、验证码+登录锁定+幂等、datum 会话、树/排行哈希缓存」（`docs/pezmax-next-tasks.md:11`） | 上述键均存在：refresh/blacklist、captcha、login-failure/lock、idempotency、datum session、rank-state/tree-state | `k_admin/internal/kadmin/auth_jwt.go:204-283`；`k_admin/internal/kadmin/security.go:152-169`；`k_admin/internal/kadmin/datum_user_auth.go:57-62`；`k_admin/internal/kadmin/datum_file.go:57-131`；`redis-cli --scan --pattern 'kadmin:vbenapi:auth:*'` 可见各前缀；`audit.sh → CACHE-03` | 已验证（文档枚举实际是 4 组，另有幂等键） |
| CA-02 排行真数据 | 「排行榜真数据是 SQL top50（`stats.go:28-50`），Redis 只是缓存层」（`docs/pezmax-next-tasks.md:11`） | `TopUploaders` 走 `ptmj_user` 聚合 `ORDER BY count DESC LIMIT`，上限 50 | `k_admin/internal/kadmin/modules/datum/stats.go:28-50`；`datum_file.go:644` | 已验证 |
| CA-03 排行 503 零降级 | 「Redis 不可用时排行直接 503…零降级」（`docs/pezmax-next-tasks.md:11,134,143`） | `docker stop redis` 后 `GET /datum/user/rank` → 503「排行榜暂不可用，请稍后重试」；恢复后 200 | `audit.sh → CACHE-04/08`；`datum_file.go:637`；Redis 恢复后 `curl /datum/user/rank` → 200 | 已验证 |
| CA-04 文件树 503 零降级 | 「文件树同链路」（`docs/pezmax-next-tasks.md:134`） | `docker stop redis` 后 `GET /datum/file/tree` → 503「文件树暂不可用，请稍后重试」 | `audit.sh → CACHE-05`；`datum_file.go:360` | 已验证 |
| CA-05 验证码/管理端鉴权的降级 | 文档只写排行/树的零降级（`docs/pezmax-next-tasks.md:134`） | Redis 停机时验证码 503；管理端带 JWT 的审核队列 500（auth storage unavailable），无本地降级 | `audit.sh → CACHE-06/07`；`curl /datum/user/captchaImage` → 503；`curl -H "Authorization: Bearer <admin>" /api/exam-file-audit/pending` → 500 | 未实现（降级能力缺口） |
| CA-06 树/排行缓存 TTL | 「`{hash,payload}` 哈希缓存」（`docs/pezmax-next-tasks.md:11`） | 两个键 TTL≈86400 秒（24h），与 `datumStateTTL` 一致 | `audit.sh → CACHE-03`；`redis-cli TTL …:datum:rank-state` → `86400`，`tree-state` → `86400`；`datum_file.go:83-131` | 已验证 |

## 6. 桌面端契约（独立仓 `PezMax-Desktop@95931ad`，2026-10-24）

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| DC-01 验证码 | 桌面端登录前取验证码 | `GET /datum/user/captchaImage` 200 | `audit.sh → CONTRACT-01`；`curl /datum/user/captchaImage` → 200 | 已验证 |
| DC-02 文件列表 | 桌面端文件列表调用 | `GET /datum/file/list?page=1&pageSize=5` 200 | `audit.sh → CONTRACT-02`；`curl '/datum/file/list?page=1&pageSize=5'` → 200 | 已验证 |
| DC-03 文件树 | 桌面端文件树调用 | `GET /datum/file/tree` 200 | `audit.sh → CONTRACT-03`；`curl /datum/file/tree` → 200 | 已验证 |
| DC-04 排行榜 | 桌面端排行调用 | `GET /datum/user/rank` 200 | `audit.sh → CONTRACT-04`；`curl /datum/user/rank` → 200 | 已验证 |
| DC-05 电子书列表 | 任务二契约 `GET /datum/ebook/list`（`docs/pezmax-next-tasks.md:50`） | 200，分页输出已过审电子书 | `audit.sh → CONTRACT-05`；`datum_ebook.go:149` | 已验证 |
| DC-06 书签列表 | 桌面端书签列表调用 | `GET /datum/bookmark/list?page=1&pageSize=5` 200 | `audit.sh → CONTRACT-06`；`curl '/datum/bookmark/list?page=1&pageSize=5'` → 200 | 已验证 |
| DC-07 通知列表 | 桌面端通知中心调用 | `GET /datum/notification/list?page=1&pageSize=5` 200 | `audit.sh → CONTRACT-07`；`curl '/datum/notification/list?page=1&pageSize=5'` → 200 | 已验证 |
| DC-08 我的下载 | 桌面端下载记录调用 | `GET /datum/desktop/download/list/{userId}` 200 | `audit.sh → CONTRACT-08`；`datum_activity.go:38` | 已验证 |
| DC-09 个人中心 | 桌面端个人资料调用 | `GET /datum/desktop/user/profile` 200 | `audit.sh → CONTRACT-09`；`datum_user_profile.go:31-43` | 已验证 |
| DC-10 我的收藏 | 桌面端收藏列表调用 | `GET /datum/desktop/favorite/list/{userId}` 200 | `audit.sh → CONTRACT-10`；`datum_activity.go:40` | 已验证 |
| DC-11 当前用户 | 桌面端登录后取用户信息 | `GET /datum/user/getInfo` 200 | `audit.sh → CONTRACT-11`；`curl /datum/user/getInfo` → 200 | 已验证 |
| DC-12 通知铃铛 | 「铃铛改接 datum popup 端点」（`docs/pezmax-remaining-tasks.md:36-40`） | `GET /system/notification/user/popup` 200 | `audit.sh → CONTRACT-12`；`datum_notification.go:37-39` | 已验证 |
| DC-13 `/common/upload` | 「FileUpload / ImageUpload / Editor…指向 Go 侧从未实现的 `/common/upload`」（`docs/pezmax-remaining-tasks.md:111`） | 后端 404，仍未实现 | `audit.sh → MISS-01`；`curl /common/upload` → 404 | 未实现 |
| DC-14 `approvePendingByUser` | 「原 Java 契约存在，Go 未实现」（`docs/pezmax-remaining-tasks.md:30`） | 旧端点 404；替代实现是 `/exam-file-audit/approve` 与 `/approve-user` | `audit.sh → MISS-04`；`curl /datum/file/approvePendingByUser/1` → 404；替代端点见 AUD-02/03 | 未实现（旧契约），已由审核工作台承接 |
| DC-15 缓存管理面 | 「Java `/monitor/cache` 7 个接口无对应；kadmin 无任何缓存运维入口」（`docs/pezmax-remaining-tasks.md:108-109`） | `GET /api/monitor/cache` 404 | `audit.sh → MISS-02`；`curl /api/monitor/cache` → 404 | 未实现 |
| DC-16 管理端个人中心 | 「当前管理员改密码/改资料…kadmin 仅有管理员重置他人密码」（`docs/pezmax-remaining-tasks.md:110`） | `GET /api/profile` 404 | `audit.sh → MISS-03`；`curl /api/profile` → 404 | 未实现 |
| DC-17 `/datum/security` 旧依赖 | 「桌面端已零旧后端依赖」（`docs/pezmax-remaining-tasks.md:10`） | 后端 404；独立桌面仓仍保留 `src/renderer/api/datum/security.js` 与 `views/datum/security/index.vue`，但路由未引用，属未清理死代码 | `audit.sh → MISS-05`；`PezMax-Desktop@95931ad` 中 `grep -rn "datum/security" src/renderer/router` 无命中，仅 view/api 互相引用；`curl /datum/security/list` → 404 | 文档过期（需限定为「无运行时依赖」，死代码仍在） |
| DC-18 内嵌入口模式 | 「`VITE_AUTH_ENTRY_MODE=admin`（`electron/main/index.js` 仍在读）——改为跳转/移除」（`docs/pezmax-remaining-tasks.md:105`） | 独立仓 `src/main/index.js:198,215` 仍在读取该变量 | `PezMax-Desktop@95931ad src/main/index.js:198,215`；后端无对应端点需求 | 未实现 |

## 7. 文档与工程面（静态图）

> 编号对照：本节 `STAT-*` 是报告条目编号，与 `audit.sh` 断言编号为两套体系——报告 STAT-01↔脚本 STAT-01、STAT-02↔脚本 STAT-02、STAT-03↔脚本 STAT-03、STAT-04↔脚本 STAT-08（ETL）、STAT-05↔脚本 STAT-09（MinIO 镜像）；STAT-06~STAT-09 为静态阅读结论，没有对应的脚本断言。

| 条目 | 文档原话 | 实际 | 证据 | 结论 |
|---|---|---|---|---|
| STAT-01 generated 模块数 | 「codegen 管理面 9 个 generated 视图已就位」（`docs/pezmax-remaining-tasks.md:10,75`）；「9 个管理页入口」（`:68`） | 14 个 generated 目录，registry 实际注册 13 个（product 目录未注册）；`/business` 下管理页菜单 14 条（含审核工作台）：bookmark、bookmark_favorite、bookmark_report、ebook、ebook_download、ebook_favorite、ebook_report、file、file_download、notification、platform_user、report、user_security | `find k_admin/internal/kadmin/generated -mindepth 1 -maxdepth 1 -type d \| wc -l` → `14`；`k_admin/internal/kadmin/generated/registry.go:7-19,35-143`（13 个 `Register`，无 product）；`psql "SELECT count(*) FROM goadmin_menu WHERE parent_id=26"` → `14`；`audit.sh → STAT-01` | 文档过期 |
| STAT-02 file_favorite | 「`ptmj_file_favorite` 是唯一没有管理入口的…generated 缺 file_favorite」（`docs/pezmax-remaining-tasks.md:73-75`） | 仍不存在 `generated/file_favorite`，registry 的 13 个注册模块中亦无 | `k_admin/internal/kadmin/generated/registry.go:7-19,35-143`（无 file_favorite）；`audit.sh → STAT-02`；`find … -name file_favorite` → 0 | 未实现（清单准确） |
| STAT-03 Swagger 端点数 | 「新增 `swagger_datum.go`：77 个 datum 桌面端端点」（`docs/pezmax-remaining-tasks.md:71,153`） | 实际 91 条 `@Router` 注解（审核工作台/电子书新增后未回填数字） | `k_admin/internal/kadmin/swagger_datum.go:22,982`（首尾 `@Router`）；`grep -rh '@Router' k_admin/internal/kadmin/swagger_datum.go \| sort -u \| wc -l` → `91`；`audit.sh → STAT-03` | 文档过期 |
| STAT-04 ETL 覆盖 | 「10 张 `ptmj_*` 表必须脚本化…」（`docs/pezmax-remaining-tasks.md:133`；#10~#14） | 仅有 `etl_users.sh`（用户/密保）与 `etl_bookmarks.sh`（书签/收藏/举报），MinIO 镜像、URL 重写、冒烟切换未做 | `k_admin/sql/etl_users.sh:1`、`k_admin/sql/etl_bookmarks.sh:1`；`find k_admin -iname '*mirror*' -o -iname '*etl*'` → 仅这两个脚本；`audit.sh → STAT-08` | 未实现 |
| STAT-05 MinIO 镜像 | README 启动方式 `docker compose --profile app up -d --build`（`README.md:341`），compose 使用 `minio/minio:latest`（`docker-compose.yml:55,76`） | `minio/minio:latest` 已无法从公开仓解析，原样启动会失败；本次用 Chainguard 镜像重打标签才起来 | `README.md:341`、`docker-compose.yml:55,76`；`docker manifest inspect minio/minio:latest` 失败；`audit.sh → STAT-09`；本机 `docker image inspect minio/minio:latest` 为本地重打标签 | 文档过期（部署说明需更新） |
| STAT-06 电子书占位表 | 「`ptmj_ebook`/`ptmj_ebook_download`/`ptmj_ebook_favorite` 三张占位表无任何运行时消费方」（`docs/pezmax-next-tasks.md:52`） | 已过期：`datum_ebook.go` 使用 `ptmj_ebook`、`ptmj_ebook_download`、`ptmj_ebook_favorite` 等；审核工作台 ebook 分支直接查询 `ptmj_ebook`/`ptmj_ebook_report` | `k_admin/internal/kadmin/datum_ebook.go:21,29,149,437`；`exam_file_audit.go:604-724`（静态阅读，无脚本断言） | 文档过期 |
| STAT-07 批量删除 | 「`DELETE /datum/file/:fileId`、`DELETE /datum/user/{userId}` 仅支持单个 ID，Java 契约为 `{fileIds}`/`{userIds}` 批量」（`docs/pezmax-remaining-tasks.md:107`） | 仍为单 ID 路由（`DELETE /datum/file/:fileId`；用户删除走 `/*rest` 单 ID 分发） | `k_admin/internal/kadmin/datum_file.go:208`；`datum_user_auth.go:405-427`（静态阅读，无脚本断言） | 未实现 |
| STAT-08 独立直传 | 「`POST /datum/file/upload` 独立直传…仅当 #15 需要附件直传时实现」（`docs/pezmax-remaining-tasks.md:112`） | 未注册该路由；`/datum/file` POST 仅 multipart 落库上传 | `k_admin/internal/kadmin/datum_file.go:201-214`；`grep -n 'file/upload' datum_file.go` → 0（静态阅读，无脚本断言） | 未实现 |
| STAT-09 XSS 请求体过滤 | 「kadmin 仅审计字段脱敏，无请求体清洗…评估后决定」（`docs/pezmax-remaining-tasks.md:113`） | 未发现请求体 XSS 清洗中间件；结论保持未实现 | `k_admin/internal/kadmin/app.go:105`、`k_admin/internal/kadmin/datum_auth.go:19`（中间件链无 XSS 清洗）；`grep -rn "XssFilter\|xss" k_admin/internal/kadmin` → 无请求体清洗实现（静态阅读，无脚本断言） | 未实现（清单准确，待评估） |

## 8. 新发现（不计入四类，建议另行立项）

1. **管理端平台用户列表返回密码哈希**：`GET /api/platform-users` 的每条记录包含 `password` 字段（bcrypt 值），生成器直接 `SELECT … password …` 并无脱敏。管理端登录后可见，属敏感信息暴露面；建议列表/详情投影排除 password，写入/改密走独立接口。证据：`k_admin/internal/kadmin/generated/platform_user/repository.go:36,97`；`curl -H "Authorization: Bearer <admin>" '/api/platform-users?page=1&pageSize=1'` → `data.items[0].password` 为 `$2a$10$…`。
2. **举报状态机与审核工作台契约不一致**（假绿根因）：`datumReportCreate` 不置 `file_status=3`；`datumReportAudit` 判属实时置 3 并 `SetResult` 结案，导致 `reported` 队列永远等不到「status=3 且 pending」的组合。修复方向二者择一：举报提交即置 3（保留 pending 举报供复审），或举报审核不直接结案、把「属实待下架」交给复审端点。证据：`k_admin/internal/kadmin/datum_report.go:127-167,286-327`；`exam_file_audit.go:143-190,442-527`；`audit.sh → REPORT-02/04/05`。
3. **MinIO 公网镜像下线**：部署链路依赖 `minio/minio:latest` 与镜像内 `mc`，目前公开仓已移除；需要固定可用镜像源或改为自建发布。证据：`docker manifest inspect minio/minio:latest` 失败；compose `docker-compose.yml:55,76`；本次以 `cgr.dev/chainguard/minio:latest` 重打标签完成核查。

## 9. 未覆盖范围（不做结论）

- 桌面端 Electron UI 未实机启动：只核对了独立仓调用的 12 个高频端点在当前后端的可用性（`DC-01`~`DC-12`）。
- 管理端「用户名+密码」登录未抽检：核查用 `KADMIN_JWT_SECRET` 自签的 admin JWT 验证鉴权/权限链，未验证登录页密码流程。
- `edge` profile 未起：QoS/限速仅做模板静态核对（`deploy/nginx.conf.template:63-88`），未实测分档限速。
- ETL 未执行：只确认脚本覆盖范围，未连 Java 原版库跑迁移。
- `PezMax-Desktop/`、`PezMax-Agent/` 内嵌副本未作为核查对象；桌面结论以独立仓 `PezMax-Desktop@95931ad` 为准。

## 10. 复现

```bash
cp .env.example .env
cp k_admin/.env.example k_admin/.env
# 填入本机随机凭据；不要提交 .env
docker compose up -d postgres redis minio minio-init
(cd k_admin && go run .) &
bash deploy/tests/audit.sh            # 缓存停机段需显式追加 --stop-redis
```

脚本输出约定：`PASS` 为已验证断言，`FIND` 为核查结论（文档过期/未实现/假绿），`ERROR` 才表示环境或断言异常；本次运行 `script_errors=0`。脚本退出时删除本次随机用户及其文件/举报/下载/通知/密保行，MinIO 对象保留在本地桶中。
