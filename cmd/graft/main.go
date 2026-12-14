package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"Graft/internal/agent"
	"Graft/internal/llm"
	"Graft/internal/tools"
	"Graft/internal/ui"
)

func main() {
	loadDotEnv(".env")

	apiKey := os.Getenv("GRAFT_API_KEY")
	if apiKey == "" {
		fmt.Println("GRAFT_API_KEY 为空，请先在 .env 或环境变量中填写")
		return
	}

	provider := llm.NewOpenAIClient(apiKey, os.Getenv("GRAFT_BASE_URL"), os.Getenv("GRAFT_MODEL"))
	registry := tools.NewDefaultRegistry()
	console := ui.NewConsole()
	ag := agent.New(provider, registry, console)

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

		handleRunError(console, runWithCancel(func(ctx context.Context) error {
			return ag.RunTurn(ctx, input)
		}))
	}
}

// runWithCancel 为单次执行创建可被 Ctrl+C (os.Interrupt) 取消的 Context。
// 执行结束后通过 defer stop() 注销信号监听，这样空闲等待输入时按 Ctrl+C 仍会正常退出程序。
func runWithCancel(fn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	return fn(ctx)
}

// handleRunError 统一处理执行结果：区分“用户主动取消”和真正的运行错误。
func handleRunError(console *ui.Console, err error) {
	if err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		console.PrintInfo("\n[已取消] 本轮操作已中断")
		return
	}
	console.PrintError(err)
}
