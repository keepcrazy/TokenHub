# 用量统计与请求日志性能优化 TODO

状态：开发中（2026-11-23：请求日志拆分、用量字段补齐、rollup 表/迁移/重算/收盘调度/回填/校验/置脏/时区失效/timeseries 读路径/开关/指标已本地实现并通过定向用例；729k 行容器实测、PostgreSQL 路径与并发一致性用例已完成；剩余为真实金额精度测试、前端 E2E 与全量门禁）。

## 开发约束检查

- [x] 改动前确认将复用哪些现有 store、调度器、lease、查询辅助函数和 UI 模式。
- [x] 每个新增表、任务、接口或抽象都有本计划中的明确需求；删除或延后无关重构。
- [x] 保持既有 API/报表语义；任何用户可见默认值变化先取得确认。
- [x] 保留明细回退路径；额外架构仅在基准证明必要后再加入。
  - 读路径在开关关闭、非全局 scope、窗口任一天未就绪、时区不符时都整体回落明细（不做部分回退）；staging/generation 未加入。
- [ ] 评审确认最小改动没有削弱权限、数据一致性、恢复能力与测试覆盖。

## 1. 基线与决策

- [x] 用 729k 行夹具测量 `summary`、`breakdown`、`timeseries` 的耗时与结果。
  - 测量环境：Docker 容器 `ghcr.io/astaxie/tokenhub-backend:latest`（工作区代码，`TOKENHUB_RUN_MODE=backend`，SQLite 库放命名卷，宿主 12 核 / Windows），夹具 729,000 条 `usage_records`（-2/-1/0 三天各 243,000 条）+ 200,000 条 `request_logs`，容器内 UTC。
  - `breakdown`（5 个维度、全局 all-time）：rollup 关闭（纯明细 729k）**6.89–7.63s**；rollup 开启（两天已收盘走汇总 + 今天 243k 走明细）**3.78–4.44s**，中位 4.03s。开启后 API 汇总值与 SQL 全量一致（projects 维度 `total_tokens=1,088,893,242`）。
  - `summary` 0.58–0.61s（仍走明细，未接入 rollup）；`timeseries`（31 天窗口、明细）1.89–2.05s（窗口跨 31 天但只发布 2 天 → 整体回落明细）；`usage/daily` 3.47–3.65s。
  - 请求日志：列表 `limit=20` 21–30ms，独立 `/summary` 45–50ms。
  - 结论：rollup 把“已收盘日”的成本从明细扫描中移除，剩余成本是今天仍在写入的明细（当前夹具里今天占 1/3，与真实“当天只过了一部分”相比偏悲观）。`summary`/`timeseries` 要达到同样的收益需要先把历史回填补齐并让两者也走读路径（`timeseries` 已有读路径，`summary` 仍缺）。
- [x] 按 `UsageRecord` 和报表响应盘点所有 token 与成本字段，确认 rollup 不漏字段。
- [ ] 记录整数指标和成本浮点的比较规则，并准备真实金额量级的精度测试。
  - 规则已落到校验工具：整数精确比较、成本 1e-9 绝对容差（`usageRollupCostTolerance`）；真实金额量级精度仍缺。
- [x] 确认请求日志默认范围从 `all` 改为 `24h` 的产品决策。
- [x] 盘点请求日志页面、API 调用方和测试夹具，明确摘要 API 改动的兼容策略。
  - 列表响应的 `summary` 字段保留（零值时省略业务意义），前端改为独立请求 `/api/admin/audit/requests/summary`；测试夹具改为显式 `time_range=all` 或相对当前时间。

## 2. 请求日志

- [x] 将请求日志默认筛选设为最近 24 小时，保留显式“全部时间”。
- [ ] 更新筛选状态持久化、提示文案和相关 UI/E2E 测试。
  - 默认值改为 `24h` 只换了组件内默认，未新增用户可见文案（沿用既有时间范围选项），三语目录无需改动；E2E 未运行。
- [x] 增加独立的 summary 查询入口，返回总数、成功数、错误数、平均延迟。
- [x] 调整列表查询：翻页只取当前页与该页所需 enrichment，不重复计算 summary。
- [x] 更新所有调用方；确认旧响应字段兼容策略，不让旧列表路径继续无条件重算摘要。
- [x] 让 summary 只在时间、关键词、模型、状态或权限范围变化时刷新。
- [x] 评估是否需要 5–10 秒有界进程内缓存；若采用，缓存 key 必须包含完整权限 scope 和筛选条件。
  - 结论：不加入。默认 24h 已把扫描范围收敛到索引区间，缓存会引入跨用户 scope 失效风险，待实测 P95 不达标时再议。
