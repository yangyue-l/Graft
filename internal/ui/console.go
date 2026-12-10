package ui

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// UI 定义交互层接口，后续可无缝替换为 TUI（bubbletea）或无头模式
type UI interface {
	ReadInput() (string, bool)
	PrintAssistantPrefix()
	PrintText(s string)
	PrintNewline()
	PrintToolCall(name, args string)
	Confirm(prompt string) bool
	PrintInfo(msg string)
	PrintError(err error)
}

// Console 是基于标准输入输出的终端交互实现
type Console struct {
	sc *bufio.Scanner
}

func NewConsole() *Console {
	return &Console{
		sc: bufio.NewScanner(os.Stdin),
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

func (c *Console) Confirm(prompt string) bool {
	fmt.Print(prompt)
	if !c.sc.Scan() {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(c.sc.Text()))
	return answer == "y" || answer == "yes"
}

func (c *Console) PrintInfo(msg string) {
	fmt.Println(msg)
}

func (c *Console) PrintError(err error) {
	fmt.Println("\nAgent 执行出错:", err)
}
