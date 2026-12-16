package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/yangyue-l/Graft/internal/agent"
	"github.com/yangyue-l/Graft/internal/env"
	"github.com/yangyue-l/Graft/internal/llm"
	"github.com/yangyue-l/Graft/internal/mcp"
	"github.com/yangyue-l/Graft/internal/skills"
	"github.com/yangyue-l/Graft/internal/store"
	"github.com/yangyue-l/Graft/internal/tools"
	"github.com/yangyue-l/Graft/internal/ui"
)

const (
	defaultDBPath    = ".graft/graft.db"
	defaultMCPConfig = ".graft/mcp.json"
	defaultSkillsDir = ".graft/skills"
	defaultMaxSteps  = 15
)

func main() {
	os.Exit(run())
}

// run 执行 CLI 主流程并返回进程退出码，确保退出前所有 defer 资源正常释放。
func run() int {
	resumeID := flag.String("resume", "", "恢复指定 ID 的历史会话")
	prompt := flag.String("p", "", "非交互模式：执行单次提示词后立即退出")
	autoApprove := flag.Bool("auto-approve", false, "自动允许所有工具调用（仅建议在沙箱或自动化评测中使用）")
	maxSteps := flag.Int("max-steps", defaultMaxSteps, "单轮最大工具调用步数")
	flag.Parse()

	env.LoadIfUnset(".env")

	apiKey := os.Getenv("GRAFT_API_KEY")
	if apiKey == "" {
		fmt.Println("GRAFT_API_KEY 为空，请先在 .env 或环境变量中填写")
		return 1
	}

	provider := llm.NewOpenAIClient(apiKey, os.Getenv("GRAFT_BASE_URL"), os.Getenv("GRAFT_MODEL"))
	registry := tools.NewDefaultRegistry()
	registry.Register(agent.NewExploreCodebaseTool(provider))
	console := ui.NewConsole()

	if mcpCfg, err := mcp.LoadConfig(defaultMCPConfig); err != nil {
		console.PrintError(err)
	} else {
		startCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		mcpMgr, mcpErrs := mcp.StartAll(startCtx, mcpCfg, registry)
		cancel()
		defer mcpMgr.Close()
		for _, mcpErr := range mcpErrs {
			console.PrintError(mcpErr)
		}
		if mcpMgr.ToolCount() > 0 {
			console.PrintInfo(fmt.Sprintf("[MCP] 已加载 %d 个外部工具", mcpMgr.ToolCount()))
		}
	}

	var skillPrompt string
	if catalog, err := skills.LoadDir(defaultSkillsDir); err != nil {
		console.PrintError(err)
	} else if catalog.Count() > 0 {
		registry.Register(skills.LoadSkillTool{Catalog: catalog})
		skillPrompt = catalog.PromptSection()
		console.PrintInfo(fmt.Sprintf("[Skills] 已加载 %d 个技能", catalog.Count()))
	}

	ag := agent.New(provider, registry, console)
	ag.AppendSystemPrompt(skillPrompt)
	ag.SetMaxSteps(*maxSteps)
	ag.SetAutoApproveAll(*autoApprove)

	st, err := store.Open(defaultDBPath)
	if err != nil {
		console.PrintError(err)
		return 1
	}
	defer st.Close()

	sessionID := *resumeID
	if sessionID != "" {
		if err := ag.RestoreSession(st, sessionID); err != nil {
			console.PrintError(err)
			return 1
		}
		console.PrintInfo("[Session] 已恢复会话: " + sessionID)
	} else {
		sessionID = newSessionID()
		if err := st.CreateSession(sessionID, "", provider.Model); err != nil {
			console.PrintError(err)
			return 1
		}
		ag.SetStore(st, sessionID)
		console.PrintInfo("[Session] 新建会话: " + sessionID)
	}

	if *prompt != "" {
		err := runWithCancel(func(ctx context.Context) error {
			return ag.RunTurn(ctx, *prompt)
		})
		if err != nil {
			handleRunError(console, err)
			return 1
		}
		return 0
	}

	for {
		input, ok := console.ReadInput()
		if !ok {
			break
		}
		if input == "" {
			continue
		}
		if input == "exit" || input == "quit" {
			break
		}
		if input == "/compact" {
			handleRunError(console, runWithCancel(ag.Compact))
			continue
		}
		if input == "/usage" {
			console.PrintUsage(llm.Usage{}, ag.TotalUsage())
			continue
		}
		if input == "/undo" {
			items, err := ag.Undo()
			if err != nil {
				console.PrintInfo("[Undo] " + err.Error())
			} else {
				for _, item := range items {
					console.PrintInfo("[Undo] " + item)
				}
			}
			continue
		}
		if input == "/sessions" {
			printSessions(console, st, sessionID)
			continue
		}
		if input == "/stats" {
			printStats(console, st, sessionID, ag.TotalUsage())
			continue
		}

		handleRunError(console, runWithCancel(func(ctx context.Context) error {
			return ag.RunTurn(ctx, input)
		}))
	}
	return 0
}

