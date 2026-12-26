# pigo-desktop Makefile 语法学习指南

本文以仓库根目录的 [`Makefile`](../Makefile) 为例，说明这份 Makefile 的结构、涉及的核心语法，以及它如何完成版本包构建。

## 目录

- [1. 整体结构](#1-整体结构)
- [2. 变量赋值](#2-变量赋值)
- [3. 条件判断](#3-条件判断)
- [4. 规则与目标](#4-规则与目标)
- [5. Recipe 配方与 Tab](#5-recipe-配方与-tab)
- [6. 平台条件定义目标](#6-平台条件定义目标)
- [7. 函数与特殊写法](#7-函数与特殊写法)
- [8. 产物扫描与清理](#8-产物扫描与清理)
- [9. 执行流程示例](#9-执行流程示例)
- [10. 常用调试命令](#10-常用调试命令)
- [11. 语法速查表](#11-语法速查表)
- [12. 常见坑与记忆点](#12-常见坑与记忆点)

---

## 1. 整体结构

Make 读取 Makefile 分为两个阶段：

1. **解析阶段**：读取变量、条件判断 `ifeq`、规则和依赖关系。
2. **执行阶段**：确定要构建哪些目标，再逐行执行对应配方（Recipe）。

因此，这份 Makefile 可以按以下顺序理解：

```text
变量定义  ->  平台探测条件  ->  目标规则  ->  Recipe 命令
```

整体分为：

- 变量与版本号读取
- 当前宿主平台探测
- `.PHONY` 与默认目标
- 打包目标：`package`、`package-mac`、`package-win`
- 开发与检查目标：`build*`、`typecheck`、`lint`、`test`、`check`
- 产物与清理：`artifacts`、`clean`、`distclean`

---

## 2. 变量赋值

```makefile
DESKTOP_DIR := desktop
BUNDLE_DIR := $(DESKTOP_DIR)/target/release/bundle
VERSION := $(shell node -p "require('./$(DESKTOP_DIR)/package.json').version")
```

要点：

- `变量名 := 值`：简单展开，**定义时立即计算**。
- `$(变量名)`：引用变量的值。
- `$(shell ...)`：在解析阶段执行一段 shell 命令，并把标准输出作为值。
- 例如 `$(DESKTOP_DIR)` 先展开成 `desktop`，最终得到 `desktop/target/release/bundle`。

常见赋值运算符：

| 写法 | 含义 |
|---|---|
| `A := value` | 立即展开，定义时求值 |
| `A = value` | 延迟展开，使用时求值 |
| `A ?= value` | 仅当 A 未定义时赋值 |
| `A += value` | 追加值 |
| `A != command` | 把 shell 命令输出赋给变量 |

这份 Makefile 主要使用 `:=`，因为路径和版本号应当只计算一次。

---

## 3. 条件判断

```makefile
ifeq ($(OS),Windows_NT)
HOST_PLATFORM := windows
else
UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)
ifeq ($(UNAME_S),Darwin)
HOST_PLATFORM := macos
else ifeq ($(UNAME_S),Linux)
HOST_PLATFORM := linux
else
HOST_PLATFORM := $(UNAME_S)
endif
endif
```

语法：

- `ifeq (a,b)`：如果 a 和 b 相等，进入该分支。
- `else ifeq (a,b)`：否则再判断另一个条件。
- `else`：以上条件都不成立时的分支。
- `endif`：结束条件块。

这些判断都发生在**解析阶段**。Make 在真正执行任何命令之前，就已经决定哪些变量被赋值、哪些目标规则存在。

平台探测逻辑：

- Windows 环境变量 `OS` 默认是 `Windows_NT`，因此得到 `HOST_PLATFORM := windows`。
- macOS 的 `uname -s` 输出 `Darwin`，因此得到 `macos`。
- Linux 的 `uname -s` 输出 `Linux`，因此得到 `linux`。
- 其他系统保留 `uname` 的结果。

`2>/dev/null || echo unknown` 是 shell 兜底：如果 `uname` 执行失败或不存在，就输出 `unknown`，避免 Make 报错。

---

## 4. 规则与目标

规则的基本格式：

```makefile
目标: 依赖
	命令1
	命令2
```

例如：

```makefile
build-host:
	cd desktop && pnpm build:host
```

- `build-host` 是目标名。
- 冒号后面没有依赖目标。
- 下一行以 Tab 开头的命令，就是执行该目标时要运行的配方。

带依赖的例子：

```makefile
check: typecheck lint test
```

执行 `make check` 时，Make 会先执行 `typecheck`、`lint`、`test` 三个目标，再执行 `check` 自己的配方（这里没有额外配方）。

默认情况下，依赖按从左到右的顺序执行；如果使用 `make -j`，无依赖关系的目标可能并行执行。

### `.DEFAULT_GOAL`

```makefile
.DEFAULT_GOAL := help
```

设置默认目标为 `help`，因此直接运行 `make` 等价于 `make help`。

### `.PHONY`

```makefile
.PHONY: help version deps dev build build-js build-host build-agent \
	package package-mac package-win artifacts clean distclean \
	typecheck lint test test-js test-host check check-release
```

`.PHONY` 用于声明“伪目标”——这些目标不对应真实文件。

为什么需要 `.PHONY`？如果目录里恰好存在一个名为 `package` 的文件，没有声明 `.PHONY` 时，Make 会认为 `package` 目标已经存在，从而拒绝执行对应配方。声明 `.PHONY` 后，Make 总是执行该目标的配方。

---

## 5. Recipe 配方与 Tab

```makefile
help:
	@echo 'pigo-desktop $(VERSION) ($(HOST_PLATFORM) host)'
	@echo 'Usage: make <target>'
```

两个关键规则：

1. **配方行必须以 Tab 开头**，不能用空格。这是 Makefile 最容易踩的坑。
2. 行首的 `@` 表示执行时不要把这行命令本身打印出来，只显示命令输出。

例如没有 `@` 时，终端通常会显示：

```text
echo 0.16.0
0.16.0
```

有 `@` 就只输出：

```text
0.16.0
```

### 每行配方都是独立 shell

```makefile
build:
	cd desktop && pnpm build:host && pnpm build:agent && pnpm build:js
```

Make 的**每一行配方都会启动一个独立 shell**。如果写成：

```makefile
cd desktop
pnpm build:host
```

第一行 `cd desktop` 只改变了第一个临时 shell 的工作目录，第二行仍然从原目录执行，结果会找不到 `package.json`。

因此需要：

- 写在同一行并用 `&&` 连接；
- 或者写成一行 `cd desktop && pnpm ...`；
- 或者使用 Make 的 `-C` 参数切换目录。

此外，shell 命令只要返回非 0 退出码，Make 就会停止执行后续步骤，所以 `&&` 也可以保证“前一步成功才继续”。

---

## 6. 平台条件定义目标

```makefile
package:
ifeq ($(HOST_PLATFORM),macos)
	@$(MAKE) --no-print-directory package-mac
else ifeq ($(HOST_PLATFORM),windows)
	@$(MAKE) --no-print-directory package-win
else
	@echo "error: no packaging lane for host platform '$(HOST_PLATFORM)'..."
	@exit 1
endif
```

这段展示了三个知识点。

### 6.1 在规则内部使用条件

Make 解析到 `package:` 时，只保留当前平台对应的那一行配方：

- macOS 上 `package` 的配方是调用 `package-mac`。
- Windows 上 `package` 的配方是调用 `package-win`。
- 其他平台打印错误并退出。

### 6.2 递归调用 Make：`$(MAKE)`

```makefile
@$(MAKE) --no-print-directory package-mac
```

- `MAKE` 变量保存当前使用的 `make` 可执行文件路径。
- 这里相当于执行 `make package-mac`。
- 使用 `$(MAKE)` 而不是直接写 `make`，可以继承 Make 的运行环境（例如 `-j` 并行参数等）。
- `--no-print-directory` 用来隐藏 `Entering directory ...` 这类目录提示，让日志更干净。

### 6.3 同一个目标在两个条件分支中定义

```makefile
ifeq ($(HOST_PLATFORM),macos)
package-mac:
	cd desktop && pnpm package:mac
else
package-mac:
	@echo "error: package-mac must run on macOS (host is $(HOST_PLATFORM))"
	@exit 1
endif
```

解析阶段只会采用其中一个定义：

- macOS 上运行 `make package-mac` 会真正打包。
- 在 Linux 上运行 `make package-mac` 会给出明确错误，而不是尝试运行 macOS 脚本。

这种“平台不支持时主动报错”的写法，比静默失败更容易排查。

---

## 7. 函数与特殊写法

### `$(shell ...)`

```makefile
UNAME_S := $(shell uname -s 2>/dev/null || echo unknown)
```

Make 在解析阶段执行 `uname -s`，把结果赋给 `UNAME_S`。

### `$(MAKE)`

```makefile
@$(MAKE) --no-print-directory artifacts
```

打包完成后，递归调用 `make artifacts` 来列出生成的产物。

### `$$`

```makefile
else if(/\.(dmg|exe|msi|zip|appimage|deb|rpm)$$/i.test(e.name))
```

在 Makefile 里，`$` 是 Make 用来展开变量的。如果想把一个真正的 `$` 传给 shell 或 Node，需要写成 `$$`。

这里最终传给 Node 的正则结尾是 `$`，表示匹配字符串结尾。

### `@`

```makefile
@node -e "..."
```

表示隐藏命令本身，只显示执行结果。

---

## 8. 产物扫描与清理

```makefile
artifacts:
	@node -e "const fs=require('fs'),path=require('path'); ..."
```

这里特意用 `node` 而不是 `find` 或 `ls`，是为了跨平台：

- macOS/Linux 的 shell 命令与 Windows cmd 差异很大。
- Node 在项目里本来就是必需的，用它遍历目录、过滤扩展名，在三种系统上行为一致。

清理目标：

```makefile
clean:
	@node -e "const fs=require('fs'); for(const p of [...]) fs.rmSync(p,{recursive:true,force:true});"

distclean: clean
	cd desktop && pnpm clean
```

- `clean` 删除打包产物。
- `distclean: clean` 表示 `distclean` 依赖 `clean`，会先执行 `clean`，再执行自己的 `pnpm clean`。

---

## 9. 执行流程示例

执行：

```bash
make package
```

流程如下：

1. Make 解析变量和 `ifeq`，确定当前平台（例如 macOS）。
2. 默认目标是 `help`，但命令行指定了 `package`，所以执行 `package`。
3. `package` 在 macOS 分支调用 `make package-mac`。
4. `package-mac` 执行：
   ```bash
   cd desktop && pnpm package:mac
   ```
5. 打包成功后调用 `make artifacts`。
6. `artifacts` 用 Node 遍历 `desktop/target/release/bundle`，打印 `.dmg`、`.exe` 等产物路径。

---

## 10. 常用调试命令

```bash
make help          # 查看帮助
make -n package    # 只打印将要执行的命令，不真正执行（dry-run）
make version       # 执行 version 目标
make -p            # 打印 Make 内部的变量和规则数据库
make -B package    # 强制重新执行目标，忽略文件时间戳
```

对于学习 Makefile，最有价值的是 `make -n`：它能让开发者在真正执行前看到 Make 展开后的命令，帮助理解变量和条件是如何生效的。

---

## 11. 语法速查表

| 语法 | 作用 | 示例 |
|---|---|---|
| `#` | 注释 | `# 打包入口` |
| `:=` | 立即展开赋值 | `VERSION := 0.16.0` |
| `=` | 延迟展开赋值 | `A = $(B)` |
| `?=` | 未定义时才赋值 | `A ?= default` |
| `$(VAR)` | 引用变量 | `$(DESKTOP_DIR)` |
| `$(shell cmd)` | 执行 shell 并取输出 | `$(shell uname -s)` |
| `ifeq / else / endif` | 解析期条件 | `ifeq ($(OS),Windows_NT)` |
| `target:` | 定义目标 | `build:` |
| `target: deps` | 定义目标和依赖 | `check: typecheck lint test` |
| Tab + command | 目标配方（行首必须是 Tab） | `cd desktop && pnpm ...` 前加 Tab |
| `@command` | 隐藏命令回显 | `@echo done` |
| `$(MAKE)` | 递归调用 Make | `$(MAKE) package-mac` |
| `$$` | 在 Makefile 源码中写两个美元符号，传给 shell/Node 后变成一个 `$` | 正则结尾匹配 `$$` |
| `.PHONY` | 声明伪目标 | `.PHONY: clean test` |
| `.DEFAULT_GOAL` | 设置默认目标 | `.DEFAULT_GOAL := help` |

---

## 12. 常见坑与记忆点

1. **配方行必须以 Tab 开头**，不能用空格。
2. **每行配方都是独立 shell**，所以 `cd` 要么写在同一行，要么用 `-C`。
3. **`$` 是 Make 的变量语法**，要给 shell/Node 传 `$` 必须写 `$$`。
4. **`ifeq` 是解析期判断**，不是运行期判断。
5. **`目标: 依赖` 描述“做什么、先做什么”**。
6. **`.PHONY` 防止目标名与同名文件冲突**。
7. **`@` 隐藏命令回显，`$(MAKE)` 递归调用 Make**。
8. **平台不匹配时主动报错**，比静默失败更容易定位问题。
9. **跨平台命令优先使用项目已有运行时**（例如 Node），减少 shell 差异。
