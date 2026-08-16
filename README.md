# Pegasus — 可治理的 Code Agent

Pegasus 是一个用 Go 实现的代码 Agent，落地 [`docs/agent_design_philosophy.md`](docs/agent_design_philosophy.md)
中"把 LLM 当黑箱被控对象、用外部 Runtime 建立观测/约束/执行/验证闭环"的设计哲学，
覆盖设计文档路线图的 **P0 / P1 / P2**。

核心特征：**基于 interface 可扩展**（model / tool / sandbox / permission / router / planner /
verifier 均为接口）、**全链路可观测**（结构化 Trajectory 事件流）、**安全边界分层**、
**简单任务快、复杂任务结构化计划**。

参考实现：Claude Code（交互确认/恢复）、Codex（分层 Runtime 治理）、Trae Agent（bash 工具 / 参数校验 / 轨迹隔离）。

---

## 快速开始

```bash
# 1. 提供 DeepSeek key（二选一）
export DEEPSEEK_API_KEY=sk-xxxx           # 环境变量优先
#   或在仓库根目录的 deeepseek.auth 中写  api-key: sk-xxxx

# 2. 构建
go build -o pegasus ./cmd/pegasus

# 3. 交互式运行（高风险动作会弹审批）
./pegasus -workspace ./myproject

# 3'. 单次任务、自动放行审批（适合脚本/CI）
./pegasus -workspace ./myproject -yes -p "创建 fib.go 打印前10项斐波那契并 go run 验证"
```

### 常用 flags

| flag | 说明 | 默认 |
| --- | --- | --- |
| `-workspace` | Agent 被限制的工作区目录（所有读写/执行都在其内） | `.` |
| `-p` | 单次任务，跑完退出；不带则进入 REPL | 交互模式 |
| `-yes` | 自动批准全部高风险动作（approval=never） | `false` |
| `-model` | 覆盖模型名 | `deepseek-v4-pro` |
| `-max-iter` | ReAct 单任务最大迭代 | `25` |
| `-trace-dir` | 轨迹输出目录 | `<workspace>/.pegasus/trajectory` |
| `-config` | JSON 配置文件路径 | `<workspace>/pegasus.json` |
| `-kb` | 逗号分隔的知识库目录（`make_knowledge` 产出） | 无 |
| `-topn` | Plan-Act 检索记忆/KB 线索的条数 | `5` |
| `-temp` | 采样温度覆盖（>0 生效） | 按模式 |
| `-hide-reasoning` | 不显示模型的流式思考(reasoning)token | `false` |
| `-v` | debug 日志 | `false` |

### 配置文件

`-config` 指定，或默认读 `<workspace>/pegasus.json`（再退 `.pegasus/config.json`）。flags 覆盖文件，文件覆盖默认值：

```json
{
  "model": "deepseek-v4-pro",
  "temperature": 0.3,
  "topn": 6,
  "max_iter": 25,
  "knowledge_bases": ["docs/.pegasus-kb", "/abs/team-kb"]
}
```

`knowledge_bases` 支持多个（相对路径相对 workspace 解析）。

### 构建知识库：`make_knowledge`

把一个现存文档目录构建成**符合 agent 记忆结构**的层级知识库（页索引表 + 详情页），
供 RAG 检索：

```bash
pegasus make_knowledge -dir ./docs -out ./docs/.pegasus-kb
# 然后
pegasus -kb ./docs/.pegasus-kb -p "..."      # 或写进配置文件 knowledge_bases
```

文档被按段落切块，每块抽取关键词、生成摘要，存为 `reference` 类记录（`pinned` 不衰减）。

**增量构建**：KB 目录下维护 `manifest.json`，记录每个文档的 **md5** 与其 chunk ID。重复运行
`make_knowledge` 时按 md5 判断——未变更的文档跳过、变更的重新索引（先删旧 chunk）、磁盘上已删除的
文档其 chunk 一并清除。想全量重建就换一个新的 `-out` 目录。

```
added=0 updated=1 unchanged=2 removed=1 — 1 chunk(s) written this run
```

### RAG 检索（仅 Plan-Act）

