package agent

import (
	"Graft/internal/llm"
	"Graft/internal/tools"
	"Graft/internal/ui"
)

const defaultSystemPrompt = "你是 Graft，一个简洁高效的本地编程助手。需要了解目录、查看或修改文件、运行命令时请主动调用工具。"

// Agent 负责编排“模型推理 -> 工具调用 -> 人工确认 -> 喂回结果”的主循环
// 注意它只依赖接口（llm.Provider、ui.UI）和工具注册表，不直接碰 HTTP 或标准输入输出
type Agent struct {
	llm      llm.Provider
	tools    *tools.Registry
	ui       ui.UI
	messages []llm.Message
	maxSteps int
}

// New 创建一个新的 Agent 实例
func New(provider llm.Provider, registry *tools.Registry, u ui.UI) *Agent {
	return &Agent{
		llm:   provider,
		tools: registry,
		ui:    u,
		messages: []llm.Message{
			{Role: "system", Content: defaultSystemPrompt},
		},
		maxSteps: 10,
	}
}

// RunTurn 处理用户输入并跑完一整轮 Agent Loop，出错时自动回滚本轮消息历史
func (a *Agent) RunTurn(userInput string) error {
	prevLen := len(a.messages)
	a.messages = append(a.messages, llm.Message{Role: "user", Content: userInput})
	schemas := a.tools.Schemas()

	for step := 0; step < a.maxSteps; step++ {
		a.ui.PrintAssistantPrefix()
		assistantMsg, err := a.llm.ChatStream(a.messages, schemas, a.ui.PrintText)
		if err != nil {
			a.messages = a.messages[:prevLen]
			return err
		}
		if assistantMsg.Content != "" {
			a.ui.PrintNewline()
		}
		a.messages = append(a.messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			return nil
		}

		for _, tc := range assistantMsg.ToolCalls {
			a.ui.PrintToolCall(tc.Function.Name, tc.Function.Arguments)

			var result string
			if a.tools.NeedsConfirm(tc.Function.Name) && !a.ui.Confirm("允许执行吗？[y/N]: ") {
				result = "用户拒绝了本次操作"
			} else {
				result = a.tools.Execute(tc.Function.Name, tc.Function.Arguments)
			}

			a.messages = append(a.messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    result,
			})
		}
	}

	a.ui.PrintInfo("\n[提示] 达到最大步数限制，已停止")
	return nil
}
