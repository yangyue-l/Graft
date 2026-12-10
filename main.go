package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Message 表示对话中的一条消息
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall 表示模型发起的一次工具调用请求
type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatRequest 是发给模型的请求体
type ChatRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Tools    []Tool    `json:"tools,omitempty"`
	Stream   bool      `json:"stream,omitempty"`
}

// StreamResponse 是 SSE 流式响应的单帧结构
type StreamResponse struct {
	Choices []StreamChoice `json:"choices"`
}

type StreamChoice struct {
	Delta Delta `json:"delta"`
}

type Delta struct {
	Content   string          `json:"content"`
	ToolCalls []DeltaToolCall `json:"tool_calls"`
}

type DeltaToolCall struct {
	Index    int              `json:"index"`
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

func main() {
	loadDotEnv(".env")

	apiKey := os.Getenv("GRAFT_API_KEY")
	if apiKey == "" {
		fmt.Println("GRAFT_API_KEY 为空，请先在 .env 或环境变量中填写")
		return
	}

	tools := getTools()
	messages := []Message{
		{Role: "system", Content: "你是 Graft，一个简洁高效的本地编程助手。需要了解目录、查看或修改文件、运行命令时请主动调用工具。"},
	}
	sc := bufio.NewScanner(os.Stdin)

	for {
		fmt.Print("\n你> ")
		if !sc.Scan() {
			break
		}
		input := strings.TrimSpace(sc.Text())
		if input == "" {
			continue
		}
		if input == "exit" || input == "quit" {
			break
		}

		// 记住本轮开始前的历史长度，方便出错时整体回滚
		prevLen := len(messages)
		messages = append(messages, Message{
			Role:    "user",
			Content: input,
		})

		var err error
		messages, err = runAgentTurn(apiKey, messages, tools, sc)
		if err != nil {
			fmt.Println("\nAgent 执行出错:", err)
			messages = messages[:prevLen]
		}
	}
}

// runAgentTurn 执行一轮完整的 Agent Loop：不断调用模型 -> 执行工具 -> 喂回结果，直到模型不再调用工具或达到最大步数
func runAgentTurn(apiKey string, messages []Message, tools []Tool, sc *bufio.Scanner) ([]Message, error) {
	const maxSteps = 10

	for step := 0; step < maxSteps; step++ {
		fmt.Print("AI> ")
		assistantMsg, err := chatStream(apiKey, messages, tools)
		if err != nil {
			return messages, err
		}
		if assistantMsg.Content != "" {
			fmt.Println()
		}
		messages = append(messages, assistantMsg)

		if len(assistantMsg.ToolCalls) == 0 {
			return messages, nil
		}

		for _, tc := range assistantMsg.ToolCalls {
			fmt.Printf("\n[调用工具] %s(%s)\n", tc.Function.Name, tc.Function.Arguments)

			var result string
			if needsConfirm(tc.Function.Name) {
				fmt.Print("允许执行吗？[y/N]: ")
				sc.Scan()
				answer := strings.ToLower(strings.TrimSpace(sc.Text()))
				if answer != "y" && answer != "yes" {
					result = "用户拒绝了本次操作"
				} else {
					result = runTool(tc.Function.Name, tc.Function.Arguments)
				}
			} else {
				result = runTool(tc.Function.Name, tc.Function.Arguments)
			}

			messages = append(messages, Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    result,
			})
		}
	}

	fmt.Println("\n[提示] 达到最大步数限制，已停止")
	return messages, nil
}

// chatStream 流式调用模型，实时输出文本并聚合分片推送的 tool_calls
func chatStream(apiKey string, messages []Message, tools []Tool) (Message, error) {
	baseURL := strings.TrimRight(os.Getenv("GRAFT_BASE_URL"), "/")
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	model := os.Getenv("GRAFT_MODEL")
	if model == "" {
		model = "deepseek-chat"
	}

	cr := &ChatRequest{
		Model:    model,
		Messages: messages,
		Tools:    tools,
		Stream:   true,
	}
	bt, err := json.Marshal(cr)
	if err != nil {
		return Message{}, fmt.Errorf("序列化请求失败: %w", err)
	}

	req, err := http.NewRequest("POST", baseURL+"/chat/completions", bytes.NewReader(bt))
	if err != nil {
		return Message{}, fmt.Errorf("创建请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Message{}, fmt.Errorf("发送请求失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return Message{}, fmt.Errorf("状态码错误 %d，响应: %s", resp.StatusCode, string(body))
	}

	var fullReply strings.Builder
	var toolCalls []ToolCall

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}
		chunk := StreamResponse{}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		if delta.Content != "" {
			fmt.Print(delta.Content)
			fullReply.WriteString(delta.Content)
		}

		for _, tc := range delta.ToolCalls {
			for len(toolCalls) <= tc.Index {
				toolCalls = append(toolCalls, ToolCall{Type: "function"})
			}
			if tc.ID != "" {
				toolCalls[tc.Index].ID = tc.ID
			}
			if tc.Type != "" {
				toolCalls[tc.Index].Type = tc.Type
			}
			if tc.Function.Name != "" {
				toolCalls[tc.Index].Function.Name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				toolCalls[tc.Index].Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if scanner.Err() != nil {
		return Message{}, scanner.Err()
	}

	return Message{
		Role:      "assistant",
		Content:   fullReply.String(),
		ToolCalls: toolCalls,
	}, nil
}