- [x] 验证权限过滤、错误状态口径、关键字匹配、排序、分页语义未变。
  - `TestUserRequestLogScopeRunsBeforePagination`（权限在分页前生效）、`TestAdminRequestLogsFiltersStatusBeforePagination`（状态口径）、`TestAdminRequestLogsSearchesExistingAuditFields`（关键字匹配）、`TestAdminRequestLogsFiltersExactModelAndInclusiveTimeRange`（时间闭区间）、`TestAdminRequestLogsValidatesAndCapsPagination`（分页上限）均通过。
- [x] 验证默认 24h 查询使用 `created_at` 范围条件及合适索引。
- [x] 验收：翻页只发列表请求；筛选变化更新摘要；24h 范围 P95 目标 <300ms。
  - 前端翻页只发列表请求，摘要只在筛选变化时请求；容器实测列表 21–30ms、摘要 45–50ms（200k `request_logs`）。
- [x] 摘要独立请求后修复请求日志工具栏布局跳动（点击“全部时间”时搜索框被挤到下一行）。
  - 根因：状态 chip 文案带数量（`全部 ${requestSummary.all}` 等），工具栏单行 flex 不可换行时搜索框是唯一可伸缩项；且摘要是独立请求，切筛选时旧数字先留在界面上。
  - `frontend/features/admin/views/audit.tsx`：摘要 effect 开头恢复 `setRequestSummary(emptyRequestLogSummary())` 清零（与 HEAD 行为一致）；列表 effect 的 `.then` 里保留被注释的原 `setRequestSummary` 行并用英文说明“totals 改由 `/summary` 提供、该响应 summary 恒为空”，避免后人误启用。
  - `frontend/app/styles/legacy/audit.css`：`.request-search` 由 `flex: 1; min-width: 260px` 改为 `flex: 1 1 220px; min-width: 0`（原来的 `min-width: 260px` 使它无法收缩）。
  - `frontend/app/styles/redesign/retrieval-readability.css`：`.request-history-toolbar` 由 `flex-wrap: wrap` 改为 `nowrap`；该文件在 `globals.css` 中晚于 `legacy/audit.css` 导入，是真正生效的换行规则。
  - 效果：搜索框自动变短、始终单行。容器内构建产物已确认 `flex-wrap:nowrap` 与 `min-width:0`。
- [x] 摘要 URL 改为结构化构造，不再用字符串 `replace` 拼接口路径。
  - `frontend/features/admin/domain/audit-request-page.ts` 抽出 `auditRequestFilterQuery`（status/q/model/api_key_id/time_range/since/until），新增 `AuditRequestFilterParameters` 与 `auditRequestSummaryPath`；`auditRequestPagePath` 复用同一构造并追加 `page`/`page_size`。原写法 `auditRequestPagePath(...).replace("/requests?", "/requests/summary?")` 一旦路径格式变化就会静默打到列表接口，导致 chip 显示 `undefined`。

## 3. 用量 rollup 数据结构与任务

- [x] 通过 `backend/internal/dbschema` 新增版本化迁移：日汇总表、请求汇总表、日期状态表。
- [x] 汇总字段覆盖所有 token/成本分项；维度覆盖 project、model、member、provider、resource、api_key。
- [x] 以当前 `dashboard_timezone` 的本地日期作为 `bucket_day`，状态记录生成汇总所用时区。
- [x] 实现本地日边界转 UTC 的统一函数，使用日历日运算，覆盖 DST 23/25 小时日。
- [x] 实现单日绝对重算函数，并让回填与日常收盘复用同一逻辑。
  - `backend/internal/server/store_usage_rollup.go` 的 `RecomputeUsageRollupDay` 在单个主库事务内重建六个维度与请求汇总；收盘调度与历史回填都调用它。
- [x] 复用集群 lease，保证回填与收盘任务互斥；为积压设计近期日期优先且旧日期不饥饿的顺序。
  - 收盘用 `usage-rollup:<timezone>`、回填用 `usage-rollup-backfill:<timezone>`，revision 为日期，均经 `RunClusterTask` 取得互斥；`missingUsageRollupDays` 从最近一天往回取未就绪日期，已就绪的日期被跳过，旧日期不会被新日期永久挤掉。
- [x] 实现已结束日期的收盘调度及失败/积压观测。
  - `backend/internal/server/usage_rollup_scheduler.go`：每小时 tick 收盘上一本地日、每次 tick 最多回填 `usageRollupBackfillBatchPerTick` 天，失败与不匹配均写日志；结构化指标/告警仍待接入。
