# ADR 0257: 一个文件夹可以同时属于多个逻辑项目，上下文由会话绑定的项目决定

- Status: Accepted（第 1–5 步已实现，见文末实施记录）
- Date: 2026-12-05
- Amends: [ADR 0249](0249-chatgpt-style-logical-project-groups.md)
- Related: [ADR 0234](0234-project-owned-memory-context.md)、
  [ADR 0236](0236-restore-archived-project-on-session-import.md)，
  [`spec/03-runtime/04-data-storage`](../spec/03-runtime/04-data-storage.md)，
  [`spec/04-ux/09-interaction-patterns`](../spec/04-ux/09-interaction-patterns.md)

## 摘要

我们让一个文件夹可以被任意多个逻辑项目引用（作为根），并把"这个文件夹属于谁"和"这次会话该看到哪套指令与记忆"彻底拆成两件事。

三条不变量：

1. **绑定决定上下文。** 会话在创建（或导入/迁移）时写入 `group_id`，此后行为上下文只认这个绑定，与置顶顺序、最近打开时间、同一个文件夹还被谁引用都无关。`agent.prompt` 只读绑定，绝不改写。
2. **绑定不可变。** 已绑定会话不接受改绑；只有显式的导入/迁移接口可以写绑定，且只对未绑定会话生效。
3. **渲染器按绑定归属。** 同一个路径可以出现在多个项目行里，但每条会话只属于一个项目；行身份是项目，不是文件夹。

范围约束：一个文件夹可以是任意多个项目的普通根，但**至多作为一个项目的 primary**。这是本轮为渲染器项目身份（primary 路径即项目行键）保留的约束；放开多 primary 需要把 `openProjects`、`projectMeta`、归档恢复与 RPC 项目身份整体改为 group id，不在本轮范围。

改动分三层：根归属不再唯一（kv 读取语义变化 + primary 唯一校验）；会话自己记住绑定的项目（`sessions.group_id`，schema v22 → v23，旧行留 `NULL` 走确定性回退）；渲染器按 `groupId` 归属会话。`projects` 表的 `path UNIQUE` 保持不变。

## 背景：B 文件夹确实同时服务两个项目，而第二个项目建不出来

先看用户实际撞到的那堵墙。用户先建了项目 1，它只有一个根 `A`。需求变化后 `A` 和 `B` 有了关联，于是把 `B` 也加进项目 1 —— 这一步是支持的，`ProjectGroupRecord.roots` 本来就是复数。但接着用户发现 `B` 又和项目 2 有关，想把 `B` 挂到项目 2 时，请求被直接拒绝：

```rust
// crates/host-core/src/db/project_groups.rs:165-170
if self
    .project_group_for_path(&path)?
    .is_some_and(|group| !group.legacy)
{
    return Err(anyhow!("folder already belongs to a project group: {path}"));
}
```

渲染器把这条原生英文错误原样弹给用户，因为它的去重只处理"用户这一次选中的多个文件夹之间"：

```ts
// apps/desktop-tauri/src/stores/slices/project-slice.ts:270-275
all.findIndex(
  (candidate) => normalizeProjectPath(candidate) === normalizeProjectPath(path),
) === index,
```

它从不查库里这个文件夹是否已被别的项目占用。于是用户看到的是一个没有任何解释的错误，而他的诉求在业务上完全合理：`B` 里那些文件就是同时服务两摊事。

现在说清这条限制的来源。它不是"一个项目有多个根"推出来的 —— 恰恰相反，是 `project_group_for_path` 的**返回类型**把它写死的：

```rust
// crates/host-core/src/db/project_groups.rs:135-143
pub fn project_group_for_path(&self, path: &str) -> Result<Option<ProjectGroupRecord>> {
    ...
    Ok(self
        .list_project_groups()?
        .into_iter()
        .find(|group| group.roots.iter().any(|root| root.path == canonical)))
}
```

`Option` 加 `.find()`，字面意思就是"至多一个"。它被两类调用方共用：

| 调用方 | 决定什么 |
|---|---|
| `apps/desktop-tauri/src-tauri/src/launch.rs:187-248`（经 `project.group.context` RPC） | 每个 turn 注入给 agent 的 instructions 与 memory |
| `crates/host-core/src/rpc/mod.rs:847-880` | 工具绝对路径的 containment base |
| `crates/host-core/src/db/project_groups.rs:478-494` | 上述两处共用的"路径 → 组"实现 |

关键点是：今天的注入并不发生在 `project_group_context_for_path` 里，而是在每个 turn 由壳层用 `session.projectPath` 调 RPC：

