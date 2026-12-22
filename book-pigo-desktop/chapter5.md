# Provider 与模型系统

> **主线坐标｜第 ④–⑤ 站**：导读里"让 Provider 流式回复"这一棒，就在本章兑现。循环只知道 `cfg.Stream` 这个函数值，把它变成真实 HTTP + SSE 流量的，是 Provider 层。

Agent 的"大脑"是大模型，但"接哪个大脑、怎么接、用什么身份接"，是一整套工程。pigo 的 Provider 层把这些复杂性收进一个统一接口之下，让循环完全不必关心对面是谁。

![图5-1 两套有状态解码器](images/fig4-2.png){#fig:5-1 width=100%}

## 统一接口之下的多协议

`internal/provider` 定义了统一的 Provider 接口，背后却藏着多种完全不同的线上协议：

- **OpenAI 兼容 / Chat Completions**：最常见的一族，多数网关都兼容。
- **Anthropic Messages**：Anthropic 自有协议，事件序列与 OpenAI 截然不同。
- **Responses API**：OpenAI 较新的 `/responses` 端点，用 `response` 对象承载多轮、工具调用与推理摘要，标识为 `ProtocolOpenAIResponses`（值 `"openai/resp_api"`），必须显式 `--base-url`。

统一接口的本事，不是把差异消灭，而是**把差异关进尽量小的角落**。Provider 层用两套有状态解码器，把 OpenAI 与 Anthropic 各自流式的事件序列，累积成同一套内部 `AssistantMessageEvent` 增量。循环拿到的是统一增量，不必知道这一帧来自哪种协议。

### 双失败模型

流式传输有一个容易被忽略的坑：失败可能发生在两个不同阶段。

- **构建期错误**：请求根本没发出去（密钥缺失、端点非法），这是同步返回的 error。
- **流内错误**：请求已发出、流已开始，中途冒出 `StreamErrorEvent`。

Provider 层为这两条路径分别建模，这就是"双失败模型"。它解释了为什么第 4 章说循环"几乎从不返回 error"——因为大多数失败在 Provider 层就被折叠成流内事件，走的是消息通道而非错误通道。

![图5-2 统一 Provider 架构全貌](images/fig4-7.svg){#fig:5-2 width=100%}

## 注册表、预设与模型目录

pigo 内置近 40 个 Provider：OpenRouter（默认）、Ollama、NVIDIA NIM、Anthropic、OpenAI、Azure、Bedrock、Vertex、Novita、DeepSeek、智谱、小米 MiMo 等。裸 Provider 名可取默认模型，模型名前缀可推断线路，`--protocol` 可强制指定。

桌面侧的 `providers/catalog.rs` 是 **models.dev 目录**：它读取随发布打包的 JSON 快照（**无网络 I/O**），并提供显式的进程内刷新。查找顺序是：精确 `vendorKey` → 归一化 API URL → 唯一 vendor 前缀模型 id，落空则由调用方回退通用默认值。刷新从不写回随包资源——这条纪律保证了发布包的可复现性。

模型目录把上下文窗口、输出上限、思考档位等元数据挂到用户自有 provider 上。循环第 7 章的压缩阈值、第 4 章的思考等级切换，都依赖这里的元数据。

## 凭证：引用而非明文

密钥管理是 Provider 层的另一条主线，核心原则是**配置里只写引用，真实 key 独立存放**。

- CLI 侧：`config.toml` 里写 `credential = "<name>"`，真实 key 存于 `~/.pigo/.credentials.yaml`。子进程环境会自动清洗 `*_API_KEY` / `*_TOKEN` / `*_SECRET` / `PIGO_*`，防止密钥泄给第三方 MCP 服务器。
- 桌面侧：`main.rs` 里 OAuth 每登录是一个独立 provider 行加一条**加密凭证**；浏览器回调、设备码、选择、粘贴码统一走一个事件流；令牌只在进程内保存与刷新。

认知索引特别标注了 sidecar 的一条铁律：**OAuth 取短期令牌绑定 `(sessionId, providerId)`，永不返回 refresh token**。这与全局不变量"副作用过闸"同源——凭证是最高敏感度的副作用面，必须把暴露面压到最小。

### 每请求解析，而非启动时取一次

长会话里，令牌会过期。桌面端的处理是：sidecar 每请求经 `GetAPIKey` → `provider.resolveAuth`，壳侧 `fresh_credential` 在距到期 60 秒内先刷新。这样长会话不会复用启动时的旧令牌。401 在两端都是终止性错误——撤销授权只能靠重新登录，重发请求救不回来。这个决定写在 decisions-log 里，属于"核实后不改代码、只作规格声明"的一类。

## 从 Provider 到工具

现在，循环拿到了模型回复：要么是一段文本，要么是一个工具调用。文本直接渲染；工具调用则要进入另一套系统——工具执行器，它负责校验参数、过信任闸门、遵守预算，并把结果回填。这是第 6 章的主题。
