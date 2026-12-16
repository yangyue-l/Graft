package ui

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/yangyue-l/Graft/internal/llm"
)

// ConfirmResult 表示用户在人工确认提示中的选择结果。
type ConfirmResult int

const (
	ConfirmDeny   ConfirmResult = iota // 拒绝本次操作（默认，包括直接回车或输入 n）
	ConfirmAllow                       // 仅允许本次操作（y / yes）
	ConfirmAlways                      // 允许本次，并在当前会话内自动放行该工具（a / always）
)

// UI 定义交互层接口，后续可无缝替换为 TUI（bubbletea）或无头模式
type UI interface {
	ReadInput() (string, bool)
	PrintAssistantPrefix()
	PrintText(s string)
	PrintNewline()
	PrintToolCall(name, args string)
	Confirm(prompt string) ConfirmResult
	PrintInfo(msg string)
	PrintError(err error)
	PrintUsage(turnUsage, totalUsage llm.Usage)
}

// Console 是基于标准输入输出的终端交互实现
type Console struct {
	sc *bufio.Scanner
}

func NewConsole() *Console {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	return &Console{
		sc: sc,
	}
}

func (c *Console) ReadInput() (string, bool) {
	fmt.Print("\n你> ")
	if !c.sc.Scan() {
		return "", false
	}
	return strings.TrimSpace(c.sc.Text()), true
}

func (c *Console) PrintAssistantPrefix() {
	fmt.Print("AI> ")
}

func (c *Console) PrintText(s string) {
	fmt.Print(s)
}

func (c *Console) PrintNewline() {
	fmt.Println()
}

func (c *Console) PrintToolCall(name, args string) {
	fmt.Printf("\n[调用工具] %s(%s)\n", name, args)
}

// Confirm 向用户展示确认提示并解析 [y/N/a] 输入。
func (c *Console) Confirm(prompt string) ConfirmResult {
	fmt.Print(prompt)
	if !c.sc.Scan() {
		return ConfirmDeny
	}
	answer := strings.ToLower(strings.TrimSpace(c.sc.Text()))
	switch answer {
	case "y", "yes":
		return ConfirmAllow
	case "a", "always":
		return ConfirmAlways
	default:
		return ConfirmDeny
	}
}

func (c *Console) PrintInfo(msg string) {
	fmt.Println(msg)
}

func (c *Console) PrintError(err error) {
	fmt.Println("\nAgent 执行出错:", err)
}

func (c *Console) PrintUsage(turnUsage, totalUsage llm.Usage) {
	if turnUsage.TotalTokens == 0 {
		fmt.Printf("[Usage] 累计: in=%d (cache=%d) out=%d total=%d\n",
			totalUsage.PromptTokens, totalUsage.CachedTokens(), totalUsage.CompletionTokens, totalUsage.TotalTokens)
		return
	}
	if turnUsage.PromptTokens == 0 {
		fmt.Printf("[Usage] 本轮: in=0 out=%d | 累计: total=%d\n",
			turnUsage.CompletionTokens, totalUsage.TotalTokens)
		return
	}
	cached := turnUsage.CachedTokens()
	hitRate := cached * 100 / turnUsage.PromptTokens
	fmt.Printf("[Usage] 本轮: in=%d (cache=%d, %d%%) out=%d | 累计: total=%d\n",
		turnUsage.PromptTokens, cached, hitRate, turnUsage.CompletionTokens, totalUsage.TotalTokens)
}
