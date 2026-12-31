package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var ansiRE = regexp.MustCompile("\x1b\\[[0-9;]*m")

// stripANSI removes ANSI escape sequences from a string for testing.
func stripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

// testNow is the fixed clock for every render test.
var testNow = time.Date(2026, 11, 26, 11, 19, 0, 0, time.UTC)

// renderAt renders at a terminal width of cols columns (content = cols − 4)
// and returns the raw output and its two ANSI-stripped rows.
func renderAt(t *testing.T, stdin *StdinData, git *GitStatus, compact CompactInfo, cols int) (raw, row1, row2 string) {
	t.Helper()
	var buf bytes.Buffer
	Render(&buf, stdin, git, compact, renderOptions{width: max(cols-4, 1), home: "/home/u", now: testNow})
	raw = buf.String()
	lines := strings.Split(stripANSI(raw), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected exactly 2 rows, got %d: %q", len(lines), stripANSI(raw))
	}
	return raw, lines[0], lines[1]
}

func resetIn(d time.Duration) *float64 {
	return ptrFloat64(float64(testNow.Add(d).Unix()))
}

// mockupStdin mirrors a standard titled Opus 5.5 1M session.
func mockupStdin() *StdinData {
	return &StdinData{
		SessionName: "uplift",
		CWD:         "/r/laima/local",
		Workspace:   WorkspaceInfo{CurrentDir: "/r/laima/local", ProjectDir: "/r/laima"},
		Model:       ModelInfo{ID: "claude-opus-5-5"},
		Effort:      &EffortInfo{Level: "high"},
		ContextWindow: ContextInfo{
			UsedPercentage:    ptrFloat64(32),
			TotalInputTokens:  316000,
			ContextWindowSize: 1000000,
		},
		Cost: CostInfo{TotalCostUSD: 26, TotalDurationMs: 11340000},
		RateLimits: &RateLimits{
			FiveHour: &RateLimitWindow{UsedPercentage: ptrFloat64(22), ResetsAt: resetIn(14099 * time.Second)},
			SevenDay: &RateLimitWindow{UsedPercentage: ptrFloat64(11), ResetsAt: resetIn(577440 * time.Second)},
		},
	}
}

var (
	mockupCompact = CompactInfo{
		Enabled:         true,
		Window:          1000000,
		ThresholdTokens: 967000,
		ThresholdPct:    96,
		WarnBefore:      20000,
	}
	capped400kCompact = CompactInfo{
		Enabled:         true,
		Window:          400000,
		Capped:          true,
		ThresholdTokens: 367000,
		ThresholdPct:    91,
		WarnBefore:      20000,
	}
)

// --- mockups ---

func TestRenderMockups(t *testing.T) {
	tests := []struct {
		cols       int
		row1, row2 string
	}{
		{100,
			"Opus 5.5·high   laima/local main   uplift",
			"━━━──────┆ 32% 316k/1m   5h 22% 3h54m  7d 11% 6d16h   ~$26 3h9m"},
		{48,
			"Opus 5.5·high  laima/local main  uplift",
			"32% 316k/1m  5h 22% 3h54m  7d 11% 6d16h"},
	}
	for _, tt := range tests {
		_, row1, row2 := renderAt(t, mockupStdin(), &GitStatus{Branch: "main"}, mockupCompact, tt.cols)
		if row1 != tt.row1 {
			t.Errorf("cols=%d row1:\n got %q\nwant %q", tt.cols, row1, tt.row1)
		}
		if row2 != tt.row2 {
			t.Errorf("cols=%d row2:\n got %q\nwant %q", tt.cols, row2, tt.row2)
		}
	}
}

func TestRenderCappedWorktreeScenario(t *testing.T) {
	s := &StdinData{
		SessionName: "Brief-builder ranks",
		CWD:         "/Users/t/Workspace/addon-radar/.worktrees/2026-11-27-long-period-ranks-pr2",
		Workspace: WorkspaceInfo{
			CurrentDir:  "/Users/t/Workspace/addon-radar/.worktrees/2026-11-27-long-period-ranks-pr2",
			ProjectDir:  "/Users/t/Workspace/addon-radar",
			GitWorktree: "2026-11-27-long-period-ranks-pr2",
		},
		Model:  ModelInfo{ID: "claude-opus-5-5"},
		Effort: &EffortInfo{Level: "xhigh"},
		ContextWindow: ContextInfo{
			UsedPercentage:    ptrFloat64(27),
			TotalInputTokens:  271000,
			ContextWindowSize: 1000000,
		},
		Cost: CostInfo{TotalCostUSD: 6.43, TotalDurationMs: 660000},
		RateLimits: &RateLimits{
			FiveHour: &RateLimitWindow{UsedPercentage: ptrFloat64(57), ResetsAt: resetIn(2*time.Hour + 51*time.Minute + 30*time.Second)},
			SevenDay: &RateLimitWindow{UsedPercentage: ptrFloat64(84), ResetsAt: resetIn(9*time.Hour + 1*time.Minute + 30*time.Second)},
		},
	}
	_, row1, row2 := renderAt(t, s, &GitStatus{Branch: "main"}, capped400kCompact, 100)
	wantRow1 := "Opus 5.5·xhigh   addon-radar main wt/2026-11-27-long-period-ranks-pr2   Brief-builder ranks"
	wantRow2 := "━━━━━━━──┆ 68% 271k/400k↻   5h 57% 2h51m  7d 84% 9h1m   ~$6.43 11m"
	if row1 != wantRow1 {
		t.Errorf("row1:\n got %q\nwant %q", row1, wantRow1)
	}
	if row2 != wantRow2 {
		t.Errorf("row2:\n got %q\nwant %q", row2, wantRow2)
	}
}

// --- width budget across sizes ---

