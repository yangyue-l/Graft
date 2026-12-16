package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/yangyue-l/Graft/internal/tools"
)

var _ tools.Tool = LoadSkillTool{}

// Skill 表示一个可按需加载的领域技能定义。
type Skill struct {
	Name        string
	Description string
	Body        string
	Path        string
}

// Catalog 保存已加载的有序技能清单并支持按名称查询。
type Catalog struct {
	skills []Skill
	byName map[string]Skill
}

// parseSkillMarkdown 解析 SKILL.md 的简易 YAML frontmatter（name / description）与正文。
func parseSkillMarkdown(raw string, fallbackName string) Skill {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	text = strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))

	name := ""
	desc := ""
	body := text

	if strings.HasPrefix(text, "---\n") {
		rest := text[4:]
		if idx := strings.Index(rest, "\n---"); idx >= 0 {
			header := rest[:idx]
			body = strings.TrimSpace(rest[idx+4:])
			for _, line := range strings.Split(header, "\n") {
				key, val, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				key = strings.ToLower(strings.TrimSpace(key))
				val = strings.Trim(strings.TrimSpace(val), `"'`)
				switch key {
				case "name":
					name = val
				case "description":
					desc = val
				}
			}
		}
	}

	if name == "" {
		name = fallbackName
	}
	if desc == "" {
		desc = "无简介"
	}
	return Skill{Name: name, Description: desc, Body: body}
}

// LoadDir 扫描指定目录下的子目录 SKILL.md，按名称排序返回技能目录。
func LoadDir(dir string) (*Catalog, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &Catalog{byName: make(map[string]Skill)}, nil
		}
		return nil, fmt.Errorf("读取技能目录失败: %w", err)
	}

	var list []Skill
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("读取技能 %s 失败: %w", skillPath, err)
		}
		s := parseSkillMarkdown(string(data), entry.Name())
		s.Path = skillPath
		list = append(list, s)
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].Name < list[j].Name
	})

	byName := make(map[string]Skill, len(list))
	for _, s := range list {
		byName[s.Name] = s
	}
	return &Catalog{skills: list, byName: byName}, nil
}

// PromptSection 生成写入 System Prompt 的技能摘要列表（仅包含名称与简介）。
func (c *Catalog) PromptSection() string {
	if c == nil || len(c.skills) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## 可用技能 (Skills)\n")
	sb.WriteString("当用户任务匹配下列技能时，请先调用 `load_skill` 工具加载完整指令再执行：\n")
	for _, s := range c.skills {
		sb.WriteString(fmt.Sprintf("- `%s`: %s\n", s.Name, s.Description))
	}
	return strings.TrimRight(sb.String(), "\n")
}

// Count 返回目录中的技能总数。
func (c *Catalog) Count() int {
	if c == nil {
		return 0
	}
	return len(c.skills)
}

// Get 按名称查找技能。
func (c *Catalog) Get(name string) (Skill, bool) {
	if c == nil {
		return Skill{}, false
	}
	s, ok := c.byName[name]
	return s, ok
}

// Names 返回已按名称排序的全部技能名称列表。
func (c *Catalog) Names() []string {
	if c == nil {
		return nil
	}
	names := make([]string, 0, len(c.skills))
	for _, s := range c.skills {
		names = append(names, s.Name)
	}
	return names
}

// LoadSkillTool 提供按需加载指定技能完整指令的只读工具。
type LoadSkillTool struct {
	Catalog *Catalog
}

// Name 返回工具名称 "load_skill"。
func (t LoadSkillTool) Name() string { return "load_skill" }

// Description 返回工具说明。
func (t LoadSkillTool) Description() string {
	return "按名称加载指定技能（Skill）的完整操作指令。调用前请参考系统提示词中的可用技能列表。"
}

// Parameters 返回工具参数的 JSON Schema。
func (t LoadSkillTool) Parameters() any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{
				"type":        "string",
				"description": "要加载的技能名称（来自系统提示词中的可用技能列表）",
			},
		},
		"required": []string{"name"},
	}
}

// NeedsConfirm 返回 false，加载本地技能指令属于纯只读操作。
func (t LoadSkillTool) NeedsConfirm() bool { return false }

// Execute 根据传入的技能名称返回完整的技能 Markdown 指令。
func (t LoadSkillTool) Execute(_ context.Context, argsJSON string) (string, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return "", errors.New("参数 name 不能为空")
	}
	skill, ok := t.Catalog.Get(name)
	if !ok {
		return "", fmt.Errorf("未找到技能 %q，可用技能: %s", name, strings.Join(t.Catalog.Names(), ", "))
	}
	return fmt.Sprintf("# Skill: %s\n\n%s", skill.Name, skill.Body), nil
}