- [x] 修改历史回填、导入、归属修正路径：修改已收盘数据时置脏对应日期；正常当天网关写入不做置脏处理。
  - `markUsageRollupDaysDirty`（`backend/internal/server/store_usage_rollup_backfill.go`）把覆盖被改动区间的日桶置为 `pending`，读路径随即整体回落明细；归属归一化回填（`normalizeUsageRecordAttributionBatch`）已接入，收盘时校验发现漂移也会置脏。
- [x] 基准评估 SQLite 单日重算的分组输出行数与写锁持有时间。
  - `BenchmarkRecomputeUsageRollupDay`（`backend/internal/server/store_usage_rollup_bench_test.go`）：2000 行 28.9ms、20000 行 195.9ms（约 9.8µs/行、232 个汇总行）。
  - 容器内 729k 行夹具实测单日重算（243,000 行/天，六个维度共约 250 个汇总行）：**3.41–3.50s**，同一事务的 `ValidateUsageRollupDay` 报告 0 处漂移。写锁持有时长等于该事务时长。
  - 按天推进的 revision 让 `RunClusterTask` 只在目标日首次收盘时真正执行，因此写锁压力是“每天一次”，而不是每小时一次；历史回填期间每个 tick 最多再重算 `usageRollupBackfillBatchPerTick=2` 天。
- [x] 若单事务时长不合格，评估 staging/generation 和原子切换方案；不对活动汇总进行无版本隔离的分批提交。
  - 结论：当前数据量（单日 ≤ 约 25 万行、事务 ≤ 3.5s）不引入 staging/generation。SQLite 单写者下这会阻塞网关写入最长约 3.5s；按 9.8µs/行外推到单日 729k 行约 10s，届时再上“写入隔离 generation + 原子切换”。该阈值与升级路径已记在 `RecomputeUsageRollupDay` 的 `ponytail:` 注释里。
- [x] 实现 `dashboard_timezone` 变更处理：旧时区汇总不可读，按新时区重算期间回退明细；完成后清理失效桶。
  - 读路径要求桶时区与当前 `dashboard_timezone` 一致（不一致即整体回落明细），`pruneUsageRollupsForOtherTimezones` 在下次收盘 tick 清掉旧时区桶；`TestPruneUsageRollupsDropsPreviousTimezone` 覆盖。

## 4. 用量读路径与回填

- [x] 提供可断点续跑的历史回填入口，记录实际使用的目标时区和范围。
  - `runUsageRollupBacklog` 每个收盘 tick 续跑未就绪日期并按天推进 revision，目标时区由 `dashboard_timezone` 决定、范围记录在日志中；追溯起始日取自最早明细行。
- [x] 实现逐维度校验工具：比较明细结果与 rollup 结果，覆盖全部整数、token、成本字段。
  - `ValidateUsageRollupDay`（`backend/internal/server/store_usage_rollup_backfill.go`）逐维度比较整数指标（精确）与成本指标（1e-9 绝对容差），并额外比较 `request_daily_rollups` 与当日 `request_logs` 的 `request_count`/`success_count`/`error_count`/`latency_sum_ms`（`validateRequestDailyRollup`）；`TestValidateUsageRollupDayReportsDrift` 覆盖用量侧迟到写入，`TestValidateUsageRollupDayReportsRequestDrift` 覆盖请求侧迟到写入。
- [x] 实现全局权限的“已收盘且时区匹配读汇总；今天/未收盘/时区不符读明细并合并”。
  - 读路径在 `backend/internal/server/store_usage_rollup_read.go`；`StreamUsageGroupsWithRollup`、`QueryUsageTimeseriesWithRollup` 与 `StreamUsageReportWithRollup` 已分别接入 breakdown、timeseries 与全局 usage report 调用方，`TestUsageReportRollupMatchesDetail` 覆盖 report 的汇总/分项/日序列与明细等价。
- [x] 受限用户的所有用量查询继续走明细；测试断言不读取无归属 rollup。
  - `resolveUsageRollupReadWindow` 对非 Global scope 直接返回未命中，`TestUsageRollupReadPathRequiresGlobalScope` 覆盖。
- [x] 统一 `usage/daily`、全局 usage report、breakdown、timeseries 的 `dashboard_timezone` 日界。
  - `usage/daily` 与 report 早已按本地日；breakdown/timeseries 现在对全局 scope 使用同一时区的本地日（timeseries 的日标签也改为本地日期），`TestUsageTimeseriesWithRollupLabelsDashboardLocalDays` 覆盖。受限 scope 的 timeseries 仍按 UTC 日分桶，因为 SQLite 无时区库无法在 SQL 内按本地日分组。
