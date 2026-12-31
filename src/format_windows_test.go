package main

import "testing"

func TestAbbreviatePathBackslashes(t *testing.T) {
	const project, home = `C:\Users\t\Workspace\repo`, `C:\Users\t`
	tests := []struct {
		name     string
		cwd      string
		worktree string
		want     string
	}{
		{"project root", project, "", "repo"},
		{"project subdirectory", project + `\src\pkg`, "", "repo/src/pkg"},
		{"sibling sharing the project prefix", project + `2`, "", "~/W/repo2"},
		{"outside home", `D:\work\app\src`, "", "D/w/a/src"},
		{"linked worktree", project + `\.worktrees\wt\api`, "wt", "repo/api"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AbbreviatePathForWorktree(tt.cwd, project, home, tt.worktree); got != tt.want {
				t.Errorf("AbbreviatePathForWorktree(%q) = %q, want %q", tt.cwd, got, tt.want)
			}
		})
	}
}
