# 《pigo-desktop 架构与实现：从命令行 Agent 到桌面工作台》

本目录存放**对外发布**的架构读物《pigo-desktop 架构与实现》的书稿源文件与 PDF 构建管线。

这本书站在**全景**视角：把 pigo 这个"一个仓库、两种形态"的项目当作一个完整产品来厘清——它是什么、由哪些进程构成、各部分如何协作、能力如何扩展、如何构建交付，以及模型怎样通过认知索引理解代码。它面向想读懂、评估或二次开发 pigo-desktop 的读者，而不是想照着重写一个 Agent 的读者。

书稿的事实来源以仓库根新增的 **AOCI 认知索引**（`aoci.txt` / `aoci.meta.txt` / `aoci.code.txt`，1891 条代码对象）为准绳，逐条对照源码核对；凡索引标注的约束、关系与不变量，均在正文中如实呈现。

## 目录结构

```
book-pigo-desktop/
├── README.md           # 本文件：书稿说明、构建管线与依赖
├── outline.md          # 全书大纲（11 章 + 引言 + 导读 + 附录 + 后记）
├── build_pdf.sh        # 一键构建（pandoc + 三个 Lua 过滤器 + xelatex/tectonic）
├── preamble.tex        # ElegantBook cyan 主题定制 + 中文字体回退
├── cover.tex           # 封面
├── crossref.lua        # 图表编号与交叉引用链接
├── experiment_box.lua  # 「实验 N-M」带框盒子
├── svg2pdf.lua         # SVG 图引用改写为预转 PDF
├── reference.bib       # 空参考文献库（ElegantBook 硬依赖）
├── images/             # 图资源（含 .svg 源与 .png）
├── introduction.md     # 引言：一个仓库，两种形态
├── reading-guide.md    # 导读：全书地图与一条命令的两种走法
├── chapter1.md … chapter11.md
├── appendix.md         # 附录：速查表与名词解释
└── afterword.md        # 后记：设计取舍与延伸
```

源文件进、产物出：生成的 `*.pdf` 与 `images/*.pdf` 不纳入版本管理（见根目录 `.gitignore`）。

## 依赖

| 依赖 | 说明 | 安装 |
| --- | --- | --- |
| pandoc | Markdown → LaTeX（本书用 3.10 验证） | `brew install pandoc` / `apt-get install pandoc` |
| xelatex 或 tectonic | PDF 引擎；优先 tectonic（自带 TeX bundle），否则用可用 xelatex | TeX Live / `brew install tectonic` |
| ElegantBook | 文档类 `elegantbook.cls` | 随 TeX Live 或 tectonic） |
| rsvg-convert | librsvg，把 SVG 预转为 PDF 后嵌入 | `brew install librsvg` / `apt-get install librsvg2-bin` |
| biber | tectonic 路径下需要外部 biber | `brew install biber` / `apt-get install biber` |
| 中文字体 | macOS：Songti SC / Heiti SC；Linux：Noto Serif/Sans CJK SC | 系统自带或 `fonts-noto-cjk` |

`build_pdf.sh` 会逐个 smoke-test 候选引擎，自动跳过损坏的 xelatex；缺依赖时给出明确提示。

## 构建

```bash
bash book-pigo-desktop/build_pdf.sh
```

产物为 `book-pigo-desktop/pigo-desktop架构与实现.pdf`。脚本按固定顺序收集存在的章节，缺文件自动跳过，因此书稿可增量构建。

若本机缺少 pandoc / TeX 工具链，可改用 Chrome headless 方案：把章节合并为带中文排版 CSS 的单个 HTML（图片转 `figure`、标题注入锚点），再用 Chrome 打印为 A4 PDF（页眉书名 + 页脚页码），无需 LaTeX。

## 写作约定

- **章节编号**：由文档类与 pandoc `--number-sections` 自动生成，正文标题不手写编号。
- **图表编号**：图标题写作「图N-M」，`crossref.lua` 自动建锚点；正文中「图N-M」「第N章」转成可点击链接。
- **图资源**：`images/` 中图片编号沿用原书（如 `fig1-1.svg`），与本章图号不必一一对应。
- **实验盒子**：以「实验 N-M」开头或 `::: experiment` 围栏的内容渲染为带框盒子。
- **事实纪律**：涉及路径、常量、契约、进程、命令的陈述，均以 `aoci.code.txt` 与源码为准；不确定的细节宁可写成"器件的意图"而不编造数字。

## 全书大纲

见 [`outline.md`](./outline.md)。