```rust
// apps/desktop-tauri/src-tauri/src/launch.rs:476-478
let project_path = str_field(session, "projectPath").map(String::from);
let (project_instructions, project_memory) =
    load_project_instructions(state, project_path.as_deref()).await;
```

因此"能不能多归属"本质上是"这张会话该对应哪个项目"能不能有多个答案。今天是靠**禁止第二个答案**来回避回答的。

## 设计

### 1. 把"归属"和"上下文解析"拆开，这是全套改动的地基

今天的链条是：

```
session → project_path → project_group_for_path(path) → 唯一的 group → 该 group 的 memory/instructions
```

`session` 从未说过自己属于哪个项目，它是**从路径反推**出来的。路径一旦可能对应多个项目，这条链就断了。

改后的链条是：

```
session → group_id（显式存储）→ 该 group → 该 group 的 memory/instructions
                                    ↘ 该 group 的 roots → 工具可见范围
```

路径不再是上下文的间接依据，只是一个**成员关系的键**。写绑定的时机被限制为四种：会话创建、导入、显式迁移，以及启动期对 `NULL` 行的收敛（见 §3，只填 `NULL`，绝不改绑）；`agent.prompt` 永远不写绑定。

### 2. 根归属从"至多一个"改成"任意多个"，但 primary 跨组唯一

`project_group_for_path` 改名并改返回类型：

```rust
/// 返回所有把 `path` 列为根的项目。
/// 必须包含 legacy 组，并保持 list_project_groups 的排序
/// （pinned → last_opened_at → name），这样 first() 与今天的语义逐位一致；
/// 但调用方不得用它决定上下文 —— 上下文只认会话绑定或 primary。
pub fn groups_claiming_path(&self, path: &str) -> Result<Vec<ProjectGroupRecord>>;
```

`project_group_for_path` 保留为 `groups_claiming_path(path)?.into_iter().next()` 的兼容包装，等调用方全部迁走再删。`create_project_group` 与 `update_project_group` 里那两处 `already belongs to` 校验删掉，改成"允许多归属"。

同时新增一条约束：**一个路径至多作为一个非 legacy 组的 `primary_path`**。创建/编辑时如果选中的 primary 已是另一个组的 primary，返回明确错误（建议 `PRIMARY_ROOT_CONFLICT`），而不是静默接受。理由是本轮渲染器的项目身份仍是 primary 路径：

- 侧栏 `openProjects` 与 `ProjectsPage` 的项目行按 `primaryPath` 建键；
- `projectMeta`（置顶、归档、折叠）也按路径存储；
- 壳层的可见 workspace 是单个路径，`session.projectPath` 由当前项目行给出；
- ADR 0236 的归档恢复按项目路径比较。

如果允许同一路径做多个项目的 primary，这些地方需要整体改为 group id 键控，那是一次大得多的渲染器迁移，不应混在本 ADR 里。

注意我们**不新增 `project_roots` 关系表**。项目记录本来就存在 kv 里（`projectGroups` / `projectGroupMemory` / `projectGroupInstructions`，见 `project_groups.rs:11-13`），而 `list_project_groups` 今天已经是"读出全部再过滤"，把 `Option` 换成 `Vec` 不改变渐进复杂度（只是不再早停，量级可忽略）。ADR 0249 当初拒绝"立刻上关系表"的理由（`:69-71`）依然成立，这里不推翻它。

`detached_paths` 的语义保持项目内私有：它只表示"**本**项目不再声称拥有这个路径"，不再承担"谁都不许再要这个路径"的职能。需要说准的是：它仍会参与 `list_project_groups` 的 `used_paths`（`project_groups.rs:104-124`），从而抑制该路径的 legacy 投影；也就是说，当没有别的组认领它时，这个文件夹会彻底退出项目视野。这是预期行为，不是多归属引入的新语义。

### 3. 会话记住自己绑定的项目（schema v22 → v23）

这是本提案唯一的 schema 变更：

```sql
ALTER TABLE sessions ADD COLUMN group_id TEXT;
CREATE INDEX IF NOT EXISTS idx_sessions_group_id ON sessions(group_id)
  WHERE group_id IS NOT NULL;
PRAGMA user_version = 23;
```

`group_id` 可空。`NULL` 的语义是明确的：**这条会话没有显式绑定项目，走下面的确定性回退**。旧数据、以及任何不认这个字段的调用方，都不需要立刻改。`group_id` 指向 kv 里 stored group 的 id，不建 SQL 外键；legacy 组（`legacy:<path>`）不写入绑定，它们继续走项目级回退。

回填在 Rust 里做，因为需要读 kv 并做路径规范化，SQL 做不到。回填**优先按 primary 匹配**，避免依赖排序：

