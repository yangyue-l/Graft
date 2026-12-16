package agent

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/yangyue-l/Graft/internal/llm"
)

const (
	maxProjectDocRunes = 16000
	compactPrompt      = `请将以上历史对话压缩成一份简洁、准确的工作摘要，用于后续继续完成任务。
要求保留：
1. 用户的核心目标与约束条件；
2. 已经读取或修改过的关键文件路径及改动结论；
3. 当前进度、已发现的问题与下一步待办事项。
请直接输出摘要内容，不要寒暄。`
)

// buildSystemPrompt 构造稳定的 System Prompt。
// 为了命中模型服务端的 Prefix / Context Caching，messages[0] 在整个会话期间必须保持字节级不变，
// 切勿把时间、动态统计或易变内容放进 System Prompt。
func buildSystemPrompt(projectDocPath string) string {
	data, err := os.ReadFile(projectDocPath)
	if err != nil {
		return defaultSystemPrompt
	}
	doc := strings.TrimSpace(string(data))
	if doc == "" {
		return defaultSystemPrompt
	}
	runes := []rune(doc)
	if len(runes) > maxProjectDocRunes {
		doc = string(runes[:maxProjectDocRunes]) + "\n\n[提示: GRAFT.md 内容过长，已自动截断]"
	}
	return defaultSystemPrompt + "\n\n## 项目规范 (GRAFT.md)\n" + doc
}

// AppendSystemPrompt 在会话开始前向 System Prompt 追加静态段落（如可用技能摘要）。
// 调用方应仅在启动装配阶段调用一次，确保整个会话期间 messages[0] 保持字节级稳定以命中 Prompt Cache。
func (a *Agent) AppendSystemPrompt(section string) {
	section = strings.TrimSpace(section)
	if section == "" || len(a.messages) == 0 {
		return
	}
	a.messages[0].Content += "\n\n" + section
}

// addUsage 将单次调用的 Token 消耗与缓存命中数累加到目标 Usage 中
func addUsage(dst *llm.Usage, src llm.Usage) {
	dst.PromptTokens += src.PromptTokens
	dst.CompletionTokens += src.CompletionTokens
	dst.TotalTokens += src.TotalTokens
	dst.PromptCacheHitTokens += src.CachedTokens()
}

// Compact 将除 System Prompt 之外的历史对话压缩为一条摘要消息，释放上下文空间
func (a *Agent) Compact(ctx context.Context) error {
	if len(a.messages) <= 2 {
		a.ui.PrintInfo("[Compact] 当前历史较短，无需压缩")
		return nil
	}

	var sb strings.Builder
	for _, m := range a.messages[1:] {
		if m.Content != "" {
			sb.WriteString(fmt.Sprintf("[%s]: %s\n", m.Role, m.Content))
		}
		for _, tc := range m.ToolCalls {
			sb.WriteString(fmt.Sprintf("[assistant 调用工具]: %s(%s)\n", tc.Function.Name, tc.Function.Arguments))
		}
	}

	compactMsgs := []llm.Message{
		{Role: "user", Content: sb.String() + "\n---\n" + compactPrompt},
	}
	summaryMsg, usage, err := a.llm.ChatStream(ctx, compactMsgs, nil, nil)
	if err != nil {
		return fmt.Errorf("压缩历史对话失败: %w", err)
	}

	addUsage(&a.totalUsage, usage)
	a.persistUsage(usage)
	before := len(a.messages)
	a.messages = []llm.Message{
		a.messages[0],
		{Role: "user", Content: "[历史对话摘要]\n" + summaryMsg.Content},
	}
	a.lastPromptTokens = 0

	if a.store != nil && a.sessionID != "" {
		if err := a.store.ReplaceActiveMessages(a.sessionID, a.messages); err != nil {
			a.ui.PrintError(fmt.Errorf("同步软压缩历史失败: %w", err))
		}
	}

	a.ui.PrintInfo(fmt.Sprintf("[Compact] 已将 %d 条历史消息压缩为摘要（当前 %d 条）", before, len(a.messages)))
	return nil
}