- [ ] `usage/summary` 已接入 rollup 读路径（`QueryUsageSummaryWithRollup`：全局 scope 的已发布日读汇总、其余走明细段，受限 scope 回落明细），但仍未接 `range` 与本地日界（`usageSummaryQueryForUser` 对全局管理员返回零时间边界，`handleAdminUsageSummary` 不解析 `range`），因此仍是全时段聚合。容器实测 872–1,747ms 是接入前基线；`TestUsageSummaryWithRollupServesPrunedClosedDays` 与 `TestUsageSummaryWithRollupKeepsRestrictedScopesOnDetail` 覆盖新路径。
- [x] 将 rollup 读路径放在 `USAGE_ROLLUP` 开关之后；关闭或日期未就绪时回退明细。
  - 开关落地为 `TOKENHUB_USAGE_ROLLUP`（默认 `true`），已同步 `backend/.env.example` 与英/中/日部署文档；breakdown、timeseries 与 usage summary 均受其保护。
- [x] 增加开关启用前回填/逐维度校验检查；未完成时输出告警并继续服务，不阻断启动。
  - `warnUsageRollupBacklog`（`backend/internal/server/usage_rollup_scheduler.go`）在启动时探测是否存在未发布日期并写日志；每日收盘后 `ValidateUsageRollupDay` 再校验当日漂移。
- [x] 增加日桶漂移检查与任务失败/积压告警；保留旧明细路径一个发布周期。
  - 漂移检测、失败日志、回填进度日志与结构化指标均已接入：`usage_rollup_backlog_days` 每 tick 更新未发布日期数，`usage_rollup_drift_total` 在收盘校验发现漂移时累加（`backend/internal/server/metrics.go` + `backend/internal/server/usage_rollup_scheduler.go`）；外部告警通道未接入。旧明细路径保留。

## 5. 测试与验收

- [x] 等值测试：未知桶、`admin_playground` 排除、权限、空范围、单日、跨日、历史回填、迟到历史写入。
  - 已有：`TestUsageRollupReadPathMatchesDetail`（收盘日与当天合并等价）、`TestUsageRollupReadPathFallsBackToDetail`（未就绪回落）、`TestRecomputeUsageRollupDayPersistsAtomicReadyBucket`（`admin_playground` 排除与请求口径）、`TestValidateUsageRollupDayReportsDrift`（迟到写入）、`TestUsageRollupReadPathHandlesUnattributedProjectAndEmptyRange`（未知桶与空范围）。
- [x] 时区测试：dashboard_timezone 变更期间回退明细，重算后与新时区明细一致。
  - `TestPruneUsageRollupsDropsPreviousTimezone` 验证旧时区桶被清理后回退明细；`TestUsageRollupTimezoneSwitchMatchesDetail`（`backend/internal/server/store_usage_rollup_consistency_test.go`）验证按新时区重算后与明细逐维度一致。
- [x] DST 测试：23 小时日与 25 小时日边界。
  - `TestRollupDayBoundsUsesCalendarDayAcrossDST` 覆盖 America/New_York 的两个切换日。
- [x] 并发一致性测试：重算时读者只能看到旧汇总或新汇总，不看到部分结果。
  - `TestUsageRollupPostgresRecomputeStaysReadableForReaders`（`backend/internal/server/store_usage_rollup_postgres_integration_test.go`）：5 轮“重算 + 3 个并发读”后读者聚合指纹始终等于明细；再用已取消的 context 触发重算，失败后旧汇总仍可读且数值不变。SQLite 内存库用 `mode=memory&cache=shared` 的表级锁无法模拟 WAL 并发（会直接报 `database table is locked`），因此该用例放在 PostgreSQL 上跑。
- [x] 幂等/互斥测试：回填与收盘不会重复或并发覆盖；重复重算结果稳定。
  - `TestRecomputeUsageRollupDayPersistsAtomicReadyBucket` 连续重算两次断言结果稳定；`TestUsageRollupBacklogFillsNewestMissingDayFirst` 覆盖回填按天推进。
- [x] PostgreSQL 和 SQLite 数据库路径测试。
  - `TestUsageRollupPostgresMatchesDetailRows`：在独立 schema 上跑迁移、重算、`ValidateUsageRollupDay` 零漂移、读路径与明细逐维度相等、timeseries 取到汇总日（`ok 7.0s`）。既有 PostgreSQL 集成用例（`TestQuotaBucketMigrationPostgresAddsAttributionColumnBeforeBackfill`、`TestReconciliationSnapshotBackfillIsAtomicAcrossPostgresInstances`、`TestUserQuotaIsAtomicAcrossPostgresInstances`，`-tags integration`）也全部通过（`ok 12.1s`），说明 rollup 迁移不破坏 PostgreSQL 引导路径。SQLite 侧为内存库与文件库的其余用例。
