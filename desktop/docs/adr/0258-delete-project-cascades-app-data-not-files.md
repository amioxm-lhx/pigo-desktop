# ADR 0258: 删除项目会级联删除会话、任务与记忆，但绝不触碰项目文件夹

- Status: Accepted
- Date: 2026-12-06
- Related: [ADR 0257](0257-multi-project-root-membership.md)、[ADR 0249](0249-chatgpt-style-logical-project-groups.md)、
  [ADR 0234](0234-project-owned-memory-context.md)、
  [`spec/03-runtime/04-data-storage`](../spec/03-runtime/04-data-storage.md)，
  [`spec/04-ux/09-interaction-patterns`](../spec/04-ux/09-interaction-patterns.md)

## 摘要

项目（`ProjectGroupRecord`）是一个逻辑容器：它拥有会话、定时任务、项目记忆和项目指令。它**不拥有**自己指向的文件夹——文件夹里是用户的源码和对话生成的文件。因此删除项目只删除应用数据，永远不删除磁盘上的任何项目文件。

三条不变量：

1. **该删的必须一起删。** 项目下会话及其转录、消息、工具记录、审批、协作、scratch、review 缓存，项目拥有的定时任务，以及 `projectGroupMemory` / `projectGroupInstructions` 和独占根上的 `projectMemory` 必须在同一个事务里清理。
2. **不该动的一定不动。** 项目文件夹及其中所有内容（含 `.pi`、`.agents`、`.git`、生成代码/文档、项目级 MCP 配置）永不删除；其他项目在同一文件夹里的会话、转录、scratch、review 也保留。
3. **不能复活。** 删除过程中断在"行已删、文件未删"之间时，下次启动不得从残留转录重建已删会话。

## 背景：`sessions.project_id` 是 `ON DELETE SET NULL`

`projects` 行只是路径登记，`sessions.project_id` 的外键动作是 `ON DELETE SET NULL`。直接删 `projects` 行不会级联删会话，只会把会话变成无主行——正是要避免的状态。ADR 0257 要求删除项目时在同一事务里显式处理会话与 `group_id`。所以删除必须在编排层显式解析归属，而不是依赖外键。

同时，会话转录是独立 JSONL 文件，启动时 `recover_orphaned_sessions` 会从"有转录、无行"的孤儿文件重建 `sessions` 行。如果先删行、后删文件且中途崩溃，恢复逻辑会把已删会话全部带回来。

## 决策

### 归属规则

删除目标项目的会话集合：

- `sessions.group_id = 目标组.id` → 删除；
- `group_id` 为空或悬空（指向不存在的组），且 `project_path = 目标组.primary_path` → 删除；
- `group_id` 为空或悬空，`project_path` 是目标根且该根只被目标组认领 → 删除；
- `group_id` 指向其他组 → 保留（即使路径也是本组根）；
- 共享根上的未绑定歧义会话 → 保留（保守）。

定时任务按 primary 归属：任务 `project_id` 对应的路径等于目标组 `primary_path` 时删除；共享次级根上无法判定的任务保留。

### 事务顺序

1. 为每个将删会话写 `kv('sessionPurge', sessionId)` tombstone；
2. 分批删除 `sessions`（每批 ≤ 500，规避 SQLite 变量上限），外键级联清理转录索引、消息、审批、协作等；
3. 删除目标组拥有的 `scheduled_tasks`（`task_runs` 级联）；
4. 删除 `projectGroups` / `projectGroupMemory` / `projectGroupInstructions`；
5. 仅对独占根删除 `projectMemory`；
6. 删除不再被任何组认领、且没有剩余会话/任务引用的 `projects` 行；
7. 若 `kv('app','currentProjectId')` 指向被删行则清空；
8. 提交事务后才删除转录、scratch、review 文件；文件删除成功则清除 tombstone，失败则保留 tombstone 供下次启动重试。

### 运行中阻断

存在 running turn、active collaboration（queued/running）或 running `task_runs` 时，`project.group.delete` 返回 `PROJECT_HAS_RUNNING_SESSIONS`，要求用户先停止工作。否则 runtime 会继续写入已被 tombstone 拒绝的会话。

### 防复活

- `restore_orphaned_session` 与 `ensure_session_for_append` 在重建前检查 tombstone；
- `recover_orphaned_sessions` 遇到 tombstone 时重试删除文件，主转录消失后才清除 tombstone，且绝不重建会话行。

## 影响

- 新增 host RPC：`project.group.deletePreview`、`project.group.delete`；
- 新增错误码：`PROJECT_NOT_FOUND`、`PROJECT_HAS_RUNNING_SESSIONS`；
- Tauri shell 在 host 删除成功后按返回的 `sessionIds` 释放 sidecar runtime、`active_turns` 与扩展提示；
- 渲染器新增 `deleteProject` action，清理本地会话缓存、项目元数据、最近项目与导航栈，活动项目被删时回退到剩余项目或清空工作区。

## 实施记录

- host-core：`project_delete.rs`（归属解析、预览、事务、tombstone、文件清理）；
- 单元测试覆盖：归属/共享根/条件删行/任务归属/运行阻断/legacy 路径/tombstone 防复活；
- 渲染器契约测试：`test/project-delete.test.mjs`；
- E2E：`E2E-PROJECT-delete-cascades-sessions`、`E2E-PROJECT-keeps-workspace-files`、
  `E2E-PROJECT-shared-root-keeps-other-project`、`E2E-PROJECT-blocked-while-session-running`。