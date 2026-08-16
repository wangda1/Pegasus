# 面向不可靠 LLM Agent 的设计哲学与架构

> **主要判断**
>
> - **哲学**：不要让黑盒 Agent 变得绝对可靠，而要让外部控制系统保证整体可靠。
> - **方法**：用 Plan Review、RAG、Memory、Trajectory、Policy 和 Sandbox 组成闭环。
> - **执行**：简单任务走快速决策，复杂任务走 Plan-Act，高风险任务先审查再执行。
> - **原则**：大胆假设，小心求证；思考可发散，行动必须受控。

本文整理了我们围绕 Claude Code、Codex、Trae Agent 源码和 Agent Loop 设计展开的讨论，并吸收《工程控制论》关于黑箱对象、负反馈闭环、系统辨识和稳定性优先的思想。目标不是给出一个单点实现，而是沉淀一套可复用的 Agent Runtime 设计方法论。

---

## 一、问题背景

LLM Agent 的核心矛盾是：模型能力足够强，可以规划、写代码、调用工具和综合信息；但模型行为并不完全可靠，输出存在非确定性，工具调用可能越界，长任务可能遗忘目标，复杂任务可能在错误计划上持续执行。

因此，Agent 系统不能被设计成一个简单的“LLM 调工具”循环。更合理的视角是把 LLM Agent 当成一个不可完全解释、不可完全预测的黑箱被控对象，再用外部 Runtime 建立观测、比较、约束、执行和学习的控制闭环。

> **核心设计命题**：Agent Runtime 的职责不是相信模型，而是组织模型；不是阻止模型思考，而是约束模型行动；不是消灭不确定性，而是把不确定性限制在可观测、可回滚、可审计的安全区间内。

## 二、理论锚点：工程控制论视角

钱学森《工程控制论》的重要启发是：面对复杂、非线性、内部不可完全掌握的对象，工程师不必完全吃透其内部机理，可以通过外部观测、闭环反馈和边界约束，让整体系统维持在安全可用区间。

这与现代 Agent 安全治理高度一致。LLM、工具执行器、MCP 服务、代码仓库和外部系统共同构成一个复杂黑箱。可靠性不能只靠模型自觉，需要靠 Runtime 外层控制系统兜底。

| 控制论概念 | 工程含义 | Agent Runtime 对应物 |
| --- | --- | --- |
| 黑箱对象 | 不要求完全理解内部机理，只关注输入、输出和外部状态。 | LLM、Agent、工具执行器和外部服务。 |
| 负反馈闭环 | 观测状态，与目标边界比较，再施加干预。 | Trajectory、Policy、Verifier、Sandbox、Scheduler。 |
| 不可靠元件 | 元件会失败，但系统可通过冗余、约束和隔离保持稳定。 | 模型可能幻觉、工具可能失败、任务可能死循环，但 Runtime 保持可控。 |
| 饱和限制 | 资源、时间、电流、推力都有硬上限。 | Timeout、Quota、Memory Limit、Max Iteration、Kill Switch。 |
| 稳定性优先 | 先保证系统不发散，再追求最优性能。 | 先控制爆炸半径，再提升自动化率和吞吐。 |
| 系统辨识 | 通过持续观测输入输出，迭代修正控制策略。 | 事件复盘、规则迭代、记忆整理、混沌测试。 |

```mermaid
flowchart LR
    A[设定允许边界] --> C{比较器}
    B[黑箱 Agent] --> S[外部观测]
    S --> C
    C -- 正常 --> B
    C -- 轻微越界 --> D[调节干预]
    C -- 严重越界 --> E[强制切断]
    E --> F[故障隔离]
    S --> G[系统辨识]
    G --> A
```

## 三、设计哲学

Agent 设计需要同时承认两件事：LLM 的认知能力值得激发，LLM 的执行能力必须受控。系统应当给模型足够的思考空间，但把行动权限收敛到可验证、可审批、可回滚的边界内。