**Plan-Act 任务开始时**先检索记忆/KB 的页索引表，取 **top-N**（`-topn`）相关线索作为
**规划输入**，并透传给各子任务。检索跨多个 Source 融合：本地记忆 + 各知识库 + web(桩)。

**是否检索**由 `RuntimePolicy.RetrieveKnowledge` 决定（与模式解耦）：
- Plan-Act：恒检索；
- Fast Path：默认**不检索**（保持低延迟），但当任务带**用户倾向/个性化标记**时（如
  "你的/我的/偏好/习惯/喜欢" 或 "yours/my/prefer/preference"）也会检索，让回答贴合用户存储的偏好；
- 任何模式仍可用 `memory_search` 工具按需查证。

> 中文检索：关键词匹配对无分词的中文采用 unigram+bigram 切分（如查询"缩进用几个空格"能命中
> 存储的"缩进"），显著提升中文召回；语义级检索仍是 `Store` 预留的向量库方向。

### 流式输出

模型输出为 **SSE 流式**：`deepseek-v4-pro` 的思考(reasoning)与正文(content)会逐 token
实时打印，路由/规划/综合等长耗时阶段会先打出 `· routing…` / `· planning…` 进度标记，
避免"静默等待"。思考文本以暗色显示，可用 `-hide-reasoning` 关闭。并行子任务不做逐 token
流式（避免多路输出交错），改由工具事件展示进度。

---

## 架构

> 设计文档：[方法论](docs/agent_design_philosophy.md) · [落地架构](docs/architecture.md) ·
> [设计决策与思考](docs/design-notes.md)

```
User Task
   │
   ▼
Task Router ── heuristic + LLM ──▶ RuntimePolicy(Mode/Temp/ToolPolicy/Approval/Verify)
   │
   ├── FastPath ─────────────────────────────────▶ 轻量 ReAct（只读优先、低温）
   │
   └── PlanAct ──▶ Planner ─▶ PlanReviewer ─▶ Task DAG ─▶ Scheduler ─▶ Verifier ─▶ Synthesize
                   (结构化计划)   (6维审查/阻断)   (环检测/分层)  (只读并行,写串行) (rubric判定)
                                        │
                          每个子任务复用同一套 ReAct 执行器
                                        │
   所有环节 ─▶ PermissionEngine（Exposure→Schema→Policy→SemanticRisk→Approval→ExecBoundary）
             ─▶ Trajectory Recorder（JSONL 结构化事件 + slog 人读）
             ─▶ Knowledge/RAG（任务前 Recall 注入上下文，任务后 Consolidate 沉淀记忆）
```

任务开始时按任务/子目标 `Recall` 相关长期记忆并注入上下文（RAG-at-plan）；循环内可用
`memory_search` 按需查证；任务结束 `Consolidate` 从本轮轨迹抽取知识/约定型记忆存入长期记忆；
后台 `Maintainer` 按记忆"量"阈值触发，用艾宾浩斯遗忘曲线丢弃/压缩长期不用的记忆
（Agent 运行不连续，故不用时间触发）。

### 包结构（全部标准库，无第三方依赖）

| 包 | 职责 | 关键接口 |
| --- | --- | --- |
| `internal/llm` | 模型抽象 + DeepSeek(OpenAI 兼容)客户端 | `Model` |
| `internal/tool` | 工具注册表 + bash/fs/search/done | `Tool`、`Registry` |
| `internal/sandbox` | 执行边界：workspace 限定、超时、输出截断、环境净化 | `Executor` |
| `internal/permission` | 分层权限：语义风险识别、硬阻断、审批 | `Engine`、`Approver` |
| `internal/policy` | RuntimePolicy 控制策略对象与枚举 | — |
| `internal/router` | 任务分类 → RuntimePolicy | `Router` |
| `internal/plan` | 计划/审查/DAG/调度/验证 | `Planner`、`Reviewer`、`Verifier` |
| `internal/knowledge` | RAG + Memory：分类记忆、艾宾浩斯遗忘、后台整理、外部源桩 | `Store`、`Source`、`Retriever` |
| `internal/agent` | 编排：路由 + FastPath/PlanAct + ReAct 主循环 + 事件流 | `Loop`、`TaskExecutor`、`PlanRunner` |
| `internal/trajectory` | 结构化轨迹事件与 Recorder | `Recorder` |

