package main

import (
	"os"
	"time"
)

func main() {
	stdin, err := ParseStdin(os.Stdin)
	if err != nil {
		os.Exit(0) // silent failure
	}

	cacheDir := os.Getenv("CLAUDE_CODE_TMPDIR")
	if cacheDir == "" {
		cacheDir = os.TempDir()
	}

	git := GetGitStatus(stdin.Workspace.ProjectDir, cacheDir)
	compactCfg := DefaultCompactConfig(os.Getenv("HOME"), stdin.Workspace.ProjectDir, stdin.Model.ID)
	compactCfg.ClaudeVersion = stdin.Version
	compactCfg.UsedPercentage = stdin.ContextWindow.UsedPercentage
	compactCfg.TotalInputTokens = stdin.ContextWindow.TotalInputTokens
	compact := GetCompactThreshold(stdin.ContextWindow.ContextWindowSize, compactCfg)

	Render(os.Stdout, stdin, git, compact, renderOptions{
		width: contentWidth(os.Getenv("COLUMNS")),
		home:  os.Getenv("HOME"),
		now:   time.Now(),
	})
}
