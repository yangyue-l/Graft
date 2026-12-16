package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/yangyue-l/Graft/internal/tools"
)

var _ tools.Tool = (*ToolAdapter)(nil)

// Config 表示 .graft/mcp.json 的配置文件结构。
type Config struct {
	MCPServers map[string]ServerConfig `json:"mcpServers"`
}

// LoadConfig 读取并解析 MCP JSON 配置文件；文件不存在时返回空配置。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Config{MCPServers: make(map[string]ServerConfig)}, nil
		}
		return nil, fmt.Errorf("读取 MCP 配置失败: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 MCP 配置失败: %w", err)
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = make(map[string]ServerConfig)
	}
	return &cfg, nil
}

// ToolAdapter 将单个 MCP 工具适配为 Graft 的 tools.Tool 接口。
type ToolAdapter struct {
	serverName string
	tool       ToolDef
	client     *Client
}

// Name 返回带 MCP 前缀且经字符清洗的工具名称。
func (a *ToolAdapter) Name() string {
	return "mcp_" + sanitizeName(a.serverName) + "_" + sanitizeName(a.tool.Name)
}

// Description 返回带 MCP Server 来源标记的工具说明。
func (a *ToolAdapter) Description() string {
	if strings.TrimSpace(a.tool.Description) != "" {
		return fmt.Sprintf("[MCP:%s] %s", a.serverName, a.tool.Description)
	}
	return fmt.Sprintf("[MCP:%s] 调用外部工具 %s", a.serverName, a.tool.Name)
}

// Parameters 返回工具参数的 JSON Schema，缺失时回退为空对象 Schema。
func (a *ToolAdapter) Parameters() any {
	if a.tool.InputSchema != nil {
		return a.tool.InputSchema
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

// NeedsConfirm 返回 true，外部 MCP 工具默认需经用户确认。
func (a *ToolAdapter) NeedsConfirm() bool {
	return true
}

// Execute 将工具调用转发给关联的 MCP Client，并将错误转为可读文本与 error 一并返回。
func (a *ToolAdapter) Execute(ctx context.Context, argsJSON string) (string, error) {
	data, err := a.client.CallTool(ctx, a.tool.Name, json.RawMessage(argsJSON))
	if err != nil {
		msg := fmt.Sprintf("MCP 工具 %s 调用失败: %v", a.Name(), err)
		return msg, err
	}
	return data, nil
}

// RegisterClientTools 拉取指定 MCP Client 的工具并按确定性顺序注册到 Registry。
func RegisterClientTools(ctx context.Context, serverName string, client *Client, registry *tools.Registry) (int, error) {
	defs, err := client.ListTools(ctx)
	if err != nil {
		return 0, err
	}
	sort.Slice(defs, func(i, j int) bool {
		return defs[i].Name < defs[j].Name
	})
	for _, def := range defs {
		registry.Register(&ToolAdapter{
			serverName: serverName,
			tool:       def,
			client:     client,
		})
	}
	return len(defs), nil
}

// Manager 负责管理多个 MCP Server 的生命周期与工具注册。
type Manager struct {
	clients   []*Client
	toolCount int
}

// StartAll 按名称确定性顺序启动配置中的所有 MCP Server 并注册其工具。
func StartAll(ctx context.Context, cfg *Config, registry *tools.Registry) (*Manager, []error) {
	m := &Manager{}
	if cfg == nil || len(cfg.MCPServers) == 0 {
		return m, nil
	}

	names := make([]string, 0, len(cfg.MCPServers))
	for name := range cfg.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []error
	for _, name := range names {
		client, err := Start(cfg.MCPServers[name])
		if err != nil {
			errs = append(errs, fmt.Errorf("启动 MCP[%s] 失败: %w", name, err))
			continue
		}
		if err := client.Initialize(ctx); err != nil {
			stderr := client.StderrOutput()
			_ = client.Close()
			if stderr != "" && !strings.Contains(err.Error(), stderr) {
				errs = append(errs, fmt.Errorf("初始化 MCP[%s] 失败: %w (stderr: %s)", name, err, stderr))
			} else {
				errs = append(errs, fmt.Errorf("初始化 MCP[%s] 失败: %w", name, err))
			}
			continue
		}
		count, err := RegisterClientTools(ctx, name, client, registry)
		if err != nil {
			stderr := client.StderrOutput()
			_ = client.Close()
			if stderr != "" && !strings.Contains(err.Error(), stderr) {
				errs = append(errs, fmt.Errorf("加载 MCP[%s] 工具失败: %w (stderr: %s)", name, err, stderr))
			} else {
				errs = append(errs, fmt.Errorf("加载 MCP[%s] 工具失败: %w", name, err))
			}
			continue
		}
		m.clients = append(m.clients, client)
		m.toolCount += count
	}
	return m, errs
}

// ToolCount 返回已注册的 MCP 工具总数。
func (m *Manager) ToolCount() int {
	if m == nil {
		return 0
	}
	return m.toolCount
}

// Close 依次关闭所有已管理的 MCP Server 连接。
func (m *Manager) Close() {
	if m == nil {
		return
	}
	for _, c := range m.clients {
		_ = c.Close()
	}
}

// sanitizeName 将名称中非字母、数字、下划线、短横线的字符替换为下划线。
func sanitizeName(s string) string {
	var sb strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
		} else {
			sb.WriteByte('_')
		}
	}
	if sb.Len() == 0 {
		return "unknown"
	}
	return sb.String()
}