### 3.1 Reasoning Freedom 与 Execution Freedom 分离

开放性任务可以允许模型提出大胆假设、多方案对比和反事实推演，但不代表它可以自由写文件、部署服务或访问外部系统。确定性任务可以低温、严格复现，但仍然要记录轨迹和执行审计。

| 任务类型 | 认知自由度 | 执行自由度 |
| --- | --- | --- |
| 代码修复 | 中等，允许定位和假设，但需要收敛。 | 限定工作区写入，shell 受控，必须测试验证。 |
| 架构设计 | 高，鼓励多方案、类比和反方论证。 | 默认只读，不直接修改生产资源。 |
| 线上诊断 | 中等，需要假设和证据循环。 | 只读观测优先，缓解动作需要审批。 |
| 数据迁移 | 低，计划和步骤必须稳定。 | 强审批、dry-run、checksum、回滚预案。 |

### 3.2 大胆假设，小心求证

Agent Loop 应该允许模型在探索阶段发散：提出多个假设、多个方案、多个风险链路。进入执行阶段后，系统必须降温、收权和验证，用事实、测试、指标和审批把候选方案收敛成可执行动作。

这条原则对应两个不同阶段：Exploration 阶段鼓励创造性，Verification 阶段要求严格证据。失败的 Agent 往往不是不会假设，而是把未经求证的假设直接变成了行动。

### 3.3 稳定性优先于自动化率

Agent Runtime 的第一目标是系统不失控。提高自动化率、减少人工确认、增加并行度和扩大工具权限，都必须服从稳定性边界。一个能自动完成 80% 任务但偶尔破坏生产环境的 Agent，不如一个完成 50% 任务但边界稳定、可审计、可回滚的 Agent。

## 四、总体架构

推荐的 Agent Runtime 不是单个 loop，而是一组控制组件围绕黑箱 Agent 形成的闭环。核心模块包括 Task Router、Expert Workflow、RAG、Memory、Plan、Review、Scheduler、Permission、Executor、Verifier、Trajectory 和 Learning。

```mermaid
flowchart TD
    U[User Task] --> R[Task Router]
    R --> M[Mode Controller]
    M --> E[Expert Workflow]
    E --> C[Context Builder]
    C --> K[RAG and Memory]
    K --> P[Plan Generator]
    P --> PR[Plan Reviewer]
    PR --> S[Task Scheduler]
    S --> PE[Permission Engine]
    PE --> X[Tool Executor]
    X --> O[Observation]
    O --> V[Verifier]
    V --> T[Trajectory Store]
    T --> L[Memory Consolidator]
    V -->|continue| S
    V -->|finish| F[Final Response]
```

| 模块 | 职责 | 控制论角色 |
| --- | --- | --- |
| Task Router | 识别任务复杂度、风险等级、确定性要求和用户期望。 | 目标识别 |
| Mode Controller | 选择 Fast Path、Plan-Act 或 Deliberation 模式。 | 控制策略选择 |
| Expert Workflow | 按代码、研究、SRE、安全、数据等专家惯例组织任务。 | 控制模板 |
| RAG and Memory | 检索资料、历史案例、项目规范和用户偏好。 | 外部传感器 |
| Plan Reviewer | 审查计划的依赖、风险、资源、验证和回滚。 | 比较器 |
| Permission Engine | 判断工具调用是否允许、是否审批、是否需要沙箱。 | 边界控制器 |
| Tool Executor | 在本地、沙箱、Docker 或远端环境中执行动作。 | 执行机构 |
| Verifier | 用测试、指标、证据、Rubric 或人工审查判断结果。 | 反馈比较器 |
| Trajectory Store | 记录模型调用、工具动作、安全决策和状态迁移。 | 观测系统 |
| Memory Consolidator | 从轨迹中整理长期记忆，修正后续策略。 | 系统辨识 |

## 五、任务模式：快思考与慢计划

