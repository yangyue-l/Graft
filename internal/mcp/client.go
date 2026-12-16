package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ServerConfig 描述单个本地 Stdio MCP Server 的启动配置。
type ServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("mcp rpc error (%d): %s", e.Code, e.Message)
}

// ToolDef 表示 MCP Server 暴露的单个工具定义。
type ToolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

// ContentBlock 表示 MCP 工具返回的单段内容块。
type ContentBlock struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type callToolResult struct {
	Content []ContentBlock `json:"content"`
	IsError bool           `json:"isError,omitempty"`
}

// limitedBuffer 保存最近写入的有限字节数，用于捕获 MCP Server 的 stderr 以便排障。
type limitedBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.max <= 0 {
		return len(p), nil
	}
	if len(p) >= b.max {
		b.buf = append(b.buf[:0], p[len(p)-b.max:]...)
		return len(p), nil
	}
	if overflow := len(b.buf) + len(p) - b.max; overflow > 0 {
		b.buf = append(b.buf[:0], b.buf[overflow:]...)
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

// Client 是一个基于标准输入输出（Stdio）的轻量 MCP JSON-RPC 2.0 客户端。
type Client struct {
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stdout    *bufio.Reader
	stderr    *limitedBuffer
	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan rpcResponse
	closed    chan struct{}
	closeOnce sync.Once
}

// Start 启动本地 Stdio MCP Server 子进程并返回关联的 Client。
func Start(cfg ServerConfig) (*Client, error) {
	if cfg.Command == "" {
		return nil, errors.New("命令为空")
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if len(cfg.Env) > 0 {
		envs := os.Environ()
		for k, v := range cfg.Env {
			envs = append(envs, k+"="+v)
		}
		cmd.Env = envs
	}

	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}

	stderrBuf := &limitedBuffer{max: 4096}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Client{
		cmd:     cmd,
		stdin:   in,
		stdout:  bufio.NewReader(out),
		stderr:  stderrBuf,
		pending: make(map[int64]chan rpcResponse),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// call 发送同步 JSON-RPC 2.0 请求，并等待匹配的响应、断连或上下文取消。
func (c *Client) call(ctx context.Context, method string, params any, result any) error {
	id := c.nextID.Add(1)
	respCh := make(chan rpcResponse, 1)

	c.pendingMu.Lock()
	c.pending[id] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	req := rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}
	if err := c.writeJSON(req); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.closed:
		if detail := c.StderrOutput(); detail != "" {
			return fmt.Errorf("mcp server连接已关闭 (stderr: %s)", detail)
		}
		return errors.New("mcp server连接已关闭")
	case resp := <-respCh:
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, result); err != nil {
				return err
			}
		}
		return nil
	}
}

// StderrOutput 返回已捕获的 MCP Server 最近 stderr 日志，便于排查启动或通信失败原因。
func (c *Client) StderrOutput() string {
	if c == nil {
		return ""
	}
	return c.stderr.String()
}

// Initialize 执行 MCP 协议初始化握手。
func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "graft", "version": "0.1.0"},
	}
	if err := c.call(ctx, "initialize", params, nil); err != nil {
		return err
	}
	return c.notify("notifications/initialized", nil)
}

// ListTools 获取 MCP Server 提供的工具定义列表。
func (c *Client) ListTools(ctx context.Context) ([]ToolDef, error) {
	var res struct {
		Tools []ToolDef `json:"tools"`
	}
	if err := c.call(ctx, "tools/list", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool 调用 MCP Server 指定的工具并返回合并后的文本结果。
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" {
		args = json.RawMessage("{}")
	} else {
		args = json.RawMessage(trimmed)
	}
	params := map[string]any{"name": name, "arguments": args}

	var res callToolResult
	if err := c.call(ctx, "tools/call", params, &res); err != nil {
		return "", err
	}

	var parts []string
	for _, block := range res.Content {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if res.IsError {
		if text == "" {
			text = "mcp tool returned error"
		}
		return "", errors.New(text)
	}
	return text, nil
}

// Close 关闭与 MCP Server 的连接并回收子进程资源。
func (c *Client) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			done := make(chan error, 1)
			go func() {
				done <- c.cmd.Wait()
			}()
			select {
			case err := <-done:
				closeErr = err
			case <-time.After(2 * time.Second):
				_ = c.cmd.Process.Kill()
				closeErr = <-done
			}
		}
		if c.closed != nil {
			<-c.closed
		}
	})
	return closeErr
}

// notify 发送无需响应的 JSON-RPC 2.0 通知消息。
func (c *Client) notify(method string, params any) error {
	return c.writeJSON(rpcNotification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
}

// writeJSON 将消息序列化为单行 JSON 写入子进程 stdin。
func (c *Client) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("编码 MCP 消息失败: %w", err)
	}
	data = append(data, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := c.stdin.Write(data); err != nil {
		return fmt.Errorf("写入 MCP stdin 失败: %w", err)
	}
	return nil
}

// readLoop 后台按行读取子进程 stdout，将响应按 ID 投递给等待中的调用方。
func (c *Client) readLoop() {
	defer func() {
		close(c.closed)
		c.pendingMu.Lock()
		for id := range c.pending {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	}()

	for {
		line, err := c.stdout.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				var resp rpcResponse
				if jsonErr := json.Unmarshal([]byte(trimmed), &resp); jsonErr == nil && resp.ID != nil {
					c.pendingMu.Lock()
					ch, ok := c.pending[*resp.ID]
					if ok {
						delete(c.pending, *resp.ID)
					}
					c.pendingMu.Unlock()
					if ok {
						ch <- resp
					}
				}
			}
		}
		if err != nil {
			return
		}
	}
}