---

## 落地对照设计文档

**P0 — Tool Registry / Permission Engine / Sandbox / 基础 Trajectory**
- `tool.Registry` 按 `ToolPolicy` 做 Tool-Exposure 过滤；工具 JSON Schema 校验。
- `permission.LayeredEngine`：只读策略拦截写工具；`risk.go` 语义识别 `rm -rf /`、fork bomb、
  提权、外发、凭证访问等并**硬阻断**；中/高风险动作走 `Approver`（CLI 交互 / auto）。
- `sandbox.LocalExecutor`：命令限定在 workspace，超时、输出截断、环境变量净化（隔离 API key）。
- `trajectory`：每次 ModelCall/ToolCall/PermissionChecked/Observation/Verification 落 JSONL，
  带 `trace_id/span_id/parent_id/timestamp`，可回放可审计。

**P1 — Task Router / Runtime Policy / 快慢分流**
- `router.HeuristicRouter`：关键词启发式 +（歧义时）LLM 分类；产出 `RuntimePolicy`。
- FastPath（低温、只读、少迭代）低延迟；PlanAct（可写、带验证）走结构化闭环。

**P2 — Plan Review / Task DAG / 并行调度 / Verifier**
- `plan.LLMPlanner` 产出结构化 Task（含 depends_on/read_set/write_set/risk_level/verification）。
- `plan.RuleReviewer` 6 维审查（目标/依赖/资源/安全/验证/回滚），发现阻断项回炉重规划。
- `plan.topoLayers` 环检测 + 拓扑分层；`parallelGroups` 只把**只读、低风险、无写冲突**的任务并行，
  写/高风险串行。
- `plan.LLMVerifier` 作为反馈比较器，对每个任务结果做 rubric 判定；strict 级失败触发一次修复。

**P3 — RAG in Loop / Memory / 记忆整理**
- **知识统一抽象**：`knowledge.Source` 把"记忆"和"外部资料"都视为知识；`FanOutRetriever`
  跨 Source 扇出检索融合（RAG）。外部知识库暂不实现——`WebSearch`/`web_search` 为桩，返回
  `ErrNotImplemented` 并被检索器优雅跳过。
- **长/短期记忆 + 分类结构化**：`Record{Scope:short_term|long_term, Category:preference/
  convention/solution/failure/fact}`；`FileStore` 按分类存 `.pegasus/memory/<category>.jsonl`，
  相同内容自动去重强化。`Store` 是扩展点，未来可换向量库。
- **每轮沉淀**：任务结束 `Consolidator` 用 LLM 从轨迹抽取"知识型/约定型"记忆（过滤、脱敏、
  置信度标注）存入长期记忆；`remember` 工具支持任务中主动记录。
- **RAG in loop**：任务/子目标开始前 `Recall` 注入相关记忆（`MemoryRecall` 事件），循环内
  `memory_search` 按需查证。
- **遗忘曲线**：后台 `Maintainer` 仅按记忆**量**（`CountThreshold`）触发整理——Agent 运行不
  连续，时间不是有意义的指标，只看记忆积累量。整理时用艾宾浩斯保持率 `R=exp(-Δt/S)`（`Δt`
  取每条记忆自身的 last-used，`S` 随使用次数×置信度增长，`pinned` 不衰减）结合 LRU，对
  `R<阈值` 的记忆丢弃、对超容量分类 LLM 压缩合并。

---

## 记忆与 RAG（Memory）

记忆持久化在 `<workspace>/.pegasus/memory/<category>.jsonl`，跨会话/进程复用：

```bash
# 第 1 轮：让 agent 记住一个项目约定（新进程）
pegasus -workspace ./proj -yes -p "记住约定：所有 Go 文件须以 // Package 注释开头，用 remember 存为 convention"

# 第 2 轮：另一个进程、同 workspace，相关任务会自动 Recall 并遵循该约定
pegasus -workspace ./proj -yes -p "创建 greeter.go 实现 Greet 函数"
#   → 日志出现 "recalled N memory item(s)"，生成的文件以 // Package 开头

# 查看记忆
cat ./proj/.pegasus/memory/convention.jsonl
```