// richStdin carries every optional field, to stress fitting.
func richStdin() *StdinData {
	s := mockupStdin()
	s.SessionName = "статус 🧑‍💻 uplift with a long title"
	s.Agent = AgentInfo{Name: "reviewer"}
	s.FastMode = true
	s.Thinking = &ThinkingInfo{Enabled: false}
	s.Worktree = &WorktreeInfo{Name: "feature-statusline-b"}
	s.PR = &PRInfo{Number: 1234, ReviewState: "pending", Kind: "mr"}
	s.ContextWindow.UsedPercentage = ptrFloat64(97)
	s.ContextWindow.TotalInputTokens = 970000
	return s
}

func richGit() *GitStatus {
	return &GitStatus{Branch: "feature/statusline-uplift-b", Added: 1, Modified: 2, Deleted: 3, Ahead: 4, Behind: 5}
}

var (
	colorRE = regexp.MustCompile("\x1b\\[38;5;[0-9]+m[^\x1b]*\x1b\\[0m")
)

// checkRow asserts a row fits its budget, has no leading/trailing spaces, and
// that every color is reset before the next starts.
func checkRow(t *testing.T, label, raw, plain string, budget int) {
	t.Helper()
	if w := cellWidth(plain); w > budget {
		t.Errorf("%s: %d cells over budget %d: %q", label, w, budget, plain)
	}
	if plain == "" {
		t.Errorf("%s: empty row", label)
	}
	if strings.HasPrefix(plain, " ") || strings.HasSuffix(plain, " ") {
		t.Errorf("%s: leading/trailing space: %q", label, plain)
	}
	if rest := colorRE.ReplaceAllString(raw, ""); strings.Contains(rest, "\x1b") {
		t.Errorf("%s: unbalanced ANSI codes: %q", label, raw)
	}
}

func TestRenderFitsEveryWidth(t *testing.T) {
	cases := []struct {
		name    string
		stdin   func() *StdinData
		git     *GitStatus
		compact CompactInfo
	}{
		{"mockup", mockupStdin, &GitStatus{Branch: "main"}, mockupCompact},
		{"rich, crossed threshold", richStdin, richGit(), mockupCompact},
		{"minimal", func() *StdinData { return &StdinData{} }, nil, CompactInfo{}},
	}
	for _, c := range cases {
		for _, cols := range []int{1, 4, 5, 6, 10, 24, 32, 48, 60, 76, 80, 100, 200} {
			raw, row1, row2 := renderAt(t, c.stdin(), c.git, c.compact, cols)
			rows := strings.Split(raw, "\n")
			budget := max(cols-4, 1)
			checkRow(t, c.name+" row1", rows[0], row1, budget)
			checkRow(t, c.name+" row2", rows[1], row2, budget)
		}
	}
}

func TestRenderRichRows(t *testing.T) {
	tests := []struct {
		cols       int
		row1, row2 string
	}{
		{200,
			"Opus 5.5⚡∅·high [reviewer]   laima/local feature/statusline-uplift-b wt/feature-statusline-b +1 ~2 -3 ↑4 ↓5 !1234⏳   статус 🧑‍💻 uplift with a long title",
			"━━━━━━━━━━ 97% 970k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h   ~$26 3h9m"},
		{100,
			"Opus 5.5⚡∅·high   laima/local …statusline-uplift-b wt/feature-statusline-b   статус 🧑‍💻 uplif…",
			"━━━━━━━━━━ 97% 970k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h   ~$26 3h9m"},
		{48,
			"Opus 5.5⚡∅  wt/…tatusline-b  статус 🧑‍💻 u…",
			"97% 970k/1m ↻ compact!  5h 22% 3h54m  7d 11%"},
		{32,
			"Opus 5.5⚡∅  статус 🧑‍💻 u…",
			"97% ↻!  5h 22% 3h54m  7d 11%"},
		{24,
			"Opus 5.5⚡∅  статус…",
			"97% ↻!  5h 22% 3h54m"},
		{10,
			"стату…",
			"97% ↻!"},
		{5, "…", "!"},
	}
	for _, tt := range tests {
		_, row1, row2 := renderAt(t, richStdin(), richGit(), mockupCompact, tt.cols)
		if row1 != tt.row1 {
			t.Errorf("cols=%d row1:\n got %q\nwant %q", tt.cols, row1, tt.row1)
		}
		if row2 != tt.row2 {
			t.Errorf("cols=%d row2:\n got %q\nwant %q", tt.cols, row2, tt.row2)
		}
	}
}

// --- color tests ---

func TestPctLevel(t *testing.T) {
	tests := []struct {
		name string
		pct  int
		want string
	}{
		{"0% green", 0, cOK},
		{"50% green", 50, cOK},
		{"51% yellow", 51, cWarn},
		{"75% yellow", 75, cWarn},
		{"76% orange", 76, cHigh},
		{"90% orange", 90, cHigh},
		{"91% red", 91, cCrit},
		{"100% red", 100, cCrit},
	}
	for _, tt := range tests {
		if got := levelColor[pctLevel(tt.pct)]; got != tt.want {
			t.Errorf("pctLevel(%d) [%s] color = %q, want %q", tt.pct, tt.name, got, tt.want)
		}
	}
}

func TestContextColor(t *testing.T) {
	tests := []struct {
		name   string
		pct    int
		tokens int
		want   string
	}{
		{"200k 42% (84k)", 42, 84000, cOK},
		{"200k 60% (120k)", 60, 120000, cWarn},
		{"200k 76% (152k)", 76, 152000, cHigh},
		{"200k 95% (190k)", 95, 190000, cCrit},
		{"1M 10% (100k)", 10, 100000, cOK},
		{"1M 15% (150k)", 15, 150000, cOK},
		{"1M 20% (200k)", 20, 200000, cWarn},
		{"1M 30% (300k)", 30, 300000, cWarn},
		{"1M 35% (350k)", 35, 350000, cHigh},
		{"1M 42% (420k)", 42, 420000, cCrit},
		{"1M 96% (960k)", 96, 960000, cCrit},
	}
	for _, tt := range tests {
		if got := contextColor(tt.pct, tt.tokens); got != tt.want {
			t.Errorf("%s: contextColor(%d, %d) = %q, want %q", tt.name, tt.pct, tt.tokens, got, tt.want)
		}
	}
}

