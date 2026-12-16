# Graft

> 一个用纯 Go 打造的轻量、可观测、零重型框架的本地终端 Coding Agent。

Graft 从零手写完整 Agent Runtime，核心代码约 **3,450 行**（另含约 **1,820 行** `-race` 单元测试），仅依赖纯 Go 零 CGO 的 `modernc.org/sqlite`，不依赖任何第三方 Agent 框架或 LLM SDK，可编译为单个跨平台二进制文件开箱即用。

---

## 核心特性

- **完整工具闭环**：内置 `read_file`（支持行号与区间切片）、`write_file`、`edit_file`、`list_dir`、`glob`、`grep` 与跨平台 `run_command`（Windows `powershell` / Unix `sh -c`）。
- **纵深安全防线**：
  - `safePath` 工作区边界校验，阻断 `../` 越界读写；遍历默认跳过 `.git` / `.graft` / `node_modules`。
  - 高危写入前自动展示 Unified Diff 预览，提供 `[y/N/a]` 单次/会话内按工具自动放行。
  - 按对话轮次（Turn）分组的文件快照栈，支持 `/undo` 一键回滚整轮修改。
- **高可靠并发执行**：
  - 单步多只读工具调用自动通过 `goroutine` + `sync.WaitGroup` 并发执行并保序回填。
  - 全链路 `context.Context` + `os/signal`，`Ctrl+C` 优雅中断单轮并回滚未完成上下文而不退出程序。
  - 原生 SSE 流式解析（10MB 缓冲）+ `429/5xx` 指数退避重试，实时展示 Token 与 Prompt Cache 命中账单。
- **持久化与可观测性**：
  - SQLite（WAL 模式 + `SetMaxOpenConns(1)`）落盘会话、消息与工具调用轨迹（`.graft/graft.db`）。
  - 事务级 **软压缩（Soft Compaction）**：`/compact` 或超阈值自动压缩时仅将旧消息标为 `is_active = 0`，保留完整审计历史。
  - 支持 `--resume <session-id>` 恢复会话、`/sessions` 查看历史、`/stats` 查看工具调用频次、失败数与耗时。
- **现代扩展与上下文隔离**：
  - **纯标准库 Stdio MCP 客户端**：基于 `os/exec` + JSON-RPC 2.0 管道实现 `initialize` / `tools/list` / `tools/call`，通过 `.graft/mcp.json` 无缝挂载外部工具。
  - **渐进式 Skills**：启动仅注入 `.graft/skills/*/SKILL.md` 的名称与简介，按需调用 `load_skill` 加载全文，降低上下文开销。
  - **只读 Subagent（`explore_codebase`）**：在隔离内存上下文、只读工具白名单和独立超时保护下深度探索代码库，仅将浓缩结论回传主循环。
- **非交互自动化与 Eval 评测**：支持 `-p` / `--auto-approve` / `--max-steps`，内置 5 道隔离沙箱 Go 考题与自动化评测 Runner（`cmd/eval`）。

---

## 系统架构

```mermaid
flowchart TB
    CLI["CLI 入口 (cmd/graft)<br/>交互 REPL / -p 非交互 / --resume"] --> Agent["Agent Loop (internal/agent)<br/>推理调度 / 并发只读 / 软压缩 / Trace"]

    Agent --> LLM["OpenAI-Compatible Provider (internal/llm)<br/>SSE 流式解析 / 指数退避重试 / Cache 统计"]
    Agent --> UI["UI 抽象接口 (internal/ui)<br/>终端流式渲染 / Diff 预览 / [y/N/a] 确认"]
    Agent --> Store["SQLite Store (internal/store)<br/>sessions / messages / tool_traces"]
    Agent --> Reg["Tool Registry (internal/tools)<br/>确定性排序 / Previewer / SnapshotStore"]

    Reg --> Builtin["内置工具<br/>read_file / edit_file / write_file<br/>list_dir / glob / grep / run_command"]
    Reg --> Subagent["只读 Subagent (explore_codebase)<br/>独立内存 Agent + 只读注册表 + 独立超时"]
    Reg --> MCP["手写 Stdio MCP (internal/mcp)<br/>JSON-RPC 2.0 over stdin/stdout"]
    Reg --> Skills["渐进式 Skills (internal/skills)<br/>SKILL.md 索引 + load_skill 按需加载"]

    Eval["Eval Runner (cmd/eval)<br/>隔离临时目录 + 防篡改校验 + go test 判分"] -. "graft -p --auto-approve" .-> CLI
    Eval -. "采集 Token / Cache / ToolTrace" .-> Store
```

---

## 核心工程取舍

1. **零重型框架、零 CGO**
   不引入 LangChain / 重型 SDK，直接面向 `llm.Provider`、`tools.Tool`、`ui.UI` 三个极简接口编排；持久化采用纯 Go `modernc.org/sqlite`，保证 Windows / macOS / Linux 单二进制交叉编译无痛交付。
2. **手写轻量 Stdio MCP 协议层**
   使用 Go 标准库 200 余行实现 JSON-RPC 2.0 帧读写与超时控制，透明适配进现有 `tools.Registry`，在可控复杂度下兼容主流本地 MCP Server。
3. **Prompt Cache 确定性保障**
   严格保持 `messages[0]`（System Prompt + `GRAFT.md` + Skills 索引）在会话内不变，并在注册 MCP 工具与 Skills 时按名称确定性排序，避免 Go `map` 遍历无序导致前缀失效。在实测 Eval 中实现了 **83.7%** 的 Prompt Cache 命中率。
4. **软压缩审计（Soft Compaction）**
   上下文压缩在单个 SQLite 事务内将旧活跃消息置为 `is_active = 0` 并写入摘要消息，兼顾“恢复会话时上下文极简”与“完整审计溯源不丢失”。