Agent 不应该对所有任务套同一种重型流程。简单任务需要快速判断并完成，复杂任务需要结构化 Plan-Act，高风险任务需要 Plan Review 和审批。模式选择的关键维度是复杂度、风险、可逆性、外部副作用、不确定性和验证成本。

| 模式 | 适用任务 | Loop 形态 | 控制重点 |
| --- | --- | --- | --- |
| Fast Path | 低风险、低复杂度、无副作用任务。 | 直接回答或轻量工具调用。 | 低延迟，避免过度规划。 |
| Plan-Act | 多步骤代码、排障、数据处理和文档生成。 | 计划、执行、观察、验证、修复。 | 计划质量和验证闭环。 |
| Deliberation | 架构设计、开放命题、方案选型和战略判断。 | 多假设、多方案、批判、综合。 | 创造性和证据校准。 |
| Safety Gate | 部署、迁移、删除、外部写入等高风险动作。 | 计划审查、审批、dry-run、执行、审计。 | 稳定性和爆炸半径。 |

Hybrid 模式尤其重要。很多工程任务先需要探索，再需要确定性执行。探索阶段可以提高 temperature、扩大只读检索范围、并行分析多个方案；执行阶段必须降低 temperature、收窄工具集合、提升审批等级，并用测试或指标作为终止条件。

## 六、Plan：控制策略而非中间文本

Plan 是 Agent Runtime 的控制策略。它不应该只是几条自然语言步骤，而应该是可以审查、调度、并行化、验证和回滚的结构化对象。计划错误通常比执行错误更危险，因为执行能力越强，错误计划造成的破坏越大。

### 6.1 Plan 的必要字段

```json
{
  "id": "T1",
  "name": "分析权限边界实现",
  "type": "read_analysis",
  "depends_on": [],
  "read_set": ["src/permissions/**"],
  "write_set": [],
  "side_effects": [],
  "risk_level": "low",
  "tool_policy": "read_only",
  "expected_output": "权限链路摘要",
  "verification": "由 synthesis task 引用并交叉校验",
  "rollback": "not_required",
  "parallelizable": true,
  "merge_strategy": "summary_reduce"
}
```

### 6.2 Plan Review Gate

Plan Review 应该像人类专家评审方案一样发生在行动前。Review 的重点不是润色计划，而是发现目标错位、依赖遗漏、资源冲突、安全风险、验证缺失和回滚不可行。

| 审查维度 | 需要回答的问题 | 阻断条件 |
| --- | --- | --- |
| 目标一致性 | Plan 是否回答用户真实需求，是否引入了不必要目标。 | 目标偏离或过度扩张。 |
| 依赖关系 | 哪些任务必须先完成，哪些可以并行。 | 依赖缺失或循环依赖。 |
| 资源冲突 | read_set、write_set、端口、数据库和外部系统是否冲突。 | 写写冲突且无法隔离。 |
| 安全边界 | 是否需要审批、沙箱、只读模式或限额。 | 高风险动作无审批路径。 |
| 验证方法 | 成功标准是否可观测，测试或指标是否明确。 | 无法判断是否完成。 |
| 回滚策略 | 失败后能否恢复，是否存在 one-way door。 | 不可逆动作无备份或 dry-run。 |

## 七、专家工作流：不同 Agent 的惯例模式

当前模型还没有达到真正的多脑专家组织能力，Runtime 需要显式注入不同任务专家的惯例工作模式。专家化不只是换 prompt，而是更换 Plan Schema、工具策略、验证策略、记忆策略和终止条件。

| 专家类型 | 惯例工作流 | 终止条件 |
| --- | --- | --- |
| Code Agent | 复现问题、定位根因、最小修改、运行测试、输出 diff。 | 相关测试通过且变更可解释。 |
| Research Agent | 问题拆解、检索证据、证据分级、综合结论、标注缺口。 | 关键问题有证据支撑，缺口显式暴露。 |
| SRE Agent | 症状、影响面、指标日志、假设、缓解、复盘。 | 根因或候选根因明确，缓解动作可执行。 |
| Security Agent | 资产、威胁模型、攻击路径、风险等级、修复和验证。 | 风险可分级，修复方案可验证。 |
| Data Agent | 口径确认、数据质量、指标拆解、异常归因、结论建议。 | 指标口径清楚，结论与数据一致。 |
| Design Agent | 背景约束、目标、非目标、方案、权衡、风险和 rollout。 | 推荐方案、适用条件和反对意见都明确。 |