func TestUsageColor(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	h := time.Hour
	tests := []struct {
		name     string
		used     int
		window   int
		resetsIn time.Duration
		want     string
	}{
		{"no reset time falls back to raw bands (42%)", 42, fiveHourWindowSecs, 0, cOK},
		{"no reset time falls back to raw bands (80%)", 80, fiveHourWindowSecs, 0, cHigh},
		{"40% used, half the window elapsed → projected 80%", 40, fiveHourWindowSecs, 150 * time.Minute, cOK},
		{"45% used, half elapsed → projected 90%", 45, fiveHourWindowSecs, 150 * time.Minute, cWarn},
		{"55% used, half elapsed → projected 110%", 55, fiveHourWindowSecs, 150 * time.Minute, cHigh},
		{"40% used, 1h elapsed → projected 160% but raw band green, capped at yellow", 40, fiveHourWindowSecs, 4 * h, cWarn},
		{"70% used, 1h elapsed → projected 280%, raw band yellow, capped at orange", 70, fiveHourWindowSecs, 4 * h, cHigh},
		{"80% used, 20 minutes left → projected ~86%, floor to orange", 80, fiveHourWindowSecs, 20 * time.Minute, cHigh},
		{"92% used, 5 minutes left → red floor", 92, fiveHourWindowSecs, 5 * time.Minute, cCrit},
		{"10% used, 2 minutes in → elapsed clamped to 25%, projected 40% → green", 10, fiveHourWindowSecs, 5*h - 2*time.Minute, cOK},
		{"24% used, 2 minutes in → elapsed clamped to 25%, projected 96% → yellow", 24, fiveHourWindowSecs, 5*h - 2*time.Minute, cWarn},
		{"3% used, 2 minutes in → projected 12% → green", 3, fiveHourWindowSecs, 5*h - 2*time.Minute, cOK},
		{"7d: 30% used, 3 days elapsed → projected 70%", 30, sevenDayWindowSecs, 4 * 24 * h, cOK},
		{"7d: 60% used, 3 days elapsed → projected 140%, raw band yellow, capped at orange", 60, sevenDayWindowSecs, 4 * 24 * h, cHigh},
		{"7d: 80% used, 3 days elapsed → projected 187%, raw band orange → red", 80, sevenDayWindowSecs, 4 * 24 * h, cCrit},
		{"reset time in the past → elapsed clamped to full window, projected 70% → green", 70, fiveHourWindowSecs, -10 * time.Minute, cOK},
	}
	for _, tt := range tests {
		var resetsAt time.Time
		if tt.resetsIn != 0 {
			resetsAt = now.Add(tt.resetsIn)
		}
		if got := usageColor(tt.used, tt.window, resetsAt, now); got != tt.want {
			t.Errorf("%s: usageColor(%d) = %q, want %q", tt.name, tt.used, got, tt.want)
		}
	}
}

func TestEffortColor(t *testing.T) {
	tests := []struct {
		level string
		want  string
	}{
		{"low", cDim},
		{"medium", cSoft},
		{"high", cWarn},
		{"xhigh", cHigh},
		{"max", cCrit},
		{"auto", cAccent},
		{"future-tier", cDim},
		{"", cDim},
	}
	for _, tt := range tests {
		got := effortColor(tt.level)
		if got != tt.want {
			t.Errorf("effortColor(%q) = %q, want %q", tt.level, got, tt.want)
		}
	}
}

// --- layout helpers ---

func TestContentWidth(t *testing.T) {
	tests := []struct {
		columns string
		want    int
	}{
		{"", 76}, {"abc", 76}, {"0", 76}, {"-3", 76}, {"1", 1}, {"4", 1}, {"5", 1},
		{"48", 44}, {" 48 ", 44}, {"100", 96}, {"96", 92},
	}
	for _, tt := range tests {
		if got := contentWidth(tt.columns); got != tt.want {
			t.Errorf("contentWidth(%q) = %d, want %d", tt.columns, got, tt.want)
		}
	}
}

func TestCleanLabel(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain", "uplift", "uplift"},
		{"escape sequence neutralized", "a\x1b[2Jb", "a [2Jb"},
		{"newlines and tabs collapse", "  one\n\ttwo  ", "one two"},
		{"bidi override removed", "\u202Eevil\u202C", "evil"},
		{"bidi isolate removed", "a\u2066b\u2069", "ab"},
		{"invalid UTF-8 replaced", "a\xffb", "a\uFFFDb"},
		{"C1 control", "a\u0085b", "a b"},
		{"combining mark kept", "cafe\u0301", "cafe\u0301"},
		{"emoji ZWJ kept", "👩\u200D💻", "👩\u200D💻"},
		{"CJK kept", "漢字", "漢字"},
		{"only invisible", "\u202E \x07", ""},
		{"zero-width only", "\u200B\u2060\uFEFF", ""},
		{"zero-width words around a space", "\u200B \u2060", ""},
		{"zero-width word between visible ones is harmless", "a \u200B b", "a \u200B b"},
		{"lone modifier beside text is kept", "foo 🏻", "foo 🏻"},
		{"lone combining mark", "\u0301", ""},
	}
	for _, tt := range tests {
		if got := cleanLabel(tt.in); got != tt.want {
			t.Errorf("%s: cleanLabel(%q) = %q, want %q", tt.name, tt.in, got, tt.want)
		}
	}
}