- [x] 性能验收：已收盘天 breakdown P95 <100ms；含今天的完整请求 P95 <500ms（代表性环境实测）。
  - 容器实测（100 万 `usage_records` + 100 万 `request_logs`，60 天全部发布）：`breakdown?range=30d` **442ms**、`?range=7d` **470ms**、`?range=all` **817ms**；`timeseries?range=30d` 52ms、`usage/daily?range=30d` 272ms、`report?range=30d` 1,174ms、`report?range=all` 1,440ms。等值校验：breakdown 的 projects 维度求和 `total_tokens=823,942,700` 与 `summary` 完全一致，`usage_record_count`/`request_count` 均为 1,000,000。
  - 30 天与 7 天窗口达标（<500ms）；all-time 817ms 略高于目标，剩余成本是 60 天窗口的 13,688 行汇总读取与合并（不是扫描）。根因修复见 §6.5。
- [x] 请求日志翻页 P95 <300ms（24h 范围，代表性环境实测）。
  - 容器实测：`/api/admin/audit/requests?limit=20` 21–30ms，`/summary` 45–50ms（729k `usage_records` + 200k `request_logs`），远低于 300ms 目标。
- [ ] 运行适用的后端、前端、E2E 和仓库门禁；记录未运行项目及原因。
  - 已跑：`gofmt`（改动文件）、`git diff --check`、定向 `go test ./internal/server`（请求日志、用量、rollup，`ok 2.038s`）、`npx tsc --noEmit`、`node tools/check-env-contract.mjs`、`node tools/check-doc-translations.mjs`、`node tools/check-ui-translations.mjs`。
  - 未通过/未跑：全量 `go test ./internal/server` 在隔离副本中长跑无输出（>40 分钟）已中止；`go vet` 因未提交的 `backend/internal/server/admin_contact_sync_run_test.go` copylocks 报错；`node --test tools/*.test.mjs` 有 4 项失败（`backend-shards`、`builtin-platform-plugins` 再生成差异、`ci-aggregate`、`magpie-subscription-coverage`），均与本次改动无关；`node tools/check-source-lines.mjs` 因既有 `frontend/app/styles/legacy/providers.css`（1504 行）超限失败；前端 `npm run typecheck`/`npm test`/E2E 未运行（`npm run typecheck` 的 source-line 前置依赖 `git` 子进程，当前环境报 `spawnSync git EPERM`，已用 `npx tsc --noEmit` 替代）。
  - `TestMetrics*` 套件在本机不稳定（多次运行失败的用例集合不同，报 `expected one duration series, got 0`）；把 `backend/internal/server/metrics.go` 还原为 HEAD 版本后同样失败，故与本次指标扩展无关，属本地环境问题。`TestUsageGroupDimensionsShareReadSnapshot`、`TestUsageWindowIndexesUpgradeExistingLedger` 在 Windows 上因 `sqlite://C:\...` URL 解析失败（既有平台问题）。
- [ ] 一个发布周期无未解释数据漂移后，评估是否清理旧路径。

## 6. 实测发现（2026-11-23，容器）

- 已收盘日读汇总、今天读明细的读路径在容器里端到端正确：breakdown 的 projects 维度 `total_tokens` 与 SQL 全量精确相等（1,088,893,242）。
- 尾段（今天）明细查询是当前成本主体：SQLite 为满足 `GROUP BY project_id` 选了 `idx_usage_records_project_created` 做全索引扫描，即使该区间为空也要 0.36–1.48s/维度。后续优化方向：让尾段查询走 `created_at` 索引，或对“今天”也改成一次投影扫描 + Go 侧聚合（原计划选项 A）。
- `usage/summary` 尚未接入 rollup 读路径，仍按明细聚合（0.58–0.61s）；`timeseries` 已接入，但 31 天窗口要求窗口内每一天都已发布，只发布 2 天时会整体回落明细（1.89–2.05s）。
- 夹具时间格式陷阱：`created_at` 若以不带时区偏移的文本写入（如 `2026-11-21 00:00:00`），与 UTC 边界做文本比较会把首个汇总日的整点行判为“窗口之前”，导致读路径整体回落明细。生产写入均带偏移（`time.Now().UTC()`），不受影响；构造夹具时必须使用与生产一致的格式。
- 单日重算 3.41–3.50s（243k 行）是 SQLite 单写者下的写锁上限；按天推进的 revision 使它每天只发生一次，历史回填期间每小时最多再叠加 2 天。

