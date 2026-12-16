package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// RunCommandTool 在本地终端执行 shell 命令（带 30 秒超时保护）
type RunCommandTool struct{}

func (RunCommandTool) Name() string       { return "run_command" }
func (RunCommandTool) NeedsConfirm() bool { return true }
func (RunCommandTool) Description() string {
	return "在本地终端执行一条 shell 命令（如 go test、go build、git status 等），返回标准输出和错误输出。"
}
func (RunCommandTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"command": map[string]any{
				"type":        "string",
				"description": "要执行的命令，例如 go test ./... 或 go version",
			},
		},
		"required": []string{"command"},
	}
}

func (RunCommandTool) Execute(ctx context.Context, argsJSON string) (string, error) {
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := buildShellCommand(cmdCtx, runtime.GOOS, args.Command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("命令执行失败: %v\n输出:\n%s", err, string(output)), err
	}
	if strings.TrimSpace(string(output)) == "" {
		return "命令执行成功（无输出）", nil
	}
	return string(output), nil
}

// buildShellCommand 根据目标操作系统名称构造对应的 shell 子进程命令。
// Windows 使用 powershell，其余平台（macOS / Linux 等）使用 sh -c。
func buildShellCommand(ctx context.Context, goos, command string) *exec.Cmd {
	if goos == "windows" {
		return exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", command)
	}
	return exec.CommandContext(ctx, "sh", "-c", command)
}
