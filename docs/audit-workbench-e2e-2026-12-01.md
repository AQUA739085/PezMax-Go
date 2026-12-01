# 审核工作台端到端验收（G-2）

> 日期：2026-12-01。<br>
> 分支：`test/go/audit-workbench`（基线 `upstream/main@312441a`，即 G-0 核查及修订合并后）。<br>
> 范围：`internal/kadmin/exam_file_audit.go`、`internal/kadmin/datum_report.go`、新增 `exam_file_audit_test.go`、fake 测试库扩展。<br>
> 关联：G-0 报告 `docs/backend-audit-2026-11-30.md` 第 8 节第 2 条（举报状态机与审核工作台契约不一致）。

## 1. 假绿根因与修复

G-0 核查确认 `GET /exam-file-audit/reported` 与 `POST /exam-file-audit/audit` 在正常流程不可达：

- 举报提交（`datumReportCreate`）不改 `file_status`，文件仍为 1；
- 复审队列要求 `file_status=3` **且**存在 `result='0'` 的举报；
- `/datum/report/audit` 判属实时又直接置 3 并结案同一条举报。

二者互斥，只有人工改库造出前置状态才能调通。修复采用 G-0 建议的方向一：

1. `datumReportCreate` 成功落举报单后，将文件置 `file_status=3`（被举报待复审），同时保留 pending 举报供复审；随后失效树/排行缓存。
2. 调整校验顺序为「存在 → 自举报 → 重复举报 → 状态」：文件已进入 status 3 时，重复举报仍返回 409、自举报仍返回 400，避免误报 404。
3. 复审端点保持既有语义不变：`approve`（举报不实）→ 文件回 1、举报置 2；`reject`（举报属实）→ 文件置 2、举报置 1 并发送 type-4 通知。
4. 同步修正旧 `/datum/report/audit` 路径：举报提交已把文件置 3，该路径判「不属实」时必须恢复 status=1，否则文件会永久停留在不可见状态；`属实` 分支维持原语义（置 3 + 下架通知）。恢复动作仅在「该文件已无其他 pending 举报」时执行，避免提前放出仍有举报待审的文件。
5. 电子书举报同样修复（`datumEbookReportCreate` 置 `ebook_status=3`，允许已上架/被举报态补充举报）。复审（文件与电子书）对目标的**全部**待处理举报一次性结案，消除历史数据或并发提交导致的永久 pending 残留。

状态义未改：0 待审核 / 1 已通过 / 2 已拒绝（下架）/ 3 被举报待复审。`banUser` 审核联动封禁不在本卡，留给 G-1。

## 2. 测试覆盖

新增 `k_admin/internal/kadmin/exam_file_audit_test.go`，复用 `fakeDatumDB`（并扩展其待审/被举报队列、批量通过、按用户通过、最新待处理举报分支）：

| 用例 | 覆盖 |
| --- | --- |
| `TestExamFileAuditPendingQueue` | 待审队列只含 status=0 且未软删；fileName/fileType/user 过滤；分页 |
| `TestExamFileAuditReportedQueue` | status=3 且存在 pending 举报才入队；联查最新举报；无举报/已结案/status=1 均排除 |
| `TestExamFileAuditApproveBatchAndApproveUser` | 批量通过仅 0→1（已通过/已删/不存在不计）；按用户一键通过只处理该用户待审 |
| `TestExamFileAuditRejectAndReview` | 驳回 0→2 + type-4 通知；复审属实 3→2 + 举报 1 + 通知；复审不实 3→1 + 举报 2 无通知 |
| `TestExamReportStateMachineReachesReportedQueue` | 正常流程：举报提交 → status=3 且举报 pending → reported 队列可见 → 复审落地 |
| `TestDatumReportAuditNotGuiltyRestoresFile` | 旧审核路径判「不属实」→ 文件从 3 恢复 1，举报置 2 |
| `TestDatumReportAuditNotGuiltyKeepsStatusWhileOtherPending` | 仍有其他 pending 举报时不提前恢复上架；最后一条结案后才回 1 |
| `TestExamFileAuditReviewSettlesAllPendingReports` | 文件复审一次结清全部 pending 举报，仅发一次通知 |
| `TestDatumReportCreateAllowsAdditionalReporterWhileReported` | 被举报态可补充其他用户举报；同一用户重复仍 409 |
| `TestExamEbookAuditQueues` | 电子书待审/被举报双队列与关键词过滤 |
| `TestExamEbookAuditBatchAndUserApprove` | 电子书批量通过、按用户一键通过 |
| `TestExamEbookAuditRejectAndReview` | 电子书驳回；复审属实结清多条举报，复审不实无通知 |
| `TestExamEbookReportStateMachine` | 电子书举报提交 → status=3 → reported 队列 → 复审落地 |
| `TestExamFileAuditApproveInvalidatesTreeCache` | 通过后树哈希刷新（缓存确实失效） |
| `TestExamFileAuditPermissionEnforced` | 无权限 403；仅有查看权限时操作仍 403 |
| `TestExamFileAuditPermissionSeedsPresent` | `system:file:audit:view` / `system:file:audit` 种子存在 |
| `TestExamFileAuditRoutesRequireAuth` | 6 条路由无 token 均 401（路由与鉴权接线） |