func TestClipText(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		width    int
		keepTail bool
		want     string
	}{
		{"fits", "main", 4, false, "main"},
		{"head", "feature/one", 5, false, "feat…"},
		{"tail", "feature/one", 5, true, "…/one"},
		{"CJK head", "漢字漢字", 5, false, "漢字…"},
		{"CJK tail", "漢字漢字", 6, true, "…漢字"},
		{"CJK no half cell", "漢字漢字", 2, false, "…"},
		{"combining marks stay attached", "e\u0301e\u0301e\u0301e\u0301", 3, false, "e\u0301e\u0301…"},
		{"emoji ZWJ sequence stays whole", "👩\u200D💻👩\u200D💻", 3, false, "👩\u200D💻…"},
		{"no space before the ellipsis", "uplift QA 标题", 12, false, "uplift QA…"},
		{"no space after the ellipsis", "a b", 2, true, "…b"},
		{"space carrying a combining mark is kept whole", "abcd \u0301x", 3, true, "… \u0301x"},
		{"one cell", "abc", 1, false, "…"},
		{"zero cells", "abc", 0, false, ""},
	}
	for _, tt := range tests {
		got := clipText(tt.in, tt.width, tt.keepTail)
		if got != tt.want {
			t.Errorf("%s: clipText(%q, %d, %v) = %q, want %q", tt.name, tt.in, tt.width, tt.keepTail, got, tt.want)
		}
		if w := cellWidth(got); w > tt.width {
			t.Errorf("%s: %q is %d cells, over %d", tt.name, got, w, tt.width)
		}
	}
}

func TestClipSpansKeepsCrossSpanGraphemeWhole(t *testing.T) {
	spans := []span{{"\u2764", cWhite}, {"\uFE0Fabcdef", cSoft}}
	got := clipSpans(spans, 2)
	if w := spansWidth(got); w > 2 {
		t.Errorf("clipSpans = %q, %d cells over 2", plainText(got), w)
	}
	if plainText(got) != "…" {
		t.Errorf("clipSpans = %q, want the emoji dropped whole", plainText(got))
	}
}

// --- row 1: identity ---

func TestRenderTitle(t *testing.T) {
	s := mockupStdin()
	s.SessionName = "evil\x1b[2J\u202Etitle"
	raw, row1, _ := renderAt(t, s, nil, CompactInfo{}, 100)
	if strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\u202E") {
		t.Errorf("title control characters reached the terminal: %q", raw)
	}
	if !strings.HasSuffix(row1, "   evil [2Jtitle") {
		t.Errorf("sanitized title should trail row1, got %q", row1)
	}

	for _, invisible := range []string{"\u202E \x07", "\u200B", "\u0301", "\u200B \u2060"} {
		s.SessionName = invisible
		_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100)
		if row1 != "Opus 5.5·high   laima/local" {
			t.Errorf("title %q has no visible cells and should be absent, got %q", invisible, row1)
		}
	}
	if _, row1, _ = renderAt(t, &StdinData{SessionName: "\u200D"}, nil, CompactInfo{}, 100); row1 != "Model —" {
		t.Errorf("an invisible title alone should leave the Model — fallback, got %q", row1)
	}

	s.SessionName = ""
	_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 48)
	if row1 != "Opus 5.5·high  laima/local" {
		t.Errorf("untitled row1 = %q", row1)
	}
}

func TestRenderDirectorySource(t *testing.T) {
	s := &StdinData{CWD: "/r/laima/old", Workspace: WorkspaceInfo{CurrentDir: "/r/laima/new", ProjectDir: "/r/laima"}}
	if _, row1, _ := renderAt(t, s, nil, CompactInfo{}, 100); row1 != "laima/new" {
		t.Errorf("workspace.current_dir should win over cwd, got %q", row1)
	}
	s.Workspace.CurrentDir = ""
	if _, row1, _ := renderAt(t, s, nil, CompactInfo{}, 100); row1 != "laima/old" {
		t.Errorf("cwd is the fallback, got %q", row1)
	}
}

func TestRenderSharedPrefixBranchesStayDistinct(t *testing.T) {
	rows := map[string]bool{}
	for _, branch := range []string{"feature/statusline-uplift-a", "feature/statusline-uplift-b"} {
		s := mockupStdin()
		s.SessionName = ""
		for _, cols := range []int{48, 32} {
			_, row1, _ := renderAt(t, s, &GitStatus{Branch: branch}, CompactInfo{}, cols)
			if !strings.Contains(row1, branch[len(branch)-2:]) {
				t.Errorf("cols=%d: branch suffix lost: %q", cols, row1)
			}
			rows[row1] = true
		}
	}
	if len(rows) != 4 {
		t.Errorf("expected 4 distinct rows, got %v", rows)
	}
}

func TestRenderWorktree(t *testing.T) {
	s := &StdinData{
		Model:     ModelInfo{ID: "claude-opus-4-6"},
		CWD:       "/path/to/repo/.claude/worktrees/my-feature",
		Workspace: WorkspaceInfo{ProjectDir: "/path/to/repo/.claude/worktrees/my-feature", GitWorktree: "other-name"},
		Worktree:  &WorktreeInfo{Name: "my-feature"},
	}
	// Auto-generated branch "worktree-my-feature" is suppressed; repo name is recovered cleanly.
	_, row1, _ := renderAt(t, s, &GitStatus{Branch: "worktree-my-feature"}, CompactInfo{}, 100)
	if row1 != "Opus 4.6   repo wt/my-feature" {
		t.Errorf("worktree.name should win and deduplicate path/branch, got %q", row1)
	}

	// Custom branch stays alongside worktree.
	s.Worktree = nil
	s.CWD = "/path/to/repo/.worktrees/other-name"
	s.Workspace.ProjectDir = "/path/to/repo"
	_, row1, _ = renderAt(t, s, &GitStatus{Branch: "main"}, CompactInfo{}, 100)
	if row1 != "Opus 4.6   repo main wt/other-name" {
		t.Errorf("should fall back to workspace.git_worktree and collapse .worktrees path, got %q", row1)
	}

	// Git lookup failed: the worktree still shows, the PR badge doesn't.
	s.PR = &PRInfo{Number: 9}
	_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100)
	if row1 != "Opus 4.6   repo wt/other-name" {
		t.Errorf("worktree without Git = %q", row1)
	}
}

