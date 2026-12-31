package main

import "testing"

func TestAbbreviatePathBackslashes(t *testing.T) {
	const project, home = `C:\Users\t\Workspace\repo`, `C:\Users\t`
	tests := []struct {
		name       string
		cwd        string
		projectDir string
		worktree   string
		want       string
	}{
		{"project root", project, project, "", "repo"},
		{"project subdirectory", project + `\src\pkg`, project, "", "repo/src/pkg"},
		{"sibling sharing the project prefix", project + `2`, project, "", "~/W/repo2"},
		{"outside home", `D:\work\app\src`, project, "", "D/w/a/src"},
		{"linked worktree", project + `\.worktrees\wt\api`, project, "wt", "repo/api"},
		{"claude worktree with repo projectDir", project + `\.claude\worktrees\wt\pkg`, project, "wt", "repo/pkg"},
		{"claude worktree with worktree projectDir", project + `\.claude\worktrees\wt\pkg`, project + `\.claude\worktrees\wt`, "wt", "repo/pkg"},
		{"claude worktree root with worktree projectDir", project + `\.claude\worktrees\wt`, project + `\.claude\worktrees\wt`, "wt", "repo"},
		{"mixed separators inside project", `C:/Users\t/Workspace\repo/src\pkg`, project, "", "repo/src/pkg"},
		{"mixed separators outside home", `D:\work/app\src`, project, "", "D/w/a/src"},
		{"drive-root project root", `C:\`, `C:\`, "", "/"},
		{"drive-root project subdirectory", `C:\foo\bar`, `C:\`, "", "/foo/bar"},
		{"drive-root worktree root", `C:\.worktrees\wt`, `C:\.worktrees\wt`, "wt", "/"},
		{"drive-root worktree subdirectory", `C:\.worktrees\wt\api`, `C:\.worktrees\wt`, "wt", "/api"},
		{"drive-root claude worktree subdirectory", `C:\.claude\worktrees\wt\api`, `C:\.claude\worktrees\wt`, "wt", "/api"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := AbbreviatePathForWorktree(tt.cwd, tt.projectDir, home, tt.worktree); got != tt.want {
				t.Errorf("AbbreviatePathForWorktree(%q, %q, %q, %q) = %q, want %q", tt.cwd, tt.projectDir, home, tt.worktree, got, tt.want)
			}
		})
	}
}
