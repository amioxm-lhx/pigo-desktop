# go-mini

Repo Wiki P0 验收夹具（最小 Go module，2 个目录单元）。

代码检索，先做符号精确匹配；再走全文 BM25，最后做一跳依赖扩展。
会话摘要会注入到每一轮系统提示，长度不超过 4096 字节。

验收点：

- `search_knowledge("会话摘要")` 命中（CJK 切分）；
- `WorkspaceBrief` 搜 `workspace` / `brief` 命中（ASCII 子词）；
- `GetChangeImpact` 搜 `impact` 命中；
- 带标点的中文句子搜连续 4 字命中；
- 结构卡 evidence 100% 有效；
- 构建后 `git status` 不新增任何工作区文件。
