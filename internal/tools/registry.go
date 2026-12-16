package tools

import (
	"context"
	"fmt"

	"github.com/yangyue-l/Graft/internal/llm"
)

// Tool 定义单个工具必须实现的统一接口
type Tool interface {
	Name() string
	Description() string
	Parameters() any
	NeedsConfirm() bool
	Execute(ctx context.Context, argsJSON string) (string, error)
}

// Registry 负责管理所有已注册的工具，替代原来硬编码的 switch 分发
type Registry struct {
	tools     map[string]Tool
	order     []string       // 记录注册顺序，保证传给模型的工具列表顺序稳定（利于 Context Caching）
	snapshots *SnapshotStore // 共享的文件快照栈，供写文件工具备份与 Agent 执行 /undo
}

// NewRegistry 创建一个空的工具注册表
func NewRegistry() *Registry {
	return &Registry{
		tools:     make(map[string]Tool),
		snapshots: NewSnapshotStore(),
	}
}

// Snapshots 返回注册表关联的文件快照栈，供 Agent 管理轮次边界和执行 /undo。
func (r *Registry) Snapshots() *SnapshotStore {
	return r.snapshots
}

// NewDefaultRegistry 创建并注册 Graft 默认的 7 个内置工具
func NewDefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register(ReadFileTool{})
	r.Register(ListDirTool{})
	r.Register(WriteFileTool{Snapshots: r.snapshots})
	r.Register(EditFileTool{Snapshots: r.snapshots})
	r.Register(RunCommandTool{})
	r.Register(GlobTool{})
	r.Register(GrepTool{})
	return r
}

// NewReadOnlyRegistry 创建并注册仅包含只读内置工具的注册表，供只读 Subagent 使用。
func NewReadOnlyRegistry() *Registry {
	r := NewRegistry()
	r.Register(ReadFileTool{})
	r.Register(ListDirTool{})
	r.Register(GlobTool{})
	r.Register(GrepTool{})
	return r
}

// Register 注册一个工具到注册表
func (r *Registry) Register(t Tool) {
	name := t.Name()
	if _, exists := r.tools[name]; !exists {
		r.order = append(r.order, name)
	}
	r.tools[name] = t
}

// Schemas 按注册顺序导出所有工具的 llm.Tool Schema，供发送给大模型
func (r *Registry) Schemas() []llm.Tool {
	schemas := make([]llm.Tool, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		schemas = append(schemas, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        t.Name(),
				Description: t.Description(),
				Parameters:  t.Parameters(),
			},
		})
	}
	return schemas
}

// NeedsConfirm 查询指定工具是否需要人工确认
func (r *Registry) NeedsConfirm(name string) bool {
	if t, exist := r.tools[name]; exist {
		return t.NeedsConfirm()
	}
	return false
}

// Preview 生成指定工具执行前的变更预览；如果工具不存在或未实现 Previewer 接口，返回空字符串。
func (r *Registry) Preview(name, argsJSON string) string {
	t := r.tools[name]
	p, ok := t.(Previewer)
	if ok {
		return p.Preview(argsJSON)
	}
	return ""
}

// Execute 根据工具名分发执行，并统一对超长输出做截断保护。
// 当工具返回 err != nil 且输出为空时，自动使用 err.Error() 作为喂回模型的文本。
func (r *Registry) Execute(ctx context.Context, name, argsJSON string) (string, error) {
	t, exist := r.tools[name]
	if !exist {
		err := fmt.Errorf("未知工具: %s", name)
		return err.Error(), err
	}
	result, err := t.Execute(ctx, argsJSON)
	if err != nil && result == "" {
		result = err.Error()
	}
	return truncateOutput(result, 12000), err
}
