package agent

import (
	"context"

	"Graft/internal/llm"
	"Graft/internal/tools"
	"Graft/internal/ui"
)

const (
	defaultSystemPrompt     = "你是 Graft，一个简洁高效的本地编程助手。需要了解目录、查看或修改文件、运行命令时请主动调用工具。"
	defaultCompactThreshold = 60000 // 当单次请求 prompt_tokens 达到该阈值时自动触发 Compaction
)

// Agent 负责编排“模型推理 -> 工具调用 -> 人工确认 -> 喂回结果”的主循环
// 注意它只依赖接口（llm.Provider、ui.UI）和工具注册表，不直接碰 HTTP 或标准输入输出
type Agent struct {
	llm              llm.Provider
	tools            *tools.Registry
	ui               ui.UI
	messages         []llm.Message
	maxSteps         int
	totalUsage       llm.Usage
	lastPromptTokens int
	compactThreshold int
}

// New 创建一个新的 Agent 实例
func New(provider llm.Provider, registry *tools.Registry, u ui.UI) *Agent {
	return &Agent{
		llm:   provider,
		tools: registry,
		ui:    u,
		messages: []llm.Message{
			{Role: "system", Content: buildSystemPrompt("GRAFT.md")},
		},
		maxSteps:         10,
		compactThreshold: defaultCompactThreshold,
	}
}

// TotalUsage 返回当前会话累计的 Token 消耗
func (a *Agent) TotalUsage() llm.Usage {
	return a.totalUsage
}

// RunTurn 处理用户输入并跑完一整轮 Agent Loop，出错或取消时自动回滚本轮消息历史
func (a *Agent) RunTurn(ctx context.Context, userInput string) error {
	if a.compactThreshold > 0 && a.lastPromptTokens >= a.compactThreshold {
		a.ui.PrintInfo("[Compact] 上下文 Token 达到阈值，正在自动压缩历史...")
		if err := a.Compact(ctx); err != nil {
			a.ui.PrintError(err)
		}
	}

	prevLen := len(a.messages)
	a.messages = append(a.messages, llm.Message{Role: "user", Content: userInput})
	schemas := a.tools.Schemas()

	var turnUsage llm.Usage

	for step := 0; step < a.maxSteps; step++ {
		if ctx.Err() != nil {
			a.messages = a.messages[:prevLen]
			return ctx.Err()
		}

		a.ui.PrintAssistantPrefix()
		assistantMsg, usage, err := a.llm.ChatStream(ctx, a.messages, schemas, a.ui.PrintText)
		if err != nil {
			a.messages = a.messages[:prevLen]
			return err
		}

		addUsage(&turnUsage, usage)
		addUsage(&a.totalUsage, usage)
		if usage.PromptTokens > 0 {
			a.lastPromptTokens = usage.PromptTokens
		}

		if assistantMsg.Content != "" {
			a.ui.PrintNewline()
		}
		a.messages = append(a.messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			a.ui.PrintUsage(turnUsage, a.totalUsage)
			return nil
		}

		for _, tc := range assistantMsg.ToolCalls {
			a.ui.PrintToolCall(tc.Function.Name, tc.Function.Arguments)

			var result string
			if a.tools.NeedsConfirm(tc.Function.Name) && !a.ui.Confirm("允许执行吗？[y/N]: ") {
				result = "用户拒绝了本次操作"
			} else {
				result = a.tools.Execute(ctx, tc.Function.Name, tc.Function.Arguments)
			}

			a.messages = append(a.messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    result,
			})
		}

		if ctx.Err() != nil {
			a.messages = a.messages[:prevLen]
			return ctx.Err()
		}
	}

	a.ui.PrintInfo("\n[提示] 达到最大步数限制，已停止")
	return nil
}