## 八、RAG：贯穿任务的外部知识传感器

RAG 不应该只是回答前的一次检索。复杂任务中，Agent 会在计划、执行、验证和复盘阶段不断发现信息缺口，因此 RAG 应该作为 loop 内工具持续参与。

一个可靠的 RAG 子系统需要记录来源、时效、权威性、适用范围和冲突信息。对于内部工程任务，RAG 还应能召回项目规范、历史事故、代码模式、用户偏好、专家经验和类似任务轨迹。

| 阶段 | RAG 作用 | 输出形态 |
| --- | --- | --- |
| Plan | 检索规范、历史案例、架构约束和类似任务。 | 计划依据和风险提示。 |
| Act | 遇到未知 API、错误日志、库行为时补充资料。 | 局部证据和操作建议。 |
| Review | 检索最佳实践、历史决策和反例。 | 反方意见和改进建议。 |
| Learn | 把本次轨迹整理成可召回经验。 | 长期记忆和规则更新。 |

## 九、记忆与在线学习

Agent Memory 可以借鉴海马体的分层整理思路：短期记忆负责当前任务内的一致性，长期记忆负责跨任务经验沉淀。在线学习不应直接把所有对话写入长期记忆，而应经过抽取、过滤、脱敏、归因和置信度标注。

### 9.1 短期记忆

短期记忆服务当前任务，包含当前目标、已确认事实、Plan、已执行步骤、工具观察、未解决问题、临时假设、用户偏好和风险状态。它可以被压缩，但压缩后必须保留任务目标、关键决策和未完成约束。

### 9.2 长期记忆

长期记忆服务未来任务，包含用户偏好、项目约定、常见故障模式、有效解决方案、失败案例和工具经验。每条长期记忆都应该有来源、适用范围、置信度、更新时间和衰减策略，避免过期经验污染后续决策。

```go
type MemoryRecord struct {
    ID           string
    Scope        string
    Content      string
    SourceTrace  string
    Confidence   float64
    LastUsedAt   time.Time
    DecayPolicy  string
    Sensitivity  string
}
```

## 十、任务并行：从线性步骤到 Task DAG

Plan 后的任务不一定串行。正确做法是把 Plan 表达为 Task DAG，再由调度器根据依赖、资源读写集、副作用、安全等级和合并策略决定并行组。

> **并行原则**：只读探索尽量并行，写入修改谨慎并行，高风险动作强制串行，合成验证必须串行收敛。

| 判断维度 | 并行条件 | 串行条件 |
| --- | --- | --- |
| 数据依赖 | 任务之间无 depends_on 关系。 | B 需要 A 的输出才能执行。 |
| 读写集合 | read-read 或写入资源完全隔离。 | write-write 冲突或 read-write 造成不一致。 |
| 副作用 | 无外部写入，或副作用资源隔离。 | 部署、迁移、删除、发消息、改配置。 |
| 工具能力 | 工具声明支持并行，且 Runtime 验证通过。 | shell、git、包安装、编辑器等状态型工具。 |
| 风险等级 | 低风险读操作或隔离沙箱实验。 | 高风险动作、审批动作、不可逆动作。 |
| 合并策略 | 结果可确定合并，如 summary reduce。 | 两个任务都重写同一份核心设计或接口。 |

## 十一、安全边界：七层控制策略

安全边界需要分层，不应只依赖 prompt。模型可以被告知规则，但真正的可靠性来自 Runtime 的强制检查、审批、隔离和审计。

