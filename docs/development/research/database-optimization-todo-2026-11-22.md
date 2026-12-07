# 数据库优化 TODO

状态：功能开发已完成，测试通过。

范围：本 TODO 只覆盖**功能开发与测试环境验证**。生产迁移、停服切换、备份轮换、回退演练等运维动作不在本文件内。

## 开发约束检查

- [x] 复用现有 PostgreSQL 驱动、迁移、连接池及 analytics/read 机制；不重写存储层或做无关重构。
      依据：监控读改用 `withAnalyticsReadSnapshot`（`backend/internal/server/store_database_pools.go:51`），未新增连接池或存储层抽象。
- [x] 供应商监控只改必要查询和连接路径；连接池或额外架构调整须有基准证据。
      依据：`backend/internal/server/store_provider_monitoring.go` 由 N×2 条逐 provider 查询改为固定 3 条；连接池容量未改（基准见 §2）。
- [x] 必要测试不得以「减少改动」为由省略。
      依据：parity、语句数上界、读池归属、并发压测、SQLite/PostgreSQL 双侧一致性共 8 个用例，见 §2。

## 1. 供应商监控优化

- [x] 将监控只读查询接入现有 analytics/read DB 路径，保持当前快照语义。
      依据：`ProviderMonitoringObservations` 改为 `s.withAnalyticsReadSnapshot`（PostgreSQL RepeatableRead+ReadOnly，SQLite 磁盘库事务、内存库共用连接）；`TestProviderMonitoringAggregationUsesReadPool` 断言主库语句数 0。
- [x] 将趋势分桶、24 小时信号及中位数计算放在数据库侧，Go 不加载原始观测历史。
      依据：固定 3 条语句（分桶聚合 1 条、`ROW_NUMBER()` 最新样本 1 条、`ROW_NUMBER()+COUNT()` lower median 1 条）；`TestProviderMonitoringAggregationReturnsBoundedRows` 断言万行历史下最大结果集 31 行。
- [x] SQLite/PostgreSQL 分别验证 lower median、最新样本和时间边界一致性。
      依据：`provider_monitoring_aggregation_test.go` 的 `assertMonitoringAggregationParity` 对内存 SQLite 全量比对；`TestPostgresProviderMonitoringAggregation` 复用同一断言（含 `SET TIME ZONE 'Asia/Singapore'`），`-tags integration` 实跑 PASS。
- [x] 补充空样本、偶数/奇数样本、未来时间、无 Provider 等测试。
      依据：夹具覆盖 `median`（偶数 lower median=20）、`median-odd`（正 10/20/90 + 失败 999 + 两条边界正样本 → 20）、`stale`（48 小时前）、`now±48h` 未来样本、`now-30d±1µs` 截止边界；`TestProviderMonitoringAggregationWithoutProviders` 覆盖无 Provider。
- [x] 验证 SQL 查询数不随 Provider 数线性增长。
      依据：`TestProviderMonitoringAggregationStatementCountIsBounded` 对 1/3/10 个 Provider 断言语句数恒等，实测 `map[1:3 3:3 10:3]`。
- [x] 压测并发网关写入与供应商监控，记录锁错误、P95/P99、错误率及内存。
      依据：`TestProviderMonitoringAggregationCoversConcurrentWrites`（磁盘库、5 秒、写 goroutine 持续 `RecordProviderObservation`）实测 `183 reads, 0 failures, smallest window 26 samples; p50=16.885519ms p95=75.001007ms p99=86.964288ms heap=4950 KiB`。

## 2. 测试与验证记录

- [x] 单元测试（SQLite，内存库 + 磁盘库）。
      命令：`go test ./internal/server -run 'TestProviderMonitoring' -count=1`；结果 PASS（含 parity / cancellation / bounded-rows / scheduler / quota-summary / 新增 4 用例）。
- [x] PostgreSQL 集成测试。
      命令：`go test ./internal/server -tags integration -run 'TestProviderMonitoring|TestPostgresProviderMonitoring'`（`TEST_POSTGRES_URL` 指向测试库）；结果 `ok tokenhub/backend/internal/server 19.782s`。
- [x] 基准测试。
      `BenchmarkProviderMonitoringAggregation`：10k 行 46.3 ms/op、100k 行 560.0 ms/op（allocs 1237/1249，语句数不随行数变化）。
- [x] 真实规模验证（852,375 行同源夹具）。
      分桶 2.41 s、最新样本 2.69 s、中位数 0.38 s，合计 5.48 s；瓶颈是 30 天窗口内约 838k 行扫描与条件聚合，不是语句条数。
- [x] 索引决策（有实测依据，结论为不新增索引）。
      覆盖索引 `(provider_id, source, observed_at, success, latency_ms)` 让分桶 1.83→1.35 s（1.4x），但最新样本 2.69→9.04 s，合计反而 11.28 s；1.4x 不改变量级，且监控读有 15 s 缓存与 in-flight 合并摊薄扫描成本 → 不加索引。
- [x] 格式检查。
      `gofmt`：两个改动文件转 LF 后 `gofmt -l` 干净（工作区 CRLF 由 `core.autocrlf=true` 造成，非格式问题）。
- [x] 仓库门禁。
      `node tools/check-doc-translations.mjs` 通过；`node tools/check-source-lines.mjs` 的失败项为既有 `frontend/app/styles/legacy/providers.css: 1504 lines`，与本次改动无关。

## 3. 已知边界

- 内存 SQLite 下 analytics 与主库共用同一连接池，因此「读池归属」只能靠磁盘库用例验证。
- 生产规模下的网关错误率与写入延迟基线需在真实环境采集，不在本 TODO 范围。
