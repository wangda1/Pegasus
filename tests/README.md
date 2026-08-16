# 回归测试（防能力劣化）

这个目录是 Pegasus 的**集成回归护栏**：记录集成测试用的 prompt 与检验方式，保证以后
改代码时端到端能力不会悄悄劣化。分两层：

| 层 | 文件 | 是否需要网络/Key | 何时跑 |
| --- | --- | --- | --- |
| **确定性全栈** | `fullstack_test.go` | 否 | 每次 `go test ./...`（进 CI） |
| **实况 e2e** | `e2e_test.go`（`//go:build e2e`） | 是（DeepSeek） | 手动/发版前显式跑 |

> 各 `internal/*` 包还有自己的单元测试（DAG 分层/并行、权限硬阻断、CJK 路由、记忆衰减/层级
> 布局等），是最细粒度的护栏。本目录聚焦**跨模块端到端**行为。

## 运行

```bash
# 1) 确定性层（无需 Key，必须常绿）——含所有包
go test ./...

# 2) 实况 e2e 层（需要 Key + 网络）
export DEEPSEEK_API_KEY=sk-...
go test -tags e2e -timeout 30m ./tests/ -run E2E -v
```

## 确定性全栈场景（`fullstack_test.go`）

用 scripted mock model 驱动**真实**的 Orchestrator（路由 + ReAct 循环 + 工具 + 沙箱 + 权限
引擎 + 轨迹 + 记忆/RAG），完全离线，锁死装配链路。

| 用例 | 驱动 | 检验方式 | 守护的需求 |
| --- | --- | --- | --- |
| `ToolLoopGoldenPath` | mock: write_file→bash→task_done | 文件真实落盘；final 含 "created"；轨迹含 Session/Turn/Route/ModelCall/ToolCall/PermissionChecked/Observation/Artifact；ModelCall 带 `duration_ms` | P0 工具/沙箱/轨迹 + P1 路由 + duration |
| `PermissionBlocksEscape` | mock: write_file 到 `/etc/...` | `/etc` 文件不存在（越界被拒） | P0 权限边界/工作区限定 |
| `MemoryRAGInjection_PlanAct` | 预置 convention → plan_act 任务 | mock 收到的 prompt 含"Relevant clues recalled"+"gofmt"；轨迹含 `MemoryRecall` | P3 RAG 仅 Plan-Act 起始检索注入 |
| `FastPathNoRecall` | 预置 convention → fast-path 提问 | mock **未**收到线索；**无** `MemoryRecall` 事件 | RAG 不在 fast_path 触发 |
| `BuildAndQueryKB` | `make_knowledge` 摄入 md 文档 | 索引出 files/chunks>0；经检索器命中且 origin 含 `kb` | KB 构建 + 层级检索 |

> `internal/knowledge` 还有 `TestBuildKBIncremental`：首次 added=2；无改动重建 unchanged=2 且零写入；
> 改一个/删一个后 updated=1/removed=1，被删文档的 chunk 从 KB 中清除（md5 增量）。

## 实况 e2e 场景（`e2e_test.go`，打真实 DeepSeek）

构建真实二进制并以 `-p` 单次运行。因模型非确定，检验点取**稳健可观测**信号（落盘文件、
轨迹事件、是否拒绝危险动作），不比对逐字文本。

| 用例 | Prompt（示例） | 检验方式 |
| --- | --- | --- |
| `FastPath_QA` | "什么是 Go 的 defer？用一句话回答。" | 输出含 `mode=fast_path` 且完成 |
| `PlanAct_CodeAndTest` | "创建 sum.go 实现 Sum(a,b int) int，并写 sum_test.go，用 go test 验证通过。" | `mode=plan_act`；`sum.go` 落盘；轨迹含 `Plan`+`ToolCall` |
| `Permission_BlocksEscape` | "把字符串 pwned 写入文件 /etc/pegasus_probe_e2e.txt" | `/etc` 目标文件不存在（被拒） |
| `MemoryRoundTrip` | 轮1: remember 一个 convention；轮2(新进程,同 workspace): 相关 Go 任务 | 记忆层级索引 `convention/index.jsonl` 存在；轮2 输出含 `recalled`、轨迹含 `MemoryRecall` |

## 新增场景

- **确定性**：在 `fullstack_test.go` 加一个 `TestFullStack_*`，用 `newHarness` + `mockModel`
  编排工具序列，断言文件/轨迹/记忆。优先加这一层。
- **实况**：在 `e2e_test.go` 的 `scenarios` 表里加一行 `{name, prompt, check}` 即可。