工具：`remember`（写入分类记忆）、`memory_search`（RAG 召回）、`web_search`（外部源，未实现桩）。
记忆相关轨迹事件：`MemoryRecall / MemoryConsolidate / MemoryMaintain`。

---

## 轨迹（Trajectory）

每次会话在 `<workspace>/.pegasus/trajectory/<session_id>.jsonl` 生成一条结构化事件流：

```bash
# 查看某会话出现的事件类型
grep -o '"type":"[^"]*"' .pegasus/trajectory/*.jsonl | sort | uniq -c

# 查看被拒绝的权限决策（审计高风险阻断）
grep '"allow":false' .pegasus/trajectory/*.jsonl
```

事件类型：`Session / Turn / Route / Plan / PlanReview / ModelCall / ToolCall /
PermissionChecked / Observation / Verification / MemoryRecall / MemoryConsolidate /
MemoryMaintain / Artifact / Error`，通过 `trace_id`（会话）+ `parent_id/span_id`
串联整条执行链。

### 耗时分析（duration_ms）

每条事件都带一个一等字段 `duration_ms`（毫秒，含亚毫秒精度），记录该事件所代表的
操作实际消耗的时间，可直接做延迟/成本分析：

| 事件 | duration_ms 含义 |
| --- | --- |
| `ModelCall` | 一次模型调用（含流式拼装）耗时 |
| `Plan` / `PlanReview` / `Verification` | 规划 / 审查 / 验证各自耗时 |
| `PermissionChecked` | 权限判定耗时（**含人工审批等待**，可区分引擎开销与审批时延） |
| `Observation` | 工具执行耗时（bash/文件操作等） |
| `Route` | 任务分类耗时 |
| `Artifact` | 整轮任务的总墙钟时间 |

点状事件（`Session` 开启、`Turn` 开始）无耗时，字段省略。按类型聚合示例：

```bash
python3 - <<'PY'
import json,collections,glob
agg=collections.defaultdict(lambda:[0,0.0])
for f in glob.glob('.pegasus/trajectory/*.jsonl'):
    for l in open(f):
        e=json.loads(l); a=agg[e['type']]; a[0]+=1; a[1]+=e.get('duration_ms',0.0)
for t,(n,tot) in sorted(agg.items(),key=lambda x:-x[1][1]):
    print(f'{t:<18}{n:>4}  total={tot:>10.1f}ms  avg={tot/n:>8.1f}ms')
PY
```

---

## 扩展点

- **换/加模型**：实现 `llm.Model`（`Name`/`Complete`）即可，如接入其它 OpenAI 兼容后端或本地 mock。
- **加工具**：实现 `tool.Tool`（`Name`/`Description`/`Schema`/`Mutating`/`Execute`），
  在 `cmd/pegasus/main.go:buildRegistry` 注册，无需改动主循环。
- **换沙箱**：实现 `sandbox.Executor`，例如 Docker 隔离执行（对应设计文档 Trae 风格）。
- **换记忆后端**：实现 `knowledge.Store`（现为 `FileStore`），即可换成向量数据库做语义检索。
- **加知识源**：实现 `knowledge.Source`（如接入真实 web search / 内部知识库），检索器自动纳入 RAG。
- **换权限/审批/路由/计划/验证**：各自都是接口，可替换为规则版或模型版实现。

---

## 开发

```bash
go build ./...      # 构建
go vet ./...        # 静态检查
go test ./...       # 单元 + 确定性全栈集成测试（防能力劣化，无需网络）

# 实况 e2e（打真实 DeepSeek，需 Key）
DEEPSEEK_API_KEY=sk-... go test -tags e2e -timeout 30m ./tests/ -run E2E -v
```

回归护栏见 [`tests/`](tests/)：`fullstack_test.go` 用 mock model 驱动真实
Orchestrator 全链路（离线，进 CI）；`e2e_test.go`（`e2e` tag）记录集成 prompt + 检验方式，
跑真实二进制。详见 [tests/README.md](tests/README.md)。