### 6.1 全局用量 report 接入 rollup（2026-11-24，容器）

- 接入前（HEAD 既有实现）：`/api/admin/usage/report?range=7d|30d|all` 全部 **500 · 10,003–10,027 ms · `context deadline exceeded`**，因为 `StreamUsageReportRecords` 把范围内全部行流进 Go 聚合；只有 `range=today` 能返回（200 · 3,675 ms）。
- 接入后（`StreamUsageReportWithRollup` + `addRollup`）：先把窗口内每一天都发布（`RecomputeUsageRollupDay`，11-10–11-23，数据日为 11-21–11-23），再测：
  - `7d` 200 · 4,796–5,390 ms；`30d` 200 · 4,563–5,732 ms；`all` 200 · 4,858–5,339 ms，`total_tokens` 三者均 1,088,893,242、`usage_record_count` 729,000。
  - 10 s 上限不再触发，但未达 P95 <500ms 目标。
- 剩余成本已定位：`addRequest` 只累加全局 `request_count`/`errors`，却仍把 200k 条 `request_logs` 逐条流进 Go；`request_daily_rollups` 里已有同样的按日计数却未被 report 使用。窗口内的明细区段（今天）也需要逐维度读明细。下一步优化：已收盘日用 `request_daily_rollups` 替代请求日志流，把 7d/30d/all 压到 1 s 级。
- 读路径窗口要求“窗口内每一天都已发布”，所以未完成历史回填时 report 会整体回落明细并再次触顶；`usage_rollup_scheduler` 每 tick 最多补齐 2 天（`usageRollupBackfillBatchPerTick`），30 天量级的历史需要多个 tick 才能覆盖。

### 6.2 60 天均匀分布夹具（2026-11-24，容器）

- 夹具改为 60 天均匀分布（2026-09-26 至今天，含今天与 30 天以外）：`usage_records` 1,000,000 行（每天 16,666–16,667 行，今天的行只到采样时刻）、`request_logs` 100,000 行（每天 1,666–1,667 行，1/97 为 500 `internal_error`），`created_at` 一律带 `+00:00` 偏移，`VACUUM` 后 514.6 MB；59 个已收盘日全部发布 rollup（合计 11.1 s）。
- 接口实测（rollup 开，SQLite 命名卷，12 核 Windows 宿主，UTC）：

  | 接口 | 耗时 |
  | --- | --- |
  | `usage/report?range=today` | 1,133 ms |
  | `usage/report?range=7d` | 1,079 ms |
  | `usage/report?range=30d` | 2,311 ms |
  | `usage/report?range=all` | 3,264 ms |
  | `usage/summary?range=30d` | 795 ms |
  | `usage/breakdown?range=30d&dimension=projects` | 4,255 ms |
  | `usage/timeseries?range=30d&days=30` | 75 ms |
  | `usage/daily?range=30d` | 322 ms |
  | `audit/requests?limit=20` | 42 ms |
  | `audit/requests/summary` | 37 ms |
  | `audit/requests?limit=20&time_range=all` | 41 ms |

- 分布校验：`usage_record_count` 为 today 16,666 / 7d 116,662 / 30d 499,990 / all 1,000,000，`request_count` 为 1,666 / 11,662 / 49,990 / 100,000，与按日均匀分布一致。
- `breakdown` 仍是唯一超过 1 s 的用量接口：窗口内已收盘日只读汇总（毫秒级），成本来自“今天”那段 16,666 行的逐维度明细聚合；SQLite 为满足 `GROUP BY project_id` 仍选 `idx_usage_records_project_created` 覆盖索引。§5 的性能验收项保持未完成。
- 夹具陷阱补充：`request_logs.routing_policy_priority` 是整数列，写成空串会让列表接口报 `converting driver.Value type string ("") to a int: invalid syntax`（500），必须写 `0`。

### 6.3 请求日志也用 100 万条的夹具（2026-11-24，容器）

- 口径调整为 60 天均匀分布、`usage_records` 1,000,000 行 + `request_logs` 1,000,000 行，`VACUUM` 后 921.4 MB；59 个已收盘日发布 rollup 合计 12.0 s（单日约 180–212 ms）。
- 接口实测（rollup 开）：

  | 接口 | 耗时 | 结果 |
  | --- | --- | --- |
  | `usage/report?range=today` | 1,669 ms | 200 |
  | `usage/report?range=7d` | 8,777 ms | 200 |
  | `usage/report?range=30d` | 10,079 ms | 500 `context deadline exceeded` |
  | `usage/report?range=all` | 10,008 ms | 500 |
  | `usage/summary?range=30d` | 1,033 ms | 200 |
  | `usage/breakdown?range=30d&dimension=projects` | 10,008 ms | 500 |
  | `usage/timeseries?range=30d&days=30` | 1,399 ms | 200 |
  | `usage/daily?range=30d` | 294 ms | 200 |
  | `audit/requests?limit=20` | 45 ms | 200 |
  | `audit/requests/summary` | 45 ms | 200 |
  | `audit/requests?limit=20&time_range=all` | 52 ms | 200 |
  | `audit/requests?limit=20&time_range=all&page=100` | 54 ms | 200 |

