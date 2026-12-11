package main

import (
	"fmt"
	"os"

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
			if err := ag.Compact(); err != nil {
				console.PrintError(err)
			}
			continue
		}
		if input == "/usage" {
			console.PrintUsage(llm.Usage{}, ag.TotalUsage())
			continue
		}

		if err := ag.RunTurn(input); err != nil {
			console.PrintError(err)
		}
	}
}