```
for session in sessions where project_id is not null and group_id is null:
    path      = projects.path(session.project_id)
    primary   = 非 legacy 组中 primary_path == path 的组（列表；primary 跨组唯一 ⇒ 长度 ∈ {0,1}）
    claimants = 非 legacy 组中把 path 列为任意 root 的组（列表；含 primary 自身）
    match (primary.len(), claimants.len()):
        (1, _) => session.group_id = primary[0].id
        (0, 1) => session.group_id = claimants[0].id
        _      => 留 NULL，交给回退规则，绝不猜
```

历史上会话都是按组的 primary 路径创建的（ADR 0249 Decision 3），所以 `primary.len() == 1` 几乎是必然；`primary.len() == 0 && claimants.len() > 1` 只可能来自"路径同时是别的组的二级根"，此时留 `NULL` 是安全的。回填只填 `NULL`，幂等，中断重跑安全。它不只是 v22 → v23 那一步：**每次启动**都会重跑，因为 `NULL` 可能是持久状态而非瞬态——会话创建时路径还没被任何组认领，或当时多个二级根候选。一旦这条路径后来成为某个组的 primary（或唯一 claimant），下一次启动就会把这些会话收敛上来，并发出 `session.group_binding.adopted` 计数事件（§4）。ADR 没有禁止这种回溯绑定，这里把它写成正式语义：启动期的收敛是**第四种**写入时机，只作用于 `NULL` 行，绝不覆盖已有绑定。

绑定写入的范围必须覆盖**全部**会话创建路径，而不只是渲染器：

| 入口 | 规则 |
|---|---|
| `session.create`（`sessions.rs:1178-1243`） | 接受可选 `groupId`；校验组存在、非 legacy、`roots` 包含 `projectPath` 后落库；未传时按 primary 唯一自动绑定（覆盖渲染器/插件/定时任务等所有创建方） |
| `session.fork`（`sessions.rs:1474-1483`） | `INSERT ... SELECT` 必须一并复制 `group_id` |
| `session.moveProject`（`sessions.rs:1638-1641`） | 接受可选 `groupId`；未传时绑定到"新路径的 primary 组"（唯一），否则清 `NULL` |
| 插件导入（`plugin_sessions.rs:449-465`） | 按导入项目的 primary 组解析并写入；对应 ADR 0236 的恢复逻辑 |
| `scheduled.run`（`rpc/mod.rs:2828-2842`） | 按任务自己的 `project_id` 解析 primary 组并绑定（见 3.1）；任务无项目时回退当前 workspace 并留 `NULL` |
| `session.bindGroup`（新增） | 仅用于导入/迁移；只允许把 `NULL` 改成某组，拒绝改绑已有绑定 |
| `agent.prompt` | 只读绑定，不接受 `groupId`，绝不落库 |

`SessionSummary` 与 `session.list/get` 需要新增 `group_id` / `groupId` 字段（可选、向后兼容）。没有它，渲染器无法按项目归属会话。

### 3.1 定时任务跟随它所属的项目，而不是跟随当前打开的 workspace

今天的 `scheduled.run` 用**当前 workspace** 给新会话定项目：

```rust
// rpc/mod.rs:2840
st.workspace.get().map(|w| w.path),
```

而 `scheduled_tasks.project_id` 这一列从建表起就存在（`db/schema.rs:197`），却**从来没被写进去过**：`create_task` 的 INSERT 只带 `id, title, prompt, cadence, config_json, enabled, created_at, updated_at`（`scheduled.rs:203-207`），`update_task` 的 UPDATE 也不碰它（`scheduled.rs:225-232`），`ScheduledTask` 结构体里根本没有这个字段（`scheduled.rs:14`），`TASK_SELECT` 也不选它（`scheduled.rs:188-190`）。

后果不是"留空"，而是**自信地绑错**：用户为项目 1 建了定时任务，执行时若当前 workspace 已切到项目 2，新会话会被绑定到项目 2，指令与记忆跟着错，而且没有任何提示。放开多归属后这个错误更难查 —— 同一个路径可能同时属于两个项目，靠路径根本反推不出用户意图。

所以我们把这条早已存在的关系真正用起来：

1. `ScheduledTask` 新增 `project_id: Option<i64>`，`TASK_SELECT` 选上它，序列化为 `projectId`。
2. `create_task` 接受可选 `projectPath`（渲染器本来就知道用户在哪个项目里建的任务），解析后写入 `project_id`；`update_task` 用 `COALESCE` 允许修改，便于把历史任务迁到正确项目。
3. `scheduled.run` 改为按任务的 `project_id` 解析项目路径，再用该路径的 primary 组绑定会话：
   - 有 `project_id` → 项目路径与 `groupId` **同源**，都取自任务所属项目；
   - 无 `project_id`（本次改动之前建的旧任务）→ 回退当前 workspace，`groupId` 留 `NULL`，并发出 `session.group_binding.scheduled_degraded`。
