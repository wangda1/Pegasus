# Pegasus 落地架构（As-Built）

本文记录 Pegasus 当前**实现后**的架构，与 [`agent_design_philosophy.md`](agent_design_philosophy.md)
的方法论对照。哲学文档回答"应该怎么设计"，本文回答"实际怎么落地"。设计取舍的来龙去脉见
[`design-notes.md`](design-notes.md)。

## 一、一句话概括

把 LLM 当**黑箱被控对象**，用一圈接口化的外部控制组件（路由、权限、沙箱、计划审查、验证、
记忆、轨迹）把不确定性约束在**可观测、可审计、可回滚**的区间内。能力激发放在思考层（流式
reasoning、多方案规划），安全约束放在执行层（权限分层、工作区限定、审批）。

## 二、控制流

```
User Task
  │
  ▼
Task Router ──(启发式 + 必要时 LLM)──▶ RuntimePolicy{Mode, Temp, ToolPolicy, Approval,
  │                                                     Verify, RetrieveKnowledge}
  │
  ├─ RetrieveKnowledge? ──▶ Retriever 检索 top-N 记忆/KB 线索（RAG）
  │
  ├─ FastPath ───────────────────────────────▶ 轻量 ReAct（只读优先、低温、流式）
  │
  └─ PlanAct ─▶ Planner ─▶ Reviewer ─▶ Task DAG ─▶ Scheduler ─▶ (子 ReAct)×N ─▶ Verifier ─▶ Synthesize
  │
  每个工具调用 ─▶ PermissionEngine（Exposure→Schema→Policy→SemanticRisk→Approval→ExecBoundary）
  │                                    │
  │                                    ▼
  │                              Sandbox（workspace 限定 + 超时 + 环境净化）
  │
  任务结束 ─▶ Consolidator 抽取长期记忆 ─▶ Maintainer（量触发：艾宾浩斯遗忘/压缩）
  │
  全程 ─▶ Trajectory Recorder（结构化 JSONL 事件 + slog；每事件带 duration_ms）
```

## 三、包与接口（全部标准库，无第三方依赖）

| 包 | 职责 | 关键接口 / 类型 |
| --- | --- | --- |
| `internal/llm` | 模型抽象 + DeepSeek(OpenAI 兼容, SSE 流式) | `Model` |
| `internal/tool` | 工具注册表 + bash/fs/search/done/memory/websearch | `Tool`、`Registry` |
| `internal/sandbox` | 执行边界：workspace 限定、超时、输出截断、env 净化 | `Executor` |
| `internal/permission` | 分层权限：语义风险、硬阻断、审批 | `Engine`、`Approver` |
| `internal/policy` | RuntimePolicy 控制策略对象与枚举 | `RuntimePolicy` |
| `internal/router` | 任务分类 → RuntimePolicy | `Router` |
| `internal/plan` | 计划/审查/DAG/调度/验证 | `Planner`、`Reviewer`、`Verifier` |
| `internal/knowledge` | RAG + Memory：分类记忆、层级存储、遗忘、KB 摄入 | `Store`、`Source`、`Retriever` |
| `internal/trajectory` | 结构化轨迹事件与 Recorder | `Recorder` |
| `internal/agent` | 编排：路由 + FastPath/PlanAct + ReAct 主循环 + 事件流 | `Loop`、`TaskExecutor`、`PlanRunner` |
| `internal/config` | 配置：env/flags/JSON 文件 | `Config` |

**编排的三个协作接口**（`internal/agent`）：
- `Loop.Run(ctx, input) → <-chan Event`：顶层入口，返回事件流。
- `TaskExecutor.Execute(...)`：把一个子目标跑成一次 ReAct 到底；`Orchestrator` 自身实现它。
- `PlanRunner.Run(ctx, goal, clues, ...)`：Plan-Act 流水线（可选，nil 时退化为单 agent ReAct）。
  `agent` 定义接口、`plan` 实现，单向依赖，无环。

## 四、七层安全边界的落地