func TestRenderGitAndPR(t *testing.T) {
	s := &StdinData{
		Model: ModelInfo{ID: "claude-fable-5[1m]"},
		Agent: AgentInfo{Name: "reviewer"},
		PR:    &PRInfo{Number: 1234, ReviewState: "pending"},
	}
	git := &GitStatus{Branch: "main", Modified: 2, Ahead: 1}
	_, row1, _ := renderAt(t, s, git, CompactInfo{}, 100)
	if row1 != "Fable 5 [reviewer]   main ~2 ↑1 #1234⏳" {
		t.Errorf("wide row1 = %q", row1)
	}
	// Compact starts without file counts or agent.
	_, row1, _ = renderAt(t, s, git, CompactInfo{}, 48)
	if row1 != "Fable 5  main ↑1 #1234⏳" {
		t.Errorf("compact row1 = %q", row1)
	}

	s.PR = &PRInfo{Number: 42, ReviewState: "approved", Kind: "mr"}
	if _, row1, _ = renderAt(t, s, git, CompactInfo{}, 100); !strings.Contains(row1, "main ~2 ↑1 !42✓") {
		t.Errorf("merge request badge missing: %q", row1)
	}
	if _, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100); strings.Contains(row1, "42") {
		t.Errorf("PR badge needs a resolved branch: %q", row1)
	}
}

func TestRenderIdentityDropOrder(t *testing.T) {
	s := &StdinData{
		SessionName: "title",
		Model:       ModelInfo{ID: "claude-opus-5-5"},
		Effort:      &EffortInfo{Level: "max"},
		Agent:       AgentInfo{Name: "agent"},
		CWD:         "/r/repo/sub",
		Workspace:   WorkspaceInfo{ProjectDir: "/r/repo"},
		PR:          &PRInfo{Number: 7, ReviewState: "draft"},
	}
	git := &GitStatus{Branch: "topic", Added: 1, Ahead: 2}
	steps := []string{
		"Opus 5.5·max [agent]   repo/sub topic +1 ↑2 #7◌   title",
		"Opus 5.5·max   repo/sub topic +1 ↑2 #7◌   title",
		"Opus 5.5·max   repo/sub topic ↑2 #7◌   title",
		"Opus 5.5·max   repo/sub topic #7◌   title",
		"Opus 5.5·max   repo/sub topic   title",
		"Opus 5.5   repo/sub topic   title",
		"Opus 5.5   topic   title",
		"Opus 5.5   title",
	}
	for _, want := range steps {
		w := cellWidth(want)
		got := plainText(newIdentityRow(s, git, "").fit(w, true))
		if got != want {
			t.Errorf("width %d:\n got %q\nwant %q", w, got, want)
		}
	}
}

func TestRenderTitledRowKeepsGit(t *testing.T) {
	s := &StdinData{
		SessionName: "uplift",
		Model:       ModelInfo{ID: "claude-opus-5-5"},
		CWD:         "/r/repo/sub",
		Workspace:   WorkspaceInfo{ProjectDir: "/r/repo"},
	}
	git := &GitStatus{Branch: "feature/statusline-uplift-a"}
	tests := []struct {
		width int
		want  string
	}{
		{30, "Opus 5.5  …ne-uplift-a  uplift"}, // directory gone, branch at 12
		{29, "Opus 5.5  …e-uplift-a  uplift"},  // branch shrinks first
		{24, "Opus 5.5  …ift-a  uplift"},       // down to 6 cells
		{23, "Opus 5.5  uplift"},               // then git group gives way
	}
	for _, tt := range tests {
		if got := plainText(newIdentityRow(s, git, "").fit(tt.width, false)); got != tt.want {
			t.Errorf("width %d:\n got %q\nwant %q", tt.width, got, tt.want)
		}
	}

	// Long title shrinks after branch reaches its minimum.
	s.SessionName = "statusline uplift work"
	if got := plainText(newIdentityRow(s, git, "").fit(26, false)); got != "Opus 5.5  …ift-a  statusl…" {
		t.Errorf("long title at 26: got %q", got)
	}

	// Worktree keeps its wt/ prefix while it shrinks.
	s.SessionName = "uplift"
	s.Worktree = &WorktreeInfo{Name: "statusline-uplift-b"}
	for width, want := range map[int]string{
		27: "Opus 5.5  wt/…ift-b  uplift",
		32: "Opus 5.5  wt/…e-uplift-b  uplift",
		23: "Opus 5.5  uplift",
	} {
		if got := plainText(newIdentityRow(s, git, "").fit(width, false)); got != want {
			t.Errorf("worktree width %d:\n got %q\nwant %q", width, got, want)
		}
	}
}

func TestRenderMinimalIdentity(t *testing.T) {
	_, row1, row2 := renderAt(t, &StdinData{}, nil, CompactInfo{}, 100)
	if row1 != "Model —" || row2 != "────────── —" {
		t.Errorf("empty input rows = %q / %q", row1, row2)
	}
	if _, row1, _ = renderAt(t, &StdinData{}, nil, CompactInfo{}, 8); row1 != "Mod…" {
		t.Errorf("fallback should respect the width, got %q", row1)
	}
	s := &StdinData{Model: ModelInfo{ID: "claude-sonnet-5"}}
	if _, row1, _ = renderAt(t, s, nil, CompactInfo{}, 9); row1 != "Sonn…" {
		t.Errorf("model alone clips to budget, got %q", row1)
	}
	s.CWD = "/tmp"
	if _, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100); row1 != "Sonnet 5   /tmp" {
		t.Errorf("row1 = %q", row1)
	}
}

// --- model markers ---

func TestRenderModelMarkers(t *testing.T) {
	tests := []struct {
		name   string
		stdin  StdinData
		wide   string
		narrow string
	}{
		{"none", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}}, "Opus 4.7", "Opus 4.7"},
		{"thinking on is unmarked", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}, Effort: &EffortInfo{Level: "max"}, Thinking: &ThinkingInfo{Enabled: true}},
			"Opus 4.7·max", "Opus 4.7·max"},
		{"thinking off", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}, Effort: &EffortInfo{Level: "high"}, Thinking: &ThinkingInfo{Enabled: false}},
			"Opus 4.7∅·high", "Opus 4.7∅·high"},
		{"fast before thinking-off, effort, agent", StdinData{Model: ModelInfo{ID: "claude-opus-5"}, FastMode: true, Thinking: &ThinkingInfo{Enabled: false}, Effort: &EffortInfo{Level: "high"}, Agent: AgentInfo{Name: "reviewer"}},
			"Opus 5⚡∅·high [reviewer]", "Opus 5⚡∅·high"},
		{"unknown tier", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}, Effort: &EffortInfo{Level: "future-tier"}}, "Opus 4.7·future-tier", "Opus 4.7·future-tier"},
	}
	for _, tt := range tests {
		s := tt.stdin
		if _, row1, _ := renderAt(t, &s, nil, CompactInfo{}, 100); row1 != tt.wide {
			t.Errorf("%s wide: got %q want %q", tt.name, row1, tt.wide)
		}
		if _, row1, _ := renderAt(t, &s, nil, CompactInfo{}, 48); row1 != tt.narrow {
			t.Errorf("%s narrow: got %q want %q", tt.name, row1, tt.narrow)
		}
	}
}