4. 绝不允许"路径取当前 workspace、绑定取任务项目"这种半对半错 —— 那只是把错误藏得更深。

这条改动让"任务跟随它所属的项目"变成数据约束，而不是"执行时恰好开着哪个项目"的运气。

### 4. 上下文解析优先看会话，回退必须确定

新增一个与 `project_group_context_for_path` 并列的入口：

```rust
pub fn project_group_context_for_session(
    &self,
    group_id: Option<&str>,
    project_path: Option<&str>,
) -> Result<Option<ProjectGroupContextRecord>>;
```

解析顺序，只有三条规则：

1. `group_id` 有值、组存在且非 legacy → 用它，**不再考虑任何其他项目**。
2. 否则用 `primary_path == project_path` 的非 legacy 组（primary 唯一，因此确定）。
3. 再否则才退回 `groups_claiming_path(path)` 的第一个匹配（今天的行为），并发出 `context.binding.unbound_fallback`，便于排查。

规则 2 是这次评审补上的关键：如果直接沿规则 3，未绑定会话的上下文仍会随置顶/排序漂移。旧数据都是按 primary 创建的，所以规则 2 对它们与今天逐位一致。

真正调用它的地方是壳层，而不是 DB 层：`project.group.context` 需要接受 `sessionId`（保留 `path` 作为兼容参数），`launch.rs:476-478` 改为传会话，host 再按上述规则解析。否则"会话绑定决定上下文"对 agent 完全无效。

三个诊断事件互不复用，命名即语义：

| 事件 | 触发条件 | 含义 |
|---|---|---|
| `context.binding.unbound_fallback` | 规则 3 命中 | 会话无绑定、也无 primary 命中，只能退到 `groups_claiming_path` 的排序结果 |
| `session.group_binding.dangling` | 规则 1 的组已不存在 | 绑定指向被移除的组，按未绑定处理并走回退 |
| `session.group_binding.scheduled_degraded` | `scheduled.run` 读不到任务的 `project_id` | 定时任务建于本次改动之前，会话绑定留 `NULL` |
| `session.group_binding.adopted` | 启动期回填绑定了 `NULL` 行 | 该会话建于其路径被认领之前；本次启动按 §3 的 primary 优先规则收敛，`count` 是本次绑定的条数。这是唯一从 `Database::open` 发出的事件 |

### 5. 工具可见范围跟着会话的项目走，而不是跟着路径猜

今天是先拿到会话的路径，再用路径反查项目：

```rust
// rpc/mod.rs:852-877（节选）
let primary = resolve_tool_workspace(state, session_id)?;      // 来自 session.project_path
let group = state.db.project_group_for_path(primary_path)?;    // Option
if let Some(root) = group.roots.iter().find(|root| lexically_inside(...)) {
    return Ok(Some(root.path.clone()));
}
```

改成"取会话绑定的项目（或规则 2 的 primary 匹配），再看绝对路径落在它的哪个根里"，规则 3 只作为最后回退。这个改动**让权限判定更严而不是更松**：今天 `B` 在项目 1 里，项目 1 的会话就能把 `B` 当 containment base；改后如果会话绑的是项目 2，`B` 仍可用（它是项目 2 的根），而项目 1 的其他根不再自动可见。ADR 0249 第 5 条的约束保持不变。

会话的默认 workspace 仍是 `session.project_path`；当绑定的组不再包含该路径（见"根移除"）时，回退到它本身，不扩大到别的根。

### 6. 共享状态保持项目私有，绝不跨项目合并

这是三个决策里最容易做错的。我们决定：**根可以被多个项目共享，但 instructions 与 memory 永远按项目隔离。**

`B` 在项目 1 和项目 2 里各有一份互不相干的记忆和指令；磁盘上那些文件是同一份，这一点无需处理。理由是不能打开"合并"这个盒子：如果两个项目共享根就合并记忆，用户在两边的行为准则会互相污染，而且合并顺序无解。

这条决定也顺手绕开一个现存实现细节：legacy 项目升级成 group 时会把各根的 memory 合并进新 group（`project_groups.rs:313-349`，注释写着 *upgrading a project never silently discards user context*）。那个合并是**一次性、由根集合推导**的；保持项目私有就不存在"同一份 legacy memory 被两条升级路径各认领一次"的问题。

### 7. 渲染器按绑定归属，而不是按路径归属

今天侧栏与 ProjectsPage 都是"会话路径命中项目任意一个根"就归入该项目：