运行：

```bash
cd k_admin
go test ./internal/kadmin/ -run 'TestExam|TestDatumReport' -count=1 -v
go test ./internal/kadmin/... -count=1
go test -race ./internal/kadmin/ -run 'TestExam|TestDatumReport' -count=1
```

本次结果（`TestDatumReportAuditLinkage` 走真实 Redis，无 compose 时跳过；其余全过）：

```text
--- PASS: TestDatumReportCreateListTimeline (0.01s)
--- SKIP: TestDatumReportAuditLinkage (0.01s)
--- PASS: TestDatumReportDeleteOwnPending (0.01s)
--- PASS: TestExamFileAuditPendingQueue (0.00s)
--- PASS: TestExamFileAuditReportedQueue (0.00s)
--- PASS: TestExamFileAuditApproveBatchAndApproveUser (0.00s)
--- PASS: TestExamFileAuditRejectAndReview (0.00s)
--- PASS: TestDatumReportAuditNotGuiltyRestoresFile (0.00s)
--- PASS: TestExamEbookAuditQueues (0.00s)
--- PASS: TestExamEbookAuditBatchAndUserApprove (0.00s)
--- PASS: TestExamEbookAuditRejectAndReview (0.00s)
--- PASS: TestExamEbookReportStateMachine (0.01s)
--- PASS: TestExamFileAuditReviewSettlesAllPendingReports (0.00s)
--- PASS: TestDatumReportAuditNotGuiltyKeepsStatusWhileOtherPending (0.00s)
--- PASS: TestExamReportStateMachineReachesReportedQueue (0.01s)
--- PASS: TestDatumReportCreateAllowsAdditionalReporterWhileReported (0.01s)
--- PASS: TestExamFileAuditApproveInvalidatesTreeCache (0.00s)
--- PASS: TestExamFileAuditPermissionEnforced (0.00s)
--- PASS: TestExamFileAuditPermissionSeedsPresent (0.00s)
--- PASS: TestExamFileAuditRoutesRequireAuth (0.00s)
PASS
ok  	github.com/GoAdminGroup/go-admin/internal/kadmin	0.263s
```

全量 `go test ./internal/kadmin/...`、`go vet ./internal/kadmin/...`、`go build ./internal/...`、`go build .`（CI 门禁 `go build -o /tmp/pezmax-kadmin .`）均通过；关键用例 `-race` 通过。

全包 `go test ./internal/kadmin/... -count=1` 亦全绿。

有效性证明：临时把 `permissionRequired` 的菜单回退分支改为不可达（`if false && !hasMenuPermission`），`TestExamFileAuditPermissionEnforced` 立即变红：

```text
--- FAIL: TestExamFileAuditPermissionEnforced (0.00s)
    exam_file_audit_test.go:349: GET /view status = 204, want 403
```

还原后重新变绿，证明断言不是空跑。

## 3. 真库走查步骤（compose）

本机无 Docker 时未执行下列步骤；有 compose 环境时按此走查，或直接以 `bash deploy/tests/audit.sh` 复核：

```bash
cp .env.example .env && cp k_admin/.env.example k_admin/.env   # 填本机随机凭据
docker compose up -d postgres redis minio minio-init
(cd k_admin && go run .) &                                     # 127.0.0.1:9033
bash deploy/tests/audit.sh                                      # G-0 断言，含 PERM-02 403
```

手工闭环：

1. 管理端登录，菜单进入「文件审核」。
2. 用户 A 上传文件（status=0）→ 待审队列可见 → 批量通过（0→1）或驳回（0→2，上传者收 type-4 通知）。
3. 用户 B 举报该文件 → 后端文件变 status=3、举报 `result='0'` → 「被举报复审」队列出现该文件。
4. 复审「举报属实」→ 文件 status=2、举报 `result='1'`、上传者收到 type-4 下架通知；复审「举报不实」→ 文件 status=1、举报 `result='2'`、无通知。
5. 无 `system:file:audit:view` / `system:file:audit` 的账号访问队列/操作接口 → 403。

可复核 SQL：

```sql
SELECT file_id, file_status FROM ptmj_file WHERE file_id = :id;
SELECT report_id, result, remark FROM ptmj_report WHERE file_id = :id;
SELECT notify_type, content, upload_user_id FROM ptmj_notification WHERE material_id = :id;
```

## 4. 已知限制

- 新增单测全部走 fake 内外存与 fake Redis，不依赖外部服务，可在 CI 默认 `go test` 中执行。
- 未在本卡内新增「真 PostgreSQL/Redis/MinIO」自动化链路；真库回归与 CI 服务容器由 G-4 承接。
- 管理员 JWT 路由级 403 的真实服务证据沿用 `deploy/tests/audit.sh → PERM-02`（G-0 已实测）。
- 电子书举报的同类假绿已在本卡一并修复（`datumEbookReportCreate` 置 `ebook_status=3`），并补齐 `kind=ebook` 的双队列、批量/按用户通过、驳回与复审单测；G-0 未抽检该链路，此处为扩展覆盖。
- 复审（文件/电子书）先改目标状态、再逐条结清举报；中途失败可能留下部分已结案/部分未结案的中间态。当前未引入显式事务，若后续要求强一致可再加事务包装。