func TestRenderMarkerColors(t *testing.T) {
	s := &StdinData{Model: ModelInfo{ID: "claude-opus-5"}, FastMode: true, Thinking: &ThinkingInfo{Enabled: false}, Effort: &EffortInfo{Level: "high"}}
	raw, _, _ := renderAt(t, s, nil, CompactInfo{}, 100)
	for _, want := range []string{cWhite + "Opus 5" + cReset, cWarn + "⚡" + cReset, cDim + "∅" + cReset, cWarn + "high" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("raw output missing %q: %q", want, raw)
		}
	}
	for level, color := range map[string]string{"auto": cAccent, "max": cCrit, "future-tier": cDim} {
		s.Effort.Level = level
		for _, cols := range []int{100, 48} {
			if raw, _, _ = renderAt(t, s, nil, CompactInfo{}, cols); !strings.Contains(raw, color+level+cReset) {
				t.Errorf("cols=%d: effort %q should be painted %q: %q", cols, level, color, raw)
			}
		}
	}
}

func TestPRBadge(t *testing.T) {
	tests := []struct {
		name string
		pr   *PRInfo
		want string
	}{
		{"nil PR", nil, ""},
		{"zero number", &PRInfo{Number: 0, ReviewState: "approved"}, ""},
		{"no review state", &PRInfo{Number: 42}, cDim + "#42" + cReset},
		{"approved", &PRInfo{Number: 42, ReviewState: "approved"}, cDim + "#42" + cReset + cGitAdd + "✓" + cReset},
		{"pending", &PRInfo{Number: 42, ReviewState: "pending"}, cDim + "#42" + cReset + cGitMod + "⏳" + cReset},
		{"changes requested", &PRInfo{Number: 42, ReviewState: "changes_requested"}, cDim + "#42" + cReset + cGitDel + "✗" + cReset},
		{"draft", &PRInfo{Number: 42, ReviewState: "draft"}, cDim + "#42" + cReset + cDim + "◌" + cReset},
		{"unknown state shows number only", &PRInfo{Number: 42, ReviewState: "future-state"}, cDim + "#42" + cReset},
		{"gitlab merge request uses ! prefix", &PRInfo{Number: 42, ReviewState: "approved", Kind: "mr"}, cDim + "!42" + cReset + cGitAdd + "✓" + cReset},
		{"unknown kind keeps # prefix", &PRInfo{Number: 42, Kind: "cr"}, cDim + "#42" + cReset},
	}
	for _, tt := range tests {
		var buf bytes.Buffer
		paintSpans(&buf, prBadge(tt.pr))
		if got := buf.String(); got != tt.want {
			t.Errorf("%s: prBadge(%+v) = %q, want %q", tt.name, tt.pr, got, tt.want)
		}
	}
}

// --- row 2: context ---