- `sidebar-session-groups.ts:40-59`：`session.projectPath === projectPath`；
- `ProjectsPage.tsx:53-56`：`project.roots.some(root => root.path === sessionPath)`。

放开多归属后，同一个文件夹上的会话会同时出现在两个项目下。必须改成：

1. 有 `session.groupId` 时，只归入该 `groupId` 对应的项目；
2. `groupId` 为 `NULL` 时，只归入 `primaryPath === session.projectPath` 的项目（唯一）；
3. 绝不再用"命中任意 root"做归属。

同一文件夹作为根出现在多个项目行里是功能定义，不是 bug。要做的是行标题用项目名、展开后只显示各自绑定的会话。

`Edit project` 的查找也不能再用"primary 或任意 root 命中"去猜（`Sidebar.tsx:1931-1947`）；项目行已经带 `groupId`，直接用。ADR 0236 的归档恢复应改为使用绑定组的 **primary 路径**，而不是会话路径本身。

## 理由与取舍

我们考虑过五条路，逐条说明为什么不选。

**没选：用符号链接 / junction 把 B 链进第二个项目。**
最省事的绕过方式。但链接会让同一批文件在磁盘上出现两个路径，`projects.path UNIQUE` 变成两条记录，git 状态、文件监听、仓库索引各看一份，用户稍微移动一下目录就全断。而且它把"我需要一个多归属"伪装成"我需要两个副本"。问题没解决，只是藏进了文件系统。

**没选：保留唯一性，加一个"把根从项目 1 移到项目 2"的操作。**
这个方案很干净，但它回答的是另一个问题。用户说的是 `B` **同时**属于两摊事，不是"当初放错了，挪一下"。迁移只能让用户二选一，需求仍然没被满足。

**没选：上 `project_roots(group_id, path)` 关系表，替换 kv 里的项目记录。**
听起来更"正规"，但要迁移全部 group/memory/instructions 三类 kv 记录，把一次读取语义变化变成一次数据搬迁。而我们需要的查询（"谁声称拥有这个路径"）本来就是全表扫描，`list_project_groups` 今天就这么干的，加表换不来性能。ADR 0249 已经定过"先用 kv，不动 schema"，除非有真实的查询压力，否则不值得推翻。

**没选：共享根就共享记忆（把 instructions/memory 提升到路径维度）。**
这是唯一能让"两个项目行为一致"的方案，也是唯一会造成静默数据串台。用户在哪里写了一段"这个模块不要用 X 库"，会在另一个毫不相关的项目里生效。没有合并顺序、没有撤销、也没法解释给用户听。放弃。

**没选：只靠"primary 唯一 + 按 primary 反查"，不加 `sessions.group_id`。**
在今天的创建路径上，这个方案确实能得到确定结果，而且零 schema 变更。它被放弃的原因是承诺仍然绑在路径和不变量上：一旦会话在二级根上创建、未来允许改 primary、或目录被移动，上下文就会退化；而渲染器的会话归属本来就需要一个权威字段来区分"同一路径、不同项目"。显式绑定把承诺写进数据，而不是写进扫描顺序，代价只是一列可空字段。

顺带一条我们**主动接受**的代价：同一个文件夹会在侧栏的两个项目下各出现一次。这不是 bug，是这个功能的定义。我们要做的是让它看起来像有意为之（用项目名而不是文件夹名做行标题，展开后各自显示自己的会话），而不是像数据重复。

## 兼容性

**这是一次行为变更，不是纯增量。** 开门见山承认：老用户下次启动后 `sessions` 表会多一列，并且已有会话会被回填 `group_id`。除此之外没有破坏。

具体代价，逐条列清：

