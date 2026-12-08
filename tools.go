package main

import (
	"encoding/json"
	"fmt"
	"os"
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