// newSessionID 生成人类可读且不易碰撞的会话 ID，格式如 sess-20261215-091500-a3f1。
func newSessionID() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("sess-%s-%s", time.Now().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// printSessions 打印最近的历史会话列表，标记当前所在会话。
func printSessions(console *ui.Console, st *store.Store, currentID string) {
	list, err := st.ListSessions(20)
	if err != nil {
		console.PrintError(err)
		return
	}
	if len(list) == 0 {
		console.PrintInfo("[Sessions] 暂无历史会话")
		return
	}
	for _, item := range list {
		marker := "  "
		if item.ID == currentID {
			marker = "* "
		}
		title := item.Title
		if title == "" {
			title = "(未命名)"
		}
		console.PrintInfo(fmt.Sprintf("%s%s | %s | %d tokens | %s",
			marker, item.ID, title, item.TotalTokens, item.UpdatedAt.Local().Format("2006-01-02 15:04")))
	}
}

// printStats 打印当前会话的 Token 消耗以及当前会话 / 全局历史的工具调用统计。
func printStats(console *ui.Console, st *store.Store, sessionID string, usage llm.Usage) {
	console.PrintUsage(llm.Usage{}, usage)

	curStats, err := st.GetToolStats(sessionID)
	if err != nil {
		console.PrintError(err)
		return
	}
	printToolStats(console, "当前会话工具统计", curStats)

	allStats, err := st.GetToolStats("")
	if err != nil {
		console.PrintError(err)
		return
	}
	printToolStats(console, "全局历史工具统计", allStats)
}

// printToolStats 格式化打印一组工具调用统计列表。
func printToolStats(console *ui.Console, header string, stats []store.ToolStat) {
	console.PrintInfo("[" + header + "]")
	if len(stats) == 0 {
		console.PrintInfo("  (暂无工具调用记录)")
		return
	}
	for _, st := range stats {
		console.PrintInfo(fmt.Sprintf("  %-14s 调用 %3d 次 | 失败 %2d 次 | 平均耗时 %.1f ms",
			st.ToolName, st.CallCount, st.ErrorCount, st.AvgDurationMs))
	}
}

// runWithCancel 为单次执行创建可被 Ctrl+C (os.Interrupt) 取消的 Context。
// 执行结束后通过 defer stop() 注销信号监听，这样空闲等待输入时按 Ctrl+C 仍会正常退出程序。
func runWithCancel(fn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	return fn(ctx)
}

// handleRunError 统一处理执行结果：区分“用户主动取消”、“达到最大步数限制”和真正的运行错误。
func handleRunError(console *ui.Console, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		console.PrintInfo("\n[已取消] 本轮操作已中断")
		return
	}
	if errors.Is(err, agent.ErrMaxStepsReached) {
		console.PrintInfo("\n[提示] 达到最大步数限制，已停止")
		return
	}
	console.PrintError(err)
}