func TestBuildProgressBar(t *testing.T) {
	tests := []struct {
		name    string
		pct     int
		tickPct int
		warn    bool
		want    string
	}{
		{"empty without tick", 0, -1, false, "──────────"},
		{"27% with tick at 96%", 27, 96, false, "━━━──────┆"},
		{"55% with tick at 83%", 55, 83, false, "━━━━━━──┆─"},
		{"68% with tick at 91%", 68, 91, false, "━━━━━━━──┆"},
		{"95% past tick at 91%", 95, 91, true, "━━━━━━━━━━"},
		{"100% full", 100, 96, false, "━━━━━━━━━━"},
		{"clamped negative", -5, -1, false, "──────────"},
	}
	for _, tt := range tests {
		spans := buildProgressBar(tt.pct, 10, cOK, tt.tickPct, tt.warn)
		if got := plainText(spans); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestRenderContext(t *testing.T) {
	ctx := func(pct *float64, tokens, size int) *StdinData {
		return &StdinData{ContextWindow: ContextInfo{UsedPercentage: pct, TotalInputTokens: tokens, ContextWindowSize: size}}
	}
	uncapped200k := CompactInfo{Enabled: true, Window: 200000, ThresholdTokens: 167000, ThresholdPct: 83, WarnBefore: 20000}
	tests := []struct {
		name         string
		stdin        *StdinData
		compact      CompactInfo
		wide, narrow string
	}{
		{"below threshold (quiet tick only)", ctx(ptrFloat64(42), 84000, 200000), uncapped200k,
			"━━━━────┆─ 42% 84k/200k", "42% 84k/200k"},
		{"within 20k warning band", ctx(ptrFloat64(77), 154000, 200000), uncapped200k,
			"━━━━━━━━┆─ 77% 154k/200k ↻ 13k left", "77% 154k/200k ↻ 13k left"},
		{"crossed threshold", ctx(ptrFloat64(90), 180000, 200000), uncapped200k,
			"━━━━━━━━━─ 90% 180k/200k ↻ compact!", "90% 180k/200k ↻ compact!"},
		{"capped 400k on 1M scales bar & pct to 400k", ctx(ptrFloat64(27), 271000, 1000000), capped400kCompact,
			"━━━━━━━──┆ 68% 271k/400k↻", "68% 271k/400k↻"},
		{"capped 400k warning within 20k of 367k", ctx(ptrFloat64(35), 348000, 1000000), capped400kCompact,
			"━━━━━━━━━┆ 87% 348k/400k↻ ↻ 19k left", "87% 348k/400k↻ ↻ 19k left"},
		{"capped 400k crossed at 372k", ctx(ptrFloat64(37), 372000, 1000000), capped400kCompact,
			"━━━━━━━━━┆ 93% 372k/400k↻ ↻ compact!", "93% 372k/400k↻ ↻ compact!"},
		{"compaction disabled (no tick)", ctx(ptrFloat64(90), 180000, 200000), CompactInfo{},
			"━━━━━━━━━─ 90% 180k/200k", "90% 180k/200k"},
		{"before first response with compact enabled", ctx(nil, 0, 200000), uncapped200k,
			"────────┆─ —", "—"},
		{"before first response without compact", ctx(nil, 0, 200000), CompactInfo{},
			"────────── —", "—"},
		{"unknown window size", ctx(ptrFloat64(40), 80000, 0), CompactInfo{},
			"━━━━────── 40%", "40%"},
		{"real zero", ctx(ptrFloat64(0), 0, 200000), CompactInfo{},
			"────────── 0% 0/200k", "0% 0/200k"},
	}
	for _, tt := range tests {
		if _, _, row2 := renderAt(t, tt.stdin, nil, tt.compact, 100); row2 != tt.wide {
			t.Errorf("%s wide:\n got %q\nwant %q", tt.name, row2, tt.wide)
		}
		if _, _, row2 := renderAt(t, tt.stdin, nil, tt.compact, 48); row2 != tt.narrow {
			t.Errorf("%s narrow:\n got %q\nwant %q", tt.name, row2, tt.narrow)
		}
	}
}

func TestRenderContextColors(t *testing.T) {
	// 320k tokens on 1M uncapped is past 300k band → orange, while token pair stays dim.
	s := &StdinData{ContextWindow: ContextInfo{ContextWindowSize: 1000000, UsedPercentage: ptrFloat64(32), TotalInputTokens: 320000}}
	raw, _, _ := renderAt(t, s, nil, mockupCompact, 100)
	for _, want := range []string{cHigh + "━━━" + cReset, cHigh + "32%" + cReset, cDim + "320k/1m" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("raw output missing %q: %q", want, raw)
		}
	}

	// Crossed threshold forces critical coral-red on bar and pct + warn on compact alert.
	raw, _, _ = renderAt(t, s, nil, CompactInfo{Enabled: true, Window: 400000, Capped: true, ThresholdTokens: 300000, ThresholdPct: 75}, 100)
	for _, want := range []string{cCrit + "80%" + cReset, cWarn + "↻ compact!" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("crossed threshold missing %q: %q", want, raw)
		}
	}
}

func TestRenderV21358AutoCompactEndToEnd(t *testing.T) {
	for _, k := range []string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_MAX_OUTPUT_TOKENS", "DISABLE_AUTO_COMPACT", "DISABLE_COMPACT"} {
		t.Setenv(k, "")
	}
	tests := []struct {
		name         string
		modelID      string
		pct          float64
		tokens       int
		envWin       string
		settingsJSON string
		wantRow2     string
	}{
		{
			name:     "Opus 5.6 auto 200k/400k",
			modelID:  "claude-opus-5-6",
			pct:      50,
			tokens:   200000,
			wantRow2: "━━━━━────┆ 50% 200k/400k↻",
		},
		{
			name:     "Sonnet 5.6 auto near compact (355k/400k)",
			modelID:  "claude-sonnet-5-6",
			pct:      89,
			tokens:   355000,
			wantRow2: "━━━━━━━━━┆ 89% 355k/400k↻ ↻ 12k left",
		},
		{
			name:     "Opus 5.6 auto at compact (370k/400k)",
			modelID:  "claude-opus-5-6",
			pct:      93,
			tokens:   370000,
			wantRow2: "━━━━━━━━━┆ 93% 370k/400k↻ ↻ compact!",
		},
		{
			name:     "Opus 5.6 resumed >400k exception reconciles to 1m (450k/1m)",
			modelID:  "claude-opus-5-6",
			pct:      45,
			tokens:   450000,
			wantRow2: "━━━━━────┆ 45% 450k/1m",
		},
		{
			name:     "Opus 5.6 load-raised 600k window (450k/600k)",
			modelID:  "claude-opus-5-6",
			pct:      75,
			tokens:   450000,
			wantRow2: "━━━━━━━━─┆ 75% 450k/600k↻",
		},
		{
			name:     "CLAUDE_CODE_AUTO_COMPACT_WINDOW=500k override",
			modelID:  "claude-opus-5-6",
			pct:      50,
			tokens:   250000,
			envWin:   "500k",
			wantRow2: "━━━━━────┆ 50% 250k/500k↻",
		},
		{
			name:         "saved 400k + --autocompact 1M at 370k/37% (no false compact!)",
			modelID:      "claude-opus-5-6",
			pct:          37,
			tokens:       370000,
			settingsJSON: `{"autoCompactWindow": 400000}`,
			wantRow2:     "━━━━─────┆ 37% 370k/1m",
		},
		{
			name:         "saved 400k + --autocompact 1M at 946k/95%",
			modelID:      "claude-opus-5-6",
			pct:          95,
			tokens:       946000,
			settingsJSON: `{"autoCompactWindow": 400000}`,
			wantRow2:     "━━━━━━━━━━ 95% 946k/1m",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", tt.envWin)
			s := &StdinData{
				Version: "2.1.358",
				Model:   ModelInfo{ID: tt.modelID},
				ContextWindow: ContextInfo{
					UsedPercentage:    ptrFloat64(tt.pct),
					TotalInputTokens:  tt.tokens,
					ContextWindowSize: 1000000,
				},
			}
			cfg := CompactConfig{
				ModelID:          tt.modelID,
				ClaudeVersion:    s.Version,
				UsedPercentage:   s.ContextWindow.UsedPercentage,
				TotalInputTokens: s.ContextWindow.TotalInputTokens,
			}
			if tt.settingsJSON != "" {
				p := filepath.Join(t.TempDir(), "settings.json")
				if err := os.WriteFile(p, []byte(tt.settingsJSON), 0644); err != nil {
					t.Fatal(err)
				}
				cfg.SettingsPaths = []string{p}
			}
			compact := GetCompactThreshold(s.ContextWindow.ContextWindowSize, cfg)
			_, _, row2 := renderAt(t, s, nil, compact, 100)
			if row2 != tt.wantRow2 {
				t.Errorf("row2:\n got %q\nwant %q", row2, tt.wantRow2)
			}
		})
	}
}