| 层级 | 作用 | 示例 |
| --- | --- | --- |
| Tool Exposure | 决定模型能看到哪些工具。 | 隐藏高危工具。 |
| Tool Schema | 校验工具名、参数、路径和子命令。 | 拒绝非法参数。 |
| Policy | 按用户、workspace、PSM、Owner、环境判断权限。 | 只读生产资源。 |
| Semantic Risk | 理解动作意图，识别删除、外发、提权和访问凭证。 | Guardian Review。 |
| Approval | 高风险动作进入用户或专家审批。 | 部署前确认。 |
| Execution Boundary | 用 sandbox、Docker、readonly FS 和网络策略限制执行。 | 容器执行 bash。 |
| Audit | 记录工具调用、决策原因、输出、审批和验证结果。 | Trajectory。 |

## 十二、结构化轨迹记录

Trajectory 是 Agent Runtime 的传感器系统。它不只是日志，而是支撑复现、审计、调试、评估、回放、归因和系统辨识的结构化事件流。

推荐的层级模型是 Session、Turn、Step、ModelCall、ToolCall、PermissionDecision、Observation、Verification、StateTransition 和 Artifact。每个事件都应有 trace_id、span_id、parent_id 和 timestamp，使整条执行链路可回放。

```go
type TraceEvent struct {
    EventID    string
    SessionID  string
    TurnID     string
    StepID     string
    Type       string
    Timestamp  time.Time
    Actor      string
    Payload    json.RawMessage
    ParentID   string
    TraceID    string
    SpanID     string
}
```

| 事件类型 | 关键字段 | 用途 |
| --- | --- | --- |
| ModelCall | model、temperature、prompt hash、token、finish reason。 | 复现和成本分析。 |
| ContextBuilt | 文件片段、历史摘要、RAG 结果、token count。 | 解释模型依据。 |
| ToolCall | tool、arguments、risk、execution mode、result hash。 | 审计行动。 |
| PermissionChecked | policy、risk、decision、matched rules、reviewer。 | 安全追责。 |
| Verification | verifier、command、expected、actual、status。 | 判断完成质量。 |
| StateTransition | from、to、trigger、state hash、mutation summary。 | 排查死循环和中断。 |

## 十三、确定性任务与开放性任务的能力激发

Agent Runtime 应该根据任务类型动态调整采样、工具、验证和终止条件。确定性任务要求可复现，开放性任务要求有创造性，但两者都必须处在安全边界内。

| 维度 | 确定性任务 | 开放性任务 |
| --- | --- | --- |
| 采样策略 | 低 temperature，减少随机性。 | 中高 temperature，允许多方案探索。 |
| 计划策略 | 最小计划，步骤固定，可验证。 | 多假设、多路径、多角色 critique。 |
| 工具策略 | 最小工具集，写操作受控。 | 默认只读，检索和分析可并行。 |
| 验证策略 | 测试、schema、golden、checksum。 | 反方论证、rubric、证据完整性。 |
| 终止条件 | 验证通过或明确不可修复。 | 推荐方案、适用条件和未知项明确。 |

## 十四、从三个主流 Agent 的实现得到的启发

Claude Code、Codex 和 Trae Agent 分别代表三种 Agent Loop 取舍。它们没有绝对优劣，关键在于产品形态和风险边界不同。

| 框架 | 设计哲学 | 安全边界 | 可借鉴点 |
| --- | --- | --- | --- |
| Claude Code | 交互式状态机，强调用户确认、恢复和上下文维护。 | Permission Context、工具自检、用户确认、分类器。 | 人机协同和交互恢复。 |
| Codex | 分层 Actor Runtime，强调事件协议、安全治理和多环境执行。 | PermissionProfile、Approval、Sandbox、Guardian。 | 生产级 Runtime 分层。 |
| Trae Agent | 工程化 ReAct，强调任务执行、Docker 隔离和轨迹记录。 | 工具白名单、参数校验、Docker Executor。 | SWE 任务闭环和容器隔离。 |