- **schema v22 → v23**，只 `ALTER TABLE ... ADD COLUMN`，不重建表、不改现有列。回填是幂等的（只填 `NULL`），中断后重跑安全。但它是**每次启动都跑**的收敛步骤，不是一次性迁移代价：一条当时无人认领的 `NULL` 行，会在它的路径成为某个组 primary 后的下一次启动被绑定，并留下 `session.group_binding.adopted` 计数事件。
- **回填优先按 primary 匹配**；旧数据里会话都按 primary 创建，因此规则 2 与今天逐位一致。只有"路径同时是别的组的二级根且没有 primary 归属"的异常组合才留 `NULL`。
- **任何第三方调用方（插件 SDK、本地 MCP、RACP）看到的 `project.group.*` 返回结构不变** —— 我们只**新增** `groups_claiming_path`，`project_group_for_path` 保留为 `first()` 包装（且必须包含 legacy、保持排序，否则等价性不成立）。`project.group.context` 新增可选 `sessionId`，只传 `path` 的旧调用方按规则 2/3 回退。
- **`SessionSummary` 新增可选 `groupId`**，属于增量字段；不识别它的调用方忽略即可。
- **`projects` 表完全不动**。`path UNIQUE` 保持，`projects` 继续是"路径 → 一行索引"，多归属发生在 group 层，不发生在 projects 层。ADR 0236 依赖的"project row 是 durable index"假设没有被动摇；但它的**渲染器恢复逻辑**要改为使用绑定组的 primary 路径。
- **现有唯一性数据天然满足新模型**。primary 唯一在旧数据上成立（旧模型连 root 都不许重复），所以回填和 primary 校验不会遇到歧义。
- **`detached_paths` 的老数据继续有效**：不再阻挡别的项目认领该路径；但当没有别的组认领时，它仍会抑制该路径的 legacy 投影（见设计第 2 节）。
- **错误契约变化**：`folder already belongs to a project group` 不再因普通根重复而返回；新增 primary 冲突错误。如果某个插件依赖旧文案做流程控制，它会开始成功而不是失败。我们在 `docs/spec/07-plugins/03-plugin-api.md` 的错误码表里标注"v0.16 起不再返回"，并登记新的 primary 冲突错误。
- **组不存在时的悬空绑定**：当前没有删除组的能力；若未来增加，删除组需在同一事务里清空 `sessions.group_id`。读取侧把"绑定指向不存在的组"视为未绑定，走回退并发出 `session.group_binding.dangling`。

## 实现与过渡

分六步，每步都能独立合入并保持测试绿，不做大爆炸。

**第 1 步 —— 读取语义变化与 primary 唯一（无 schema 改动）。**
新增 `groups_claiming_path` 返回 `Vec`（包含 legacy、保持排序）；`project_group_for_path` 改为 `groups_claiming_path(path)?.into_iter().next()`；删掉两处普通根的唯一性校验；在创建/编辑里加 primary 跨组唯一校验。补测：`root_can_belong_to_multiple_groups`、`detached_root_can_be_claimed_by_another_group`、`primary_root_stays_unique`、`project_group_for_path_matches_legacy_first_semantics`。此步合入后功能已经可用，但上下文仍按路径解析。

**第 2 步 —— schema v23 与回填。**
按 `migrations.rs` 现有模式加 `migrate_v22_to_v23_tx`（参照 `:363` 的 `migrate_v8_to_v9_tx`），`db.rs:10` 的 `SCHEMA_VERSION` 提到 23。回填按"primary 优先，其次唯一 claimant"实现；单测覆盖：primary 匹配、无匹配、多个二级根候选（留 `NULL`）、重复执行幂等。

**第 3 步 —— 会话绑定与定时任务归属。**
`SessionCreateOptions` 增加 `group_id`，`session.create` 校验后落库；`session.fork` 复制绑定；`session.moveProject` 支持可选 `groupId` 并原子更新；插件导入按 primary 组绑定；`scheduled_tasks` 补上 `project_id` 的完整读写（结构体字段、`TASK_SELECT`、`create_task`、`update_task`），`scheduled.run` 按任务的 `project_id` 解析 primary 组（见 3.1）；新增 `session.bindGroup`（只允许 `NULL → 组`）；`agent.prompt` 不接收也不写绑定。`SessionSummary` / `session.list` 返回 `groupId`。补测：fork 继承、moveProject 重绑/清空、bindGroup 拒绝改绑、插件入口绑定、定时任务在 workspace 切换后仍绑定原项目、旧任务回退并发出降级事件、prompt 不能改绑定。

**第 4 步 —— 上下文与 containment 切到会话绑定。**
`project.group.context` 接受 `sessionId`（兼容 `path`），`launch.rs:476-478` 传会话；`resolve_tool_workspace_for_call` 改走 `project_group_context_for_session`，规则 3 只做最后回退。此处必须新增回归测试，专盯设计里点出的漂移：**同一路径属于两个项目，把后者的 `last_opened_at` 改成更新，已绑定会话拿到的 instructions 不得改变；未绑定会话按 primary 命中，同样不得改变。**

**第 5 步 —— 渲染器。**
`SessionSummary.groupId` 接入侧栏与 ProjectsPage：按 `groupId` 归属，`NULL` 时只按 primary 路径归属；`projectPathsForNewSessions` / ADR 0236 恢复改用绑定组的 primary 路径；`Edit project` 直接用行的 `groupId`，不再按 root 猜。创建/编辑对话框：选中的文件夹若已是别的组的根，显示信息提示（"该文件夹同时在「项目 2」中"）；若会被用作 primary 且已被别的组占用，明确阻止并提示冲突项目名。行标题用项目名，展开后各自显示自己的会话。