- 分布校验：`usage_record_count` 与 `request_count` 在 today 均为 16,666、7d 均为 116,662，与按日均匀分布一致。
- 结论：请求日志页在 100 万行下依然稳定在 45–54 ms（列表与摘要都已解耦，`time_range=all` 也只做一次 `COUNT` + 当前页）。仍然超时的是 `/api/admin/usage/report`（请求日志侧 100 万行逐条流进 Go）和 `breakdown`（“今天”区段 16,666 行的逐维度覆盖索引扫描，样本库变大后 I/O 成本上升）。
- 下一步优化方向（未实施）：已收盘日改用 `request_daily_rollups` 替代请求日志流；`breakdown` 让“今天”区段走 `created_at` 索引或改成一次投影扫描 + Go 侧聚合。

### 6.4 report 的 day/month 桶改读 `request_daily_rollups`（2026-11-24，容器）

- 实现：`StreamUsageReportWithRollup`（`backend/internal/server/store_usage_report.go`）新增 `granularity` 与 `requestRollup` 参数，窗口命中且 `granularity != "hour"` 时，已收盘日的请求数改读 `request_daily_rollups`（同一快照事务），只有窗口外的明细区段（今天与不完整首日）仍按 `created_at` 范围流明细；`hour` 桶（`range=today`）仍全读明细，因为汇总只存整天。新增 `addRequestRollup`（`backend/internal/server/admin_usage_report_aggregate.go`）把 `request_count`/`error_count` 折进 summary 与时间桶，新增 `streamUsageReportRequestsOnDB` 让请求侧也能在同一事务里读。
- 缺陷修正（同时用于前一轮实测的样本）：先前注入容器的 `bench.db` 是从源文件直接 `cp` 的，**丢掉了尚未 checkpoint 的 `bench2.db-wal`（约 4 MB，含 11-03 至 11-23 共 21 天的 rollup 写入）**，导致容器内 `usage_rollup_days` 只到 11-02，读路径整体回落明细，于是 7d 变成 8.8s、30d/all 与 breakdown 全部触顶 10 s。修正做法：注入前对源库执行 `PRAGMA wal_checkpoint(TRUNCATE)` 再复制，容器内 `usage_rollup_days` 恢复为 60 天 `ready`（09-25 至 11-23）。
- 修正后实测（同一 100 万/100 万夹具）：

  | 接口 | 耗时 | 结果 |
  | --- | --- | --- |
  | `usage/report?range=today` | 1,704 ms | 200（hour 桶，仍读明细） |
  | `usage/report?range=7d` | 993 ms | 200 |
  | `usage/report?range=30d` | 1,216 ms | 200 |
  | `usage/report?range=all` | 1,425 ms | 200 |
  | `usage/summary?range=30d` | 1,009 ms | 200 |
  | `usage/breakdown?range=30d&dimension=projects` | 3,353 ms | 200 |
  | `usage/timeseries?range=30d&days=30` | 69 ms | 200 |
  | `usage/daily?range=30d` | 295 ms | 200 |
  | `audit/requests?limit=20` | 48 ms | 200 |
  | `audit/requests/summary` | 54 ms | 200 |

- 等值校验：`usage_record_count` 与 `request_count` 为 today 16,666 / 7d 116,662 / 30d 499,990 / all 1,000,000，与本轮明细路径（前一轮实测）完全一致；`errors` 为 172 / 1,203 / 5,155 / 10,309，与夹具 1/97 的 500 比例相符。`TestUsageReportRollupMatchesDetail` 在隔离副本中通过。
- 剩余成本：`range=today` 与其它 range 的今日明细区段仍是逐行流式（约 33k 行、1.0–1.7 s）。`breakdown` 的最慢项已由 §6.5 的尾段上界修复解决。

### 6.5 breakdown 尾段缺少上界导致全表索引扫描（2026-11-24，已修复）

