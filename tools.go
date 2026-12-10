package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Tool 定义暴露给模型的工具 Schema
type Tool struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

// getTools 返回可用工具列表
func getTools() []Tool {
	return []Tool{
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "read_file",
				Description: "读取本地文件的完整内容。当用户询问某个文件内容或需要查看代码时使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "要读取的文件路径，例如 go.mod 或 main.go",
						},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "list_dir",
				Description: "列出指定目录下的文件和子目录。当需要了解项目结构或查找文件时使用。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "目录路径，默认为当前目录 '.'",
						},
					},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "write_file",
				Description: "创建新文件或覆盖写入已有文件的完整内容。适合新建文件。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "文件路径，例如 hello.txt 或 notes/demo.go",
						},
						"content": map[string]any{
							"type":        "string",
							"description": "要写入的完整文件内容",
						},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "edit_file",
				Description: "精确替换文件中的某一段文本。修改已有代码时优先使用此工具，old_text 必须在文件中唯一匹配。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{
							"type":        "string",
							"description": "要修改的文件路径",
						},
						"old_text": map[string]any{
							"type":        "string",
							"description": "文件中原有的精确代码片段（需包含足够上下文以保证唯一）",
						},
						"new_text": map[string]any{
							"type":        "string",
							"description": "替换后的新代码片段",
						},
					},
					"required": []string{"path", "old_text", "new_text"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunction{
				Name:        "run_command",
				Description: "在本地终端执行一条 shell 命令（如 go test、go build、git status 等），返回标准输出和错误输出。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command": map[string]any{
							"type":        "string",
							"description": "要执行的命令，例如 go test ./... 或 go version",
						},
					},
					"required": []string{"command"},
				},
			},
		},
	}
}

// needsConfirm 判断工具是否属于修改/执行类操作（需要人工确认后才执行）
func needsConfirm(name string) bool {
	switch name {
	case "write_file", "edit_file", "run_command":
		return true
	default:
		return false
	}
}

// runTool 根据工具名分发并执行对应工具
func runTool(name, argsJSON string) string {
	switch name {
	case "read_file":
		return readFile(argsJSON)
	case "list_dir":
		return listDir(argsJSON)
	case "write_file":
		return writeFile(argsJSON)
	case "edit_file":
		return editFile(argsJSON)
	case "run_command":
		return runCommand(argsJSON)
	default:
		return "未知工具: " + name
	}
}

type readFileArgs struct {
	Path string `json:"path"`
}

// readFile 读取指定路径的文件内容
func readFile(argsJSON string) string {
	var args readFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}

	data, err := os.ReadFile(args.Path)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	return string(data)
}

type listDirArgs struct {
	Path string `json:"path"`
}

// listDir 列出指定目录下的文件和子目录
func listDir(argsJSON string) string {
	var args listDirArgs
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return fmt.Sprintf("解析路径参数失败: %v", err)
		}
	}
	if args.Path == "" {
		args.Path = "."
	}
	entries, err := os.ReadDir(args.Path)
	if err != nil {
		return fmt.Sprintf("读取目录失败: %v", err)
	}

	var sb strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if name == ".git" || name == ".idea" {
			continue
		}
		sb.WriteString(name)
		if entry.IsDir() {
			sb.WriteString("/")
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

type writeFileArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// writeFile 新建或覆盖写入文件
func writeFile(argsJSON string) string {
	var args writeFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	dir := filepath.Dir(args.Path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Sprintf("创建父目录失败: %v", err)
	}
	if err := os.WriteFile(args.Path, []byte(args.Content), 0644); err != nil {
		return fmt.Sprintf("写入文件失败: %v", err)
	}
	return fmt.Sprintf("已成功写入文件: %s", args.Path)
}

type editFileArgs struct {
	Path    string `json:"path"`
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

// editFile 精确替换文件中的唯一片段
func editFile(argsJSON string) string {
	var args editFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	if args.OldText == "" {
		return "old_text 不能为空"
	}
	data, err := os.ReadFile(args.Path)
	if err != nil {
		return fmt.Sprintf("读取文件失败: %v", err)
	}
	content := string(data)
	count := strings.Count(content, args.OldText)
	if count == 0 {
		return "未找到匹配的 old_text，请先 read_file 确认文件最新内容"
	}
	if count > 1 {
		return fmt.Sprintf("old_text 匹配到了 %d 处，请提供更多上下文使其唯一", count)
	}
	newContent := strings.Replace(content, args.OldText, args.NewText, 1)
	if err := os.WriteFile(args.Path, []byte(newContent), 0644); err != nil {
		return fmt.Sprintf("写入文件失败: %v", err)
	}
	return fmt.Sprintf("已成功修改文件: %s", args.Path)
}

type runCommandArgs struct {
	Command string `json:"command"`
}

// runCommand 执行本地终端命令（带 30 秒超时保护）
func runCommand(argsJSON string) string {
	var args runCommandArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return fmt.Sprintf("参数解析失败: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", args.Command)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Sprintf("命令执行失败: %v\n输出:\n%s", err, string(output))
	}
	if strings.TrimSpace(string(output)) == "" {
		return "命令执行成功（无输出）"
	}
	return string(output)
}