**第 6 步 —— 文档。**
本 ADR 转 Accepted；ADR 0249 Decision 第 6 条改为"移除根只统计**本项目绑定**的会话；被移除的根仅在本项目内被抑制"；`spec/03-runtime/04-data-storage.md` 的 sessions 章节补充 `group_id`；`spec/04-ux/09-interaction-patterns.md` 的 Create/Edit project 段落改写；插件错误码表与 `CHANGELOG` 注明普通根重复不再报错。

## 待定问题与已决事项

1. **同一文件夹在两个项目下都开着会话时，关闭其中一个项目要不要动另一个？** 倾向：不动。关闭是展示层动作，与归属正交。
2. **（已定）`project.group.update` 移除一个根时的聊天检查。** 只统计 `group_id` 等于**本项目**的会话；`NULL` 会话仅当本项目是该路径的 primary 时才计入（它们会回退到这里）。其他项目的聊天不再阻塞编辑。这样既保留 ADR 0249 的"有聊天不能移除"，又不会让用户被另一个项目卡住。
3. **`groups_claiming_path` 匹配数很多时的展示。** 倾向：不设上限，但对话框只列前 3 个项目 + "等 N 个"。
4. **（已定）primary 冲突的文案与错误标识。** 稳定标识是 `PRIMARY_ROOT_CONFLICT`，通过 `data.errorCode` 下发（与 `INVALID_PARAMS` 共享 `1002` 传输槽位，`message` 保留可读文案并带冲突项目名），登记在 spec 06 §7 与 spec 08 §3.1；插件与渲染器按 `errorCode` 分支，不匹配文案。
5. **未来若增加"删除项目"能力**，需在同一事务里清空 `sessions.group_id`；当前没有删除 API，悬空绑定按未绑定处理并发出 `session.group_binding.dangling`。

## 附录：为什么这不算推翻 ADR 0249 的安全边界

ADR 0249 的 Context 里写过一句话，容易被读成"归属必须唯一"：

> PI-Desktop still has a frozen security boundary in which host-core exposes **one visible workspace to the agent at a time**.

我们核对过它约束的是**执行**：同一时刻 agent 只有一个 containment base。本提案不改变这一点 —— 每次工具调用仍然解析出唯一一个 base，只是解析依据从"路径恰好只属于一个项目"变成"会话显式绑定了哪个项目（或 primary 的唯一匹配）"。多归属影响的是元数据，不是可见工作区数量。因此这条边界完整保留。

对未绑定会话来说，规则 3 确实保留了"排序影响解析"的可能；这是兼容旧调用方的最后手段，不是设计目标。所有由我们自己创建的会话都必须显式绑定或按 primary 唯一回退，规则 3 只应对第三方/历史异常数据生效，并留下诊断事件。

## 实施记录

第 1–5 步已落地，第 6 步（本文档）随之为准。

**第 1 步 —— 读取语义与 primary 唯一。** `groups_claiming_path` 返回 `Vec` 并保留
`list_project_groups` 的排序；`project_group_for_path` 降为 `first()` 包装；两处
`already belongs to` 校验删除；`primary_root_conflict` 在创建与编辑时返回
`PRIMARY_ROOT_CONFLICT`（带冲突项目名）。测试：`root_can_belong_to_multiple_groups`、
`detached_root_can_be_claimed_by_another_group`、`primary_root_stays_unique`、
`project_group_for_path_matches_legacy_first_semantics`。

**第 2 步 —— schema v22 → v23。** `migrate_session_group_binding` 按列存在性判定，
补列、建部分索引、stamp 版本；`backfill_session_group_binding` 在 Rust 里做，按
"primary 优先、否则唯一 claimant、否则留 `NULL`"，只写 `NULL` 行。
同时补上 `match` 里缺失的 `22 => {}` —— 否则 v22 数据库会被误判为"比 23 更新"而
拒绝启动。测试：`group_binding_migration_adds_the_column_index_and_stamp`、
`v22_database_gains_group_binding_and_backfills_by_primary`、
`group_binding_backfill_leaves_ambiguous_rows_unbound`、
`group_binding_backfill_is_idempotent_and_keeps_existing_bindings`。

**第 3 步 —— 会话绑定。** `SessionSummary.group_id`、`validate_session_group_binding`、
`primary_group_for_path`、`bind_session_group`；`session.create` 接受 `groupId`，
fork 复制绑定，`move_session_project_with_binding` 重定或清空绑定，导入按 primary 绑定；
`session.bindGroup` RPC 只允许 `NULL → 组`。`scheduled_tasks.project_id` 从死列改为
真实读写，`scheduled.run` 的路径与绑定同源取自任务项目。