// --- row 2: quota and session ---

func TestRenderQuota(t *testing.T) {
	win := func(pct *float64, reset *float64) *RateLimitWindow {
		return &RateLimitWindow{UsedPercentage: pct, ResetsAt: reset}
	}
	soon := resetIn(2*time.Hour + 30*time.Minute)
	tests := []struct {
		name         string
		rl           *RateLimits
		wide, narrow string
	}{
		{"absent", nil, "────────── —", "—"},
		{"both", &RateLimits{FiveHour: win(ptrFloat64(42), soon), SevenDay: win(ptrFloat64(15), resetIn(49*time.Hour))},
			"────────── —   5h 42% 2h30m  7d 15% 2d1h", "—  5h 42% 2h30m  7d 15% 2d1h"},
		{"one window", &RateLimits{SevenDay: win(ptrFloat64(11), resetIn(30*time.Minute))},
			"────────── —   7d 11% 30m", "—  7d 11% 30m"},
		{"null percentage omitted", &RateLimits{FiveHour: win(nil, soon), SevenDay: win(ptrFloat64(3), nil)},
			"────────── —   7d 3%", "—  7d 3%"},
		{"real zero shown", &RateLimits{FiveHour: win(ptrFloat64(0), soon)},
			"────────── —   5h 0% 2h30m", "—  5h 0% 2h30m"},
		{"out of range omitted", &RateLimits{FiveHour: win(ptrFloat64(150), soon), SevenDay: win(ptrFloat64(-1), soon)},
			"────────── —", "—"},
		{"reset equal to now omitted", &RateLimits{FiveHour: win(ptrFloat64(50), resetIn(0)), SevenDay: win(ptrFloat64(5), resetIn(-time.Minute))},
			"────────── —", "—"},
		{"reset half a second ahead is still active", &RateLimits{FiveHour: win(ptrFloat64(50), ptrFloat64(float64(testNow.Unix())+0.5))},
			"────────── —   5h 50% 0m", "—  5h 50% 0m"},
		{"invalid reset keeps percentage", &RateLimits{FiveHour: win(ptrFloat64(50), ptrFloat64(-1)), SevenDay: win(ptrFloat64(5), ptrFloat64(1e300))},
			"────────── —   5h 50%  7d 5%", "—  5h 50%  7d 5%"},
	}
	for _, tt := range tests {
		s := &StdinData{RateLimits: tt.rl}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 100); row2 != tt.wide {
			t.Errorf("%s wide:\n got %q\nwant %q", tt.name, row2, tt.wide)
		}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 48); row2 != tt.narrow {
			t.Errorf("%s narrow:\n got %q\nwant %q", tt.name, row2, tt.narrow)
		}
	}
}

func TestRenderQuotaColorByPace(t *testing.T) {
	// Label "5h " and countdown " 4h" stay dim; only the percentage "70%" carries pace color.
	s := &StdinData{RateLimits: &RateLimits{FiveHour: &RateLimitWindow{UsedPercentage: ptrFloat64(70), ResetsAt: resetIn(4 * time.Hour)}}}
	raw, _, _ := renderAt(t, s, nil, CompactInfo{}, 100)
	for _, want := range []string{cDim + "5h " + cReset, cHigh + "70%" + cReset, cDim + " 4h" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("quota colors missing %q: %q", want, raw)
		}
	}
}

func TestRenderSession(t *testing.T) {
	tests := []struct {
		name string
		cost CostInfo
		want string
	}{
		{"none", CostInfo{}, "────────── —"},
		{"cost and duration", CostInfo{TotalCostUSD: 1.5, TotalDurationMs: 300000}, "────────── —   ~$1.50 5m"},
		{"duration only", CostInfo{TotalDurationMs: 3660000}, "────────── —   1h1m"},
		{"negative cost hidden", CostInfo{TotalCostUSD: -2}, "────────── —"},
	}
	for _, tt := range tests {
		s := &StdinData{Cost: tt.cost}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 100); row2 != tt.want {
			t.Errorf("%s: got %q want %q", tt.name, row2, tt.want)
		}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 48); row2 != "—" {
			t.Errorf("%s: compact row omits session totals, got %q", tt.name, row2)
		}
	}
}

func TestRenderUsageDropOrder(t *testing.T) {
	s := mockupStdin()
	crossed := CompactInfo{Enabled: true, Window: 1000000, ThresholdTokens: 300000, ThresholdPct: 30, WarnBefore: 20000}
	r := newUsageRow(s, crossed, testNow)
	steps := []string{
		"━━━┆────── 32% 316k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h   ~$26 3h9m",
		"━━━┆────── 32% 316k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h   ~$26",
		"━━━┆────── 32% 316k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h",
		"32% 316k/1m ↻ compact!   5h 22% 3h54m  7d 11% 6d16h",
		"32% 316k/1m ↻ compact!   5h 22% 3h54m  7d 11%",
		"32% 316k/1m ↻ compact!   5h 22%  7d 11%",
		"32% ↻ compact!   5h 22%  7d 11%",
		"32% ↻!   5h 22%  7d 11%",
		"32% ↻!   5h 22%",
		"32% ↻!",
		"32%!",
		"3…!",
		"…!",
		"!",
	}
	for _, want := range steps {
		w := cellWidth(want)
		if got := plainText(r.fit(w, true)); got != want {
			t.Errorf("width %d:\n got %q\nwant %q", w, got, want)
		}
	}
}

// --- helpers ---

func ptrFloat64(v float64) *float64 { return &v }