5. **只读 Subagent 隔离与无循环依赖设计**
   将 `ExploreCodebaseTool` 放在 `internal/agent/subagent.go` 而非 `internal/tools`，彻底避免包循环依赖；子 Agent 仅挂载 `NewReadOnlyRegistry()`、静默 `silentUI` 且不绑定 `store`，防止探索噪声污染主对话和数据库。

---

## 自动化 Eval 评测结果

`cmd/eval` 会自动编译最新 `graft`，将 `eval/tasks/` 下的 5 道独立 Go 考题复制到隔离临时目录，记录受保护文件 SHA-256 防止篡改测试，以 `graft -p "<prompt>" --auto-approve --max-steps 15` 无人值守运行，通过 `go test`（含 `-race` 与覆盖率阈值）客观判分，并直接读取沙箱 `.graft/graft.db` 汇总量化指标。

以下为实测运行报告（Model: `deepseek-v4.1-flash`，Platform: `windows/amd64`）：

| 任务 | 类型 | 结果 | 步数 | 耗时 | Prompt / Cached Tokens | 工具成功/总数 | 备注 |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :--- |
| `01_bugfix_lru` | Bug 修复 | **PASS** | 7 | 24.6s | 17,124 / 12,288 | 6 / 8 | - |
| `02_bugfix_ratelimit` | Bug 修复 | **PASS** | 8 | 37.5s | 21,243 / 18,176 | 8 / 9 | `-race` 零竞争 |
| `03_feature_semver` | 功能实现 | **PASS** | 7 | 17.2s | 18,529 / 14,080 | 8 / 9 | - |
| `04_unittest_kvstore` | 补写单测 | **PASS** | 12 | 59.1s | 65,112 / 58,112 | 10 / 12 | 语句覆盖率 **100.0%** |
| `05_refactor_pricing` | 局部重构 | **PASS** | 7 | 17.2s | 19,912 / 16,128 | 10 / 11 | - |

- **任务通过率**：`5 / 5`（**100.0%**）
- **平均推理步数**：`8.20` 步
- **总耗时**：`155.7s`
- **Prompt Cache 命中率**：**83.7%**（`118,784 / 141,920` Prompt Tokens）
- **工具调用统计**：`42 / 49` 成功（`85.7%`，其余 7 次为修复前主动执行 `go test` 复现初始失败）

---

## 快速开始

### 1. 环境准备

需要 Go 1.26+（由 `go.mod` 与 `modernc.org/sqlite v1.64.0` 要求），可复制 `.env.example` 为 `.env`（或直接导出环境变量，外部环境变量优先级高于 `.env`）：

```env
GRAFT_API_KEY=your_api_key
GRAFT_BASE_URL=https://api.openai.com/v1
GRAFT_MODEL=your_model_name
```

### 2. 编译与运行

```bash
# 编译
go build -o graft ./cmd/graft

# 交互模式
./graft

# 恢复历史会话
./graft --resume <session-id>

# 非交互单次执行（适合脚本与 CI 沙箱）
./graft -p "检查当前目录所有 Go 文件并运行测试" --auto-approve --max-steps 15
```

### 3. 交互模式内置指令

| 指令 | 说明 |
| :--- | :--- |
| `/undo` | 回滚最近一轮 Agent 对本地文件的全部修改 |
| `/compact` | 手动触发上下文软压缩（保留数据库审计记录） |
| `/sessions` | 查看最近历史会话及 Token 消耗 |
| `/stats` | 查看当前会话与全局历史的工具调用次数、失败数及平均耗时 |
| `/usage` | 查看当前会话累计 Token 与 Prompt Cache 命中统计 |
| `exit` / `quit` | 退出程序 |

### 4. 配置项目指令、MCP 与 Skills（可选）

- **项目级约定**：在工作区根目录放置 `GRAFT.md`，启动时自动注入 System Prompt。
- **外部 MCP 工具**：创建 `.graft/mcp.json`：
  ```json
  {
    "mcpServers": {
      "demo": {
        "command": "npx",
        "args": ["-y", "@modelcontextprotocol/server-everything"]
      }
    }
  }
  ```
- **自定义 Skills**：在 `.graft/skills/<skill-name>/SKILL.md` 中使用 YAML Frontmatter 定义 `name` 与 `description`，Graft 会自动索引并在需要时通过 `load_skill` 按需加载。

### 5. 运行单元测试与 Eval

```bash
# 运行全量单元测试（含竞态检测）
go vet ./...
go test -race -v ./...

# 运行 5 题自动化 Eval 评测（也可通过 --filter 跑单题、--output 保存报告）
go run ./cmd/eval --max-steps 15 --timeout 180s
```

---

## 目录结构

```text
Graft/
├── cmd/
│   ├── graft/           # CLI 主入口、REPL 与非交互模式
│   └── eval/            # 自动化 Eval 评测 Runner 及离线单测
├── eval/
│   └── tasks/           # 5 道独立 Go 评测考题（Bug 修复 / 功能 / 补单测 / 重构）
├── internal/
│   ├── agent/           # Agent Loop、上下文软压缩、只读 Subagent
│   ├── env/             # .env 加载工具（外部环境变量优先）
│   ├── llm/             # OpenAI 兼容流式客户端、SSE 解析与指数退避重试
│   ├── mcp/             # 纯标准库 Stdio MCP 客户端与 Registry 适配器
│   ├── skills/          # SKILL.md 扫描器与 load_skill 渐进式加载工具
│   ├── store/           # 纯 Go SQLite 持久化（会话 / 消息 / ToolTrace）
│   ├── tools/           # 内置工具集、safePath、Diff 预览与文件快照栈
│   └── ui/              # 终端交互抽象接口与控制台实现
└── README.md
```
