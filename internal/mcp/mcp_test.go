package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yangyue-l/Graft/internal/tools"
)

// TestHelperMCPServer 是供单测拉起的模拟 Stdio MCP Server 子进程。
// 仅在环境变量 GRAFT_TEST_MCP_HELPER=1 时激活，正常 go test 直接跳过。
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("GRAFT_TEST_MCP_HELPER") != "1" {
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	writeResp := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintln(os.Stdout, string(b))
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      *int64          `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		// 单向通知无需响应
		if req.ID == nil {
			continue
		}

		// 故意先输出一条非 JSON 调试行和一条无 ID 的服务端通知，验证 readLoop 健壮性
		_, _ = fmt.Fprintln(os.Stdout, "not-a-json-line")
		writeResp(map[string]any{"jsonrpc": "2.0", "method": "notifications/message", "params": map[string]any{"data": "hi"}})

		switch req.Method {
		case "initialize":
			writeResp(map[string]any{
				"jsonrpc": "2.0",
				"id":      *req.ID,
				"result": map[string]any{
					"protocolVersion": "2024-11-05",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]string{"name": "mock-mcp", "version": "1.0.0"},
				},
			})
		case "tools/list":
			// 故意返回乱序工具名，用于验证 RegisterClientTools 的确定性排序与字符清洗
			writeResp(map[string]any{
				"jsonrpc": "2.0",
				"id":      *req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "z_echo",
							"description": "回显文本",
							"inputSchema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"msg": map[string]any{"type": "string"},
								},
							},
						},
						{
							"name":        "a.ping",
							"description": "",
						},
						{
							"name":        "fail_tool",
							"description": "返回业务错误",
						},
						{
							"name":        "slow_tool",
							"description": "模拟慢工具",
						},
					},
				},
			})
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &params)

			switch params.Name {
			case "z_echo":
				var args struct {
					Msg string `json:"msg"`
				}
				_ = json.Unmarshal(params.Arguments, &args)
				tag := os.Getenv("MOCK_TAG")
				writeResp(map[string]any{
					"jsonrpc": "2.0",
					"id":      *req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "echo:" + args.Msg},
							{"type": "image", "text": "ignored"},
							{"type": "text", "text": "tag:" + tag},
						},
					},
				})
			case "a.ping":
				writeResp(map[string]any{
					"jsonrpc": "2.0",
					"id":      *req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "pong:" + string(params.Arguments)},
						},
					},
				})
			case "fail_tool":
				writeResp(map[string]any{
					"jsonrpc": "2.0",
					"id":      *req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{
							{"type": "text", "text": "boom from tool"},
						},
					},
				})
			case "slow_tool":
				time.Sleep(2 * time.Second)
				writeResp(map[string]any{
					"jsonrpc": "2.0",
					"id":      *req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "done"},
						},
					},
				})
			default:
				writeResp(map[string]any{
					"jsonrpc": "2.0",
					"id":      *req.ID,
					"error": map[string]any{
						"code":    -32601,
						"message": "unknown tool: " + params.Name,
					},
				})
			}
		}
	}
	os.Exit(0)
}

func helperServerConfig(tag string) ServerConfig {
	return ServerConfig{
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperMCPServer$"},
		Env: map[string]string{
			"GRAFT_TEST_MCP_HELPER": "1",
			"MOCK_TAG":              tag,
		},
	}
}

func TestClient_LifecycleAndCalls(t *testing.T) {
	if _, err := Start(ServerConfig{}); err == nil {
		t.Fatal("expected error when command is empty")
	}

	client, err := Start(helperServerConfig("v1"))
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		_ = client.Close()
		_ = client.Close() // 验证 Close 幂等
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Initialize(ctx); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	defs, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	if len(defs) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(defs))
	}

	// 正常调用 + 环境变量注入 + 多块 text 拼接 + 忽略非 text 块
	out, err := client.CallTool(ctx, "z_echo", json.RawMessage(`{"msg":"hello"}`))
	if err != nil {
		t.Fatalf("CallTool z_echo failed: %v", err)
	}
	if out != "echo:hello\ntag:v1" {
		t.Fatalf("unexpected output: %q", out)
	}

	// 空参数兜底为 "{}"
	out, err = client.CallTool(ctx, "a.ping", nil)
	if err != nil {
		t.Fatalf("CallTool a.ping failed: %v", err)
	}
	if out != "pong:{}" {
		t.Fatalf("unexpected ping output: %q", out)
	}

	// isError=true 应返回 error
	if _, err := client.CallTool(ctx, "fail_tool", nil); err == nil || !strings.Contains(err.Error(), "boom from tool") {
		t.Fatalf("expected tool error, got: %v", err)
	}

	// JSON-RPC error 应返回 rpcError
	if _, err := client.CallTool(ctx, "missing", nil); err == nil || !strings.Contains(err.Error(), "-32601") {
		t.Fatalf("expected rpc error -32601, got: %v", err)
	}

	// ctx 超时取消
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer shortCancel()
	if _, err := client.CallTool(shortCtx, "slow_tool", nil); err == nil {
		t.Fatal("expected context deadline exceeded error")
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()

	// 文件不存在时静默返回空配置
	cfg, err := LoadConfig(filepath.Join(dir, "missing.json"))
	if err != nil {
		t.Fatalf("expected nil error for missing config, got: %v", err)
	}
	if cfg == nil || len(cfg.MCPServers) != 0 {
		t.Fatalf("expected empty MCPServers, got: %+v", cfg)
	}

	// 合法 JSON 解析
	validPath := filepath.Join(dir, "mcp.json")
	content := `{"mcpServers":{"demo":{"command":"echo","args":["hi"],"env":{"A":"1"}}}}`
	if err := os.WriteFile(validPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadConfig(validPath)
	if err != nil {
		t.Fatalf("LoadConfig valid failed: %v", err)
	}
	if cfg.MCPServers["demo"].Command != "echo" || cfg.MCPServers["demo"].Env["A"] != "1" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}

	// 非法 JSON 报错
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(badPath); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestStartAll_DeterministicOrderAndAdapter(t *testing.T) {
	cfg := &Config{
		MCPServers: map[string]ServerConfig{
			"beta":   helperServerConfig("B"),
			"alpha":  helperServerConfig("A"),
			"broken": {Command: "nonexistent-mcp-binary-xyz"},
		},
	}

	reg := tools.NewRegistry()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	mgr, errs := StartAll(ctx, cfg, reg)
	defer mgr.Close()

	if len(errs) != 1 {
		t.Fatalf("expected 1 startup error for broken server, got %d: %v", len(errs), errs)
	}
	if mgr.ToolCount() != 8 {
		t.Fatalf("expected 8 tools registered (4 per healthy server), got %d", mgr.ToolCount())
	}

	// 验证严格确定性排序：Server 按 alpha -> beta，Server 内工具按 a.ping -> fail_tool -> slow_tool -> z_echo
	wantOrder := []string{
		"mcp_alpha_a_ping",
		"mcp_alpha_fail_tool",
		"mcp_alpha_slow_tool",
		"mcp_alpha_z_echo",
		"mcp_beta_a_ping",
		"mcp_beta_fail_tool",
		"mcp_beta_slow_tool",
		"mcp_beta_z_echo",
	}
	schemas := reg.Schemas()
	if len(schemas) != len(wantOrder) {
		t.Fatalf("expected %d schemas, got %d", len(wantOrder), len(schemas))
	}
	for i, want := range wantOrder {
		if schemas[i].Function.Name != want {
			t.Fatalf("schema[%d] = %q, want %q", i, schemas[i].Function.Name, want)
		}
	}

	// 验证外部 MCP 工具默认需要人工确认
	if !reg.NeedsConfirm("mcp_alpha_z_echo") {
		t.Fatal("expected MCP tool to require confirmation")
	}

	// 验证空 InputSchema 兜底
	if schemas[0].Function.Parameters == nil {
		t.Fatal("expected fallback JSON schema when inputSchema is omitted")
	}

	// 验证通过 Registry.Execute 端到端调用 MCP 工具
	got, err := reg.Execute(ctx, "mcp_beta_z_echo", `{"msg":"graft"}`)
	if err != nil {
		t.Fatalf("unexpected execute error: %v", err)
	}
	if got != "echo:graft\ntag:B" {
		t.Fatalf("unexpected execute result: %q", got)
	}

	// 验证失败工具通过 Registry.Execute 返回可读错误文本与非 nil error，而非 panic
	errText, err := reg.Execute(ctx, "mcp_alpha_fail_tool", `{}`)
	if err == nil {
		t.Fatalf("expected non-nil error for mcp_alpha_fail_tool")
	}
	if !strings.Contains(errText, "调用失败") || !strings.Contains(errText, "boom from tool") {
		t.Fatalf("unexpected error text: %q", errText)
	}
}
