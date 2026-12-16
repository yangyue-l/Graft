package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/tools"
	"github.com/yangyue-l/Graft/internal/ui"
)

const (
	subagentDefaultMaxSteps = 6
	subagentDefaultTimeout  = 60 * time.Second
	subagentSystemPrompt    = `你是 Graft 的只读代码探索助手（Subagent）。
你的职责是在不修改任何文件的前提下，高效使用只读工具（list_dir、glob、grep、read_file）调研代码库，回答主 Agent 提出的探索问题。
要求：
1. 只读不写，优先使用 glob/grep 定位，再用 read_file 按行范围精准阅读；
2. 探索完成后，直接输出一份简洁、准确的结论，注明关键文件路径、符号名与行号，避免粘贴大段原始源码。`
)

// silentUI 是供 Subagent 使用的静默 UI 实现，不产生任何终端输出并拒绝所有人工确认请求。
type silentUI struct{}

func (silentUI) ReadInput() (string, bool)       { return "", false }
func (silentUI) PrintAssistantPrefix()           {}
func (silentUI) PrintText(string)                {}
func (silentUI) PrintNewline()                   {}
func (silentUI) PrintToolCall(string, string)    {}
func (silentUI) Confirm(string) ui.ConfirmResult { return ui.ConfirmDeny }
func (silentUI) PrintInfo(string)                {}
func (silentUI) PrintError(error)                {}
func (silentUI) PrintUsage(llm.Usage, llm.Usage) {}

// ExploreCodebaseTool 封装一个上下文隔离的只读 Subagent，供主 Agent 委派大范围代码库探索任务。
type ExploreCodebaseTool struct {
	provider llm.Provider
	maxSteps int
	timeout  time.Duration
}

var _ tools.Tool = (*ExploreCodebaseTool)(nil)

// NewExploreCodebaseTool 创建一个默认配置的只读代码探索 Subagent 工具。
func NewExploreCodebaseTool(provider llm.Provider) *ExploreCodebaseTool {
	return &ExploreCodebaseTool{
		provider: provider,
		maxSteps: subagentDefaultMaxSteps,
		timeout:  subagentDefaultTimeout,
	}
}

func (t *ExploreCodebaseTool) Name() string {
	return "explore_codebase"
}

func (t *ExploreCodebaseTool) NeedsConfirm() bool {
	return false
}

func (t *ExploreCodebaseTool) Description() string {
	return "启动一个只读、上下文隔离的子 Agent 来探索代码库并只返回浓缩结论。当需要跨多个文件调研架构、查找实现细节或避免大范围读文件污染当前上下文时优先使用。"
}

func (t *ExploreCodebaseTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"question": map[string]any{
				"type":        "string",
				"description": "需要子 Agent 调研的具体问题，描述越清晰探索越精准。",
			},
			"focus_path": map[string]any{
				"type":        "string",
				"description": "可选，建议子 Agent 优先关注的目录或文件路径，例如 internal/agent。",
			},
		},
		"required": []string{"question"},
	}
}

// newReadOnlyAgent 构造一个独立的只读 Subagent 实例（纯内存运行、静默 UI、仅含只读工具）。
func (t *ExploreCodebaseTool) newReadOnlyAgent() *Agent {
	maxSteps := t.maxSteps
	if maxSteps <= 0 {
		maxSteps = subagentDefaultMaxSteps
	}
	return &Agent{
		llm:              t.provider,
		tools:            tools.NewReadOnlyRegistry(),
		ui:               silentUI{},
		messages:         []llm.Message{{Role: "system", Content: subagentSystemPrompt}},
		maxSteps:         maxSteps,
		compactThreshold: 0,
		autoApprove:      make(map[string]bool),
	}
}

// lastAssistantContent 从消息历史中倒序提取最后一条非空的 assistant 文本内容。
func lastAssistantContent(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Content) != "" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}

// Execute 运行一次隔离的只读 Subagent 探索任务，并仅返回最终结论给主 Agent。
func (t *ExploreCodebaseTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Question  string `json:"question"`
		FocusPath string `json:"focus_path"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("错误: 参数解析失败: %w", err)
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return "", errors.New("错误: question 不能为空")
	}

	timeout := t.timeout
	if timeout <= 0 {
		timeout = subagentDefaultTimeout
	}
	subCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	prompt := question
	if focusPath := strings.TrimSpace(args.FocusPath); focusPath != "" {
		prompt += "\n请优先关注路径: " + focusPath
	}

	sub := t.newReadOnlyAgent()
	runErr := sub.RunTurn(subCtx, prompt)
	if runErr != nil && !errors.Is(runErr, ErrMaxStepsReached) {
		if errors.Is(runErr, context.DeadlineExceeded) {
			return "", fmt.Errorf("错误: 子 Agent 探索超时（超过 %s）", timeout)
		}
		if errors.Is(runErr, context.Canceled) {
			return "", errors.New("错误: 子 Agent 探索已取消")
		}
		return "", fmt.Errorf("错误: 子 Agent 执行失败: %w", runErr)
	}

	result := lastAssistantContent(sub.messages)
	if result == "" {
		msg := "子 Agent 未产出有效结论（可能已达到最大步数限制）。"
		if errors.Is(runErr, ErrMaxStepsReached) {
			return msg, ErrMaxStepsReached
		}
		return msg, nil
	}
	return result, nil
}