**第 4 步 —— 上下文与 containment。** `project_group_for_session` 与
`project_group_context_for_session` 共用同一解析顺序；`project.group.context` 接受
`sessionId`（`path` 保留兼容）；`resolve_tool_workspace_for_call` 改读会话绑定。
回归测试 `session_context_ignores_list_order_once_bound` 直接复现了漂移场景：未绑定时
路径解析返回最近项目的指令，绑定后即使另一个项目的 `last_opened_at` 变新，
指令也不得改变。另有 `unbound_session_context_falls_back_to_the_primary_group`
覆盖 primary 回退与悬空绑定。

**第 5 步 —— 渲染器。** `sessionBelongsToProjectRow` 收敛归属规则（有绑定只认
`groupId`，无绑定只认 primary 路径）；`ProjectsPage` 不再用 `roots.some`；
侧栏按 `groupId` 解析所属组的 primary 路径再找行（修掉"绑定在共享二级根的会话从
侧栏消失"），并把 `durableProjects` 补进 `useMemo` 依赖；`Edit project` 只按
primary 匹配。

**补齐的主线（本轮）。** `launch.rs` 每轮以 `sessionId` 调用 `project.group.context`；
`project_group_context_for_path` 同样走 primary 优先，纯路径调用不再受置顶顺序影响。
渲染器从项目行把 `groupId` 传给 `session.create`，且 host 在未传时按 primary 唯一
自动绑定，覆盖 composer、插件、staff 与定时任务入口。移除根只统计本项目绑定会话
（`NULL` 仅在本项目为 primary 时计入），新增
`removing_a_shared_root_ignores_another_projects_chats`。`schema.rs` 的 `sessions`
建表补 `group_id` 与部分索引，全新库不再走 ALTER 与多余备份。插件导入写入
`primary_group_for_path`，`session.moveProject` 接受可选 `groupId`，定时任务创建
传 `projectPath`。渲染器 `latestSessionInScope`、scope key、ADR 0236 归档恢复、
`selectSession` 的 workspace 对齐与 fork 导航均按绑定的 primary 解析（组 id → primary
路径有进程内缓存，返回 secondary root 的会话也会落到正确的项目行）。创建/编辑对话框
会在每个文件夹行内联显示"同时属于 X"，primary 被其他项目占用时显示归属项目并禁用
创建；读取到缺失或 legacy 的绑定时会记录 warn 后按未绑定处理。

- `launch.rs` 仍传 `path` 而非 `sessionId`。host 两种都支持，未绑定时走 primary 规则，
  结果确定，因此不阻塞；改成传会话是壳层跟进项，不是正确性缺陷。
- 创建/编辑对话框尚未显示"该文件夹同时在『项目 2』中"的信息提示。功能已不被阻断，
  提示需要把全部组传进对话框并补 8 个 locale 的文案。
- 渲染器单测在本机跑不起来（测试直接 import `.ts`，需要 Node ≥ 22.19 的原生类型剥离，
  本机只有 16/18）。当前门禁是 `tsc --noEmit`，已通过。

**实现中发现的两个既有缺陷**，一并修掉：

1. `migrate_session_lineage`（v21→v22，既有代码）有同样的"列已存在就提前返回、
   从不 stamp 版本"的形态；v23 的迁移刻意避开了它，但 v22 的实现未动。
2. `scheduled_tasks.project_id` 自建表起就是死列，`scheduled.run` 按当前 workspace
   取项目，会"自信地绑错"。第 3 步已按 §3.1 修正。

**补正（本轮）。** 两处实现与本文档的落差，一并补齐：

1. 回填的定位从"迁移步骤"改写为**每次启动的收敛步骤**（§1 第四种写入时机、§3、
   兼容性）。`Database::open` 保留每次调用 `backfill_session_group_binding`，
   但把它包进一个事务，并记录本次绑定条数（`session.group_binding.adopted`）——
   回溯绑定会静默改写 `NULL` 行，没有计数就无从排查。回归测试
   `an_ungrouped_session_is_adopted_on_the_boot_after_its_path_becomes_a_primary`
   盯住这条语义：先建无组会话，再建以该路径为 primary 的组，重启后被绑定。
2. `PRIMARY_ROOT_CONFLICT` 之前只是 `message` 前缀，`data.errorCode` 仍是
   `INVALID_PARAMS`，插件只能字符串匹配。现在由 `project_group_rpc_err` 映射成
   稳定错误码（照 `provider_rpc_err` 对 `MODEL_ALIAS_TOO_LONG` 的既有形状），
   登记在 spec 06 §7 与 spec 08 §3.1，并进 `ErrorCodes`；回归测试
   `project_group_primary_conflict_carries_a_structured_error_code`。