如果设计内部工程 Agent，推荐以 Codex 式 Runtime 治理为底座，吸收 Claude Code 的交互确认和恢复能力，再引入 Trae Agent 的轨迹记录和隔离执行。

## 十五、推荐接口抽象

```go
type AgentLoop interface {
    Run(ctx context.Context, input UserInput) (<-chan Event, error)
}

type TaskRouter interface {
    Classify(ctx context.Context, input UserInput) (RuntimePolicy, error)
}

type Planner interface {
    BuildPlan(ctx context.Context, state AgentState, policy RuntimePolicy) (Plan, error)
}

type PlanReviewer interface {
    Review(ctx context.Context, plan Plan, policy RuntimePolicy) (ReviewVerdict, error)
}

type PermissionEngine interface {
    Check(ctx context.Context, action ToolAction, policy RuntimePolicy) (Decision, error)
}

type ToolExecutor interface {
    Execute(ctx context.Context, action ToolAction) (Observation, error)
}

type Verifier interface {
    Verify(ctx context.Context, state AgentState, policy RuntimePolicy) (Verdict, error)
}

type MemoryStore interface {
    Recall(ctx context.Context, query MemoryQuery) ([]MemoryRecord, error)
    Consolidate(ctx context.Context, trace Trace) ([]MemoryRecord, error)
}
```

```go
type RuntimePolicy struct {
    Mode              AgentMode
    Temperature       float64
    MaxIterations     int
    MaxBranches       int
    ToolPolicy        ToolPolicy
    ApprovalPolicy    ApprovalPolicy
    SandboxPolicy     SandboxPolicy
    VerificationLevel VerificationLevel
}
```

## 十六、落地路线

建议按“先控风险，再提能力”的顺序落地。不要一开始追求全自动复杂 Agent，而是先把任务分类、权限、轨迹和验证链路建稳，再逐步加入专家工作流、记忆整理和多分支探索。

| 阶段 | 建设内容 | 验收标准 |
| --- | --- | --- |
| P0 | Tool Registry、Permission Engine、Sandbox、基础 Trajectory。 | 所有工具调用可审计，高风险动作可阻断。 |
| P1 | Task Router、Runtime Policy、Fast Path 与 Plan-Act 分流。 | 简单任务低延迟，复杂任务有结构化 Plan。 |
| P2 | Plan Review、Task DAG、并行调度、Verifier。 | 并行只发生在无冲突任务，结果有验证闭环。 |
| P3 | RAG in Loop、专家工作流、Memory Consolidation。 | 任务中可按需查证，经验可跨任务复用。 |
| P4 | Guardian、风险分类器、混沌测试、策略自适应。 | 系统能识别失控模式并迭代边界。 |

## 十七、开放问题

- **Plan Review 的成本**：哪些任务必须人工审查，哪些可以由专家 Agent 或规则审查。
- **记忆污染**：如何防止一次错误经验进入长期记忆并影响后续任务。
- **Guardian 误判**：审查模型如何校准，是否需要多 Judge 或规则兜底。
- **并行写入合并**：是否采用多 workspace patch merge，还是限制写任务串行。
- **RAG 权威性**：内部知识、外部网页、历史轨迹冲突时如何裁决。
- **可复现性**：开放性任务需要保留多少随机性，确定性任务是否需要 seed 和 prompt hash。

## 十八、推荐结论

> **推荐架构**：以工程控制论为底层思想，把 LLM Agent 当成黑箱被控对象，用 Plan Review、外部观测、权限边界、沙箱执行、验证反馈和记忆整理组成可治理 Runtime。能力激发放在思考层，安全约束放在执行层；简单任务快速决策，复杂任务结构化计划，高风险动作先审查再执行。

这套架构的判断标准不是“Agent 是否看起来聪明”，而是它能否在不可靠模型、不可靠工具和不完整信息之上，持续交付可观测、可审计、可验证、可回滚的工程结果。
