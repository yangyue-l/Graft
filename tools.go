package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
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
	}
}

// runTool 根据工具名分发并执行对应工具
func runTool(name, argsJSON string) string {
	switch name {
	case "read_file":
		return readFile(argsJSON)
	case "list_dir":
		return listDir(argsJSON)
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