| 哲学层级 | 落地位置 |
| --- | --- |
| Tool Exposure | `tool.Registry.Specs(readOnly)` 按 ToolPolicy 过滤可见工具 |
| Tool Schema | 各 Tool 的 JSON Schema + 参数解析校验 |
| Policy | `permission`：只读策略禁写、路径/命令白名单 |
| Semantic Risk | `permission/risk.go`：识别 `rm -rf /`、fork bomb、提权、外发、凭证访问并硬阻断 |
| Approval | `permission/approval.go`：CLIApprover(交互 y/n/a) / AutoApprover |
| Execution Boundary | `sandbox.LocalExecutor`：workspace 限定 cwd、超时、env 净化（隔离 API key） |
| Audit | `trajectory`：PermissionChecked 等事件全量落盘 |

## 五、可观测性

- **结构化轨迹**：`<workspace>/.pegasus/trajectory/<session>.jsonl`。事件类型：`Session/Turn/
  Route/Plan/PlanReview/ModelCall/ToolCall/PermissionChecked/Observation/Verification/
  MemoryRecall/MemoryConsolidate/MemoryMaintain/Artifact/Error`。
- **关联**：`trace_id`(会话) + `span_id`/`parent_id` 串起整条执行链，可回放。
- **耗时**：每个"有耗时操作"的事件带 `duration_ms`（模型调用、工具执行、权限含审批等待、
  规划/验证、整轮 Artifact），可直接做延迟/成本分析。**流式 chunk 不落轨迹**——每次模型调用
  只记一条 `ModelCall`（聚合 usage/finish_reason），轨迹面向复现而非 token 流。

## 六、记忆与 RAG（P3）

- **知识统一抽象**：`Source` 把"记忆"和"外部资料"都当知识；`Retriever` 跨 Source 扇出融合。
- **层级存储**（文件系统式）：每个 category 一个区块，`<cat>/index.jsonl`(页索引表：摘要/最近
  使用/使用数/指纹/指针) + `<cat>/pages/<id>.json`(详情页)。检索先扫索引、只对命中项读详情页。
- **遗忘**：艾宾浩斯保持率 `R=exp(-Δt/S)`，`S` 随使用次数×置信度增长，`pinned` 不衰减；后台
  `Maintainer` 仅按**量**触发（Agent 运行不连续，时间无意义），`R<阈值` 丢弃、超容量 LLM 压缩。
- **检索时机**：`RuntimePolicy.RetrieveKnowledge` 决定——Plan-Act 恒检索并作为规划输入；Fast Path
  默认不检索，但**带用户倾向标记**（你的/我的/偏好…、yours/my/prefer…）时也检索。
- **知识库**：`make_knowledge -dir <docs>` 把文档切块建成同构层级 KB（`reference` 类、pinned），
  按 md5 增量重建（manifest 记录 hash+chunk id）。中文检索用 unigram+bigram 切分提升召回。

## 七、扩展点

新增实现只需满足接口、在 `cmd/pegasus/main.go` 组装处替换，主循环不动：
- `llm.Model` — 换/加模型 provider（或 mock）。
- `tool.Tool` — 加工具，`buildRegistry` 注册。
- `sandbox.Executor` — 换 Docker/远程隔离。
- `knowledge.Store` — 换向量数据库做语义检索；`knowledge.Source` — 接真实 web search。
- `permission.Engine`/`Approver`、`router.Router`、`plan.Planner/Reviewer/Verifier` — 规则版/模型版互换。

## 八、测试分层

- **确定性全栈**（`tests/fullstack_test.go`，进 `go test ./...`）：scripted mock model 驱动真实
  Orchestrator 全链路，离线锁死装配。
- **实况 e2e**（`tests/e2e_test.go`，`//go:build e2e`）：跑真实二进制打 DeepSeek，记录 prompt+检验。
- **单元**：各包（DAG 分层/并行、权限硬阻断、CJK 路由、记忆衰减/层级/增量、配置加载等）。