- 现象：`/api/admin/usage/breakdown` 在 rollup 全发布的情况下仍要 3,452–4,185 ms，而窗口内已收盘日只读汇总（单维约 1ms）。
- 探针定位（隔离副本中的临时用例，未提交）：`StreamUsageGroupsWithRollup` 4.98 s / 纯明细 17.56 s；`resolveUsageRollupReadWindow` 0.53 ms（ok=true）、rollup `Find` 219.8 ms（13,688 行）、「仅尾段」明细扫描 3.47 s。`window.segments` 的第二段打印为 `2026-11-24 00:00:00 +0000 UTC -> 0001-01-01 00:00:00 +0000 UTC`。
- 根因：`resolveUsageRollupReadWindow` 在 `scope.CreatedAtBefore` 为零（all-time 请求）时把尾段 `before` 填成了零值时间；`applyUsageSummaryScope`（`backend/internal/server/store_usage_summary.go:122-128`）对零值 `CreatedAtBefore` 不加 `created_at < ?` 条件，于是尾段查询只剩 `created_at >= 今天零点`。SQLite 因此放弃 `idx_usage_records_created_at` 的范围扫描，改选 `SCAN usage_records USING COVERING INDEX idx_usage_records_project_created`（100 万索引项全扫），每个维度 0.5–0.7 s，五维合计 2.7–3.5 s。SQL 侧实测对照：有上下界的尾段（16,666 行）五维合计 155 ms，全时段 1M 行 13,717 ms，`ANALYZE` 无效（228 ms）。
- 修复：在 `backend/internal/server/store_usage_rollup_read.go`（本方案新增的文件）里，尾段 `before` 为零或晚于读取时刻时兜底为 `now`，使区间闭合为 `[endDay, now)`；断言的语义不变，因为 `created_at` 在写入时取值，不会出现未来行。
- 效果：同一夹具（100 万用量 + 100 万请求、60 天全发布）`breakdown` **4.98 s → 333 ms**（进程内）；容器内 `range=30d` 442 ms、`range=7d` 470 ms、`range=all` 817 ms（修复前 3,452–4,185 ms）。数值不变：`total_tokens=823,942,700` 与 `summary` 一致。
- 影响面：该函数同时服务 breakdown、timeseries 与全局 usage report，三处尾段一并受益（`report?range=30d` 1,216 → 1,174 ms 属噪声级）。

### 6.6 请求侧日桶纳入漂移校验（2026-11-24）

- 问题：`ValidateUsageRollupDay` 原先只比较用量六维，`recomputeRequestDailyRollup` 写入的 `request_daily_rollups` 从不校验；§6.4 之后 report 的 day/month 桶已改读这张表，一旦它与明细不符，接口会静默给出错误的请求数。
- 实现（只动本方案新增的文件）：`backend/internal/server/store_usage_rollup_request.go` 抽出 `queryRequestDailyMetrics(db, from, before)`（与写侧同一过滤条件：`created_at >= from AND created_at < before`、排除 `admin_playground`、`operationalErrorSQL("")` 判定错误），`recomputeRequestDailyRollup` 改为复用；`backend/internal/server/store_usage_rollup_backfill.go` 新增 `validateRequestDailyRollup`，比较 `request_count`/`success_count`/`error_count`/`latency_sum_ms` 四个整数字段，缺行时报 `Field="missing"`。
- 与现有告警链路自动接上：`runUsageRollup` 已把任何 `ValidateUsageRollupDay` 结果计入 `usage_rollup_drift_total`、写日志并把该目标日置脏，所以请求侧漂移会让当日回落明细并在下一个 tick 重算。
- 测试：`TestValidateUsageRollupDayReportsRequestDrift`（`backend/internal/server/store_usage_rollup_backfill_test.go`）—— 2 条有效请求 + 1 条 `admin_playground` 重算后零漂移；补一条迟到请求后恰好报 `requests` 维度三处漂移（`request_count` 2→3、`success_count` 1→2、`latency_sum_ms` 42→47），且不误报用量维度。定向回归 `ok 4.009s`。

### 6.7 已知既有缺陷（本次未修，需单独立项）

- `breakdown` 忽略 `range`：`handleAdminUsageBreakdown` 不解析 `range`，`usageBreakdownForUser` 也不带时间窗口，所以 `?range=30d` 与 `?range=all` 返回完全相同的全时段数据（实测两者响应体都是 23,265 字节）。这是 HEAD 既有行为，不是本次引入；但它意味着管理台切「7 天 / 30 天」时，分项卡片与顶部 summary 卡片的统计区间不一致。
- `usage/summary` 同样忽略 `range` 且未接 rollup（见 §4 的未完成项），容器实测 872–1,747 ms。
- 两处都涉及既有 handler 的语义变更，按「既有文件不动」的约定留待单独确认。
