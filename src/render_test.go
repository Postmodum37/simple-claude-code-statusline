package main

import (
	"bytes"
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

// mockupStdin mirrors the plan's synthetic fixture.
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

var mockupCompact = CompactInfo{Enabled: true, ThresholdPct: 96}

// --- mockups ---

func TestRenderMockups(t *testing.T) {
	tests := []struct {
		cols       int
		row1, row2 string
	}{
		{100,
			"uplift │ laima/local │ main │ Opus 5.5 · high",
			"Ctx ▓▓░░░░░░ 316k/1m · 32% · compact ~96% │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26 · 3h9m"},
		{48,
			"uplift │ laima/local │ main │ Opus 5.5·high",
			"Ctx 316k/1m │ 5h 22% 3h54m · 7d 11% 6d16h"},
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
	orphanSepRE = regexp.MustCompile(`^ ?[│·]|[│·] ?$|│ +│|│ +·|· +│|· +·`)
	colorRE     = regexp.MustCompile("\x1b\\[38;5;[0-9]+m[^\x1b]*\x1b\\[0m")
)

// checkRow asserts a row fits its budget, has no orphan separators, and that
// every color is reset before the next starts.
func checkRow(t *testing.T, label, raw, plain string, budget int) {
	t.Helper()
	if w := cellWidth(plain); w > budget {
		t.Errorf("%s: %d cells over budget %d: %q", label, w, budget, plain)
	}
	if plain == "" {
		t.Errorf("%s: empty row", label)
	}
	if orphanSepRE.MatchString(plain) {
		t.Errorf("%s: orphan separator: %q", label, plain)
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
			"статус 🧑‍💻 uplift with a long title │ laima/local │ feature/statusline-uplift-b [wt:feature-statusline-b] ✚1 ●2 ✖3 ↑4 ↓5 !1234 ⏳ │ Opus 5.5⚡∅ · high [reviewer]",
			"Ctx ▓▓▓▓▓▓▓░ 970k/1m · 97% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26 · 3h9m"},
		{100,
			"статус 🧑‍💻 u… │ laima/local │ …ne-uplift-b [wt:…tatusline-b] │ Opus 5.5⚡∅ · high",
			"Ctx ▓▓▓▓▓▓▓░ 970k/1m · 97% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26 · 3h9m"},
		// Title present: the directory gives way, the worktree shrinks.
		{48,
			"статус 🧑‍💻 u… │ [wt:…tusline-b] │ Opus 5.5⚡∅",
			"Ctx 970k/1m · compact! │ 5h 22% · 7d 11%"},
		{40,
			"статус… │ [wt:…line-b] │ Opus 5.5⚡∅",
			"Ctx 97% · compact! │ 5h 22% · 7d 11%"},
		{32,
			"статус 🧑‍💻 u… │ Opus 5.5⚡∅",
			"Ctx 97%! │ 5h 22% · 7d 11%"},
		// Below the 12-cell title, the title shrinks beside the model...
		{24,
			"стату… │ Opus 5.5⚡∅",
			"Ctx 97%! │ 5h 22%"},
		// ...until both can't fit minimally, then the model goes.
		{10,
			"стату…",
			"97%!"},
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
		{"0% green", 0, "\033[38;5;114m"},
		{"50% green", 50, "\033[38;5;114m"},
		{"51% yellow", 51, "\033[38;5;214m"},
		{"75% yellow", 75, "\033[38;5;214m"},
		{"76% orange", 76, "\033[38;5;208m"},
		{"90% orange", 90, "\033[38;5;208m"},
		{"91% red", 91, "\033[38;5;196m"},
		{"100% red", 100, "\033[38;5;196m"},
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
		// 200k window: identical to the percent bands
		{"200k 42% (84k)", 42, 84000, cOK},
		{"200k 60% (120k)", 60, 120000, cWarn},
		{"200k 76% (152k)", 76, 152000, cHigh},
		{"200k 95% (190k)", 95, 190000, cCrit},
		// 1M window: absolute-token bands tighten the color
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
		{"screenshot: 14% used, 4h14m left → elapsed clamped to 25%, projected 56% → green", 14, fiveHourWindowSecs, 4*h + 14*time.Minute, cOK},
		{"screenshot: 7d 27% used, 5d17h left → projected 108%, raw band green, capped at yellow", 27, sevenDayWindowSecs, 5*24*h + 17*h, cWarn},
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
		{"low", cMuted},
		{"medium", cWhite},
		{"high", cWarn},
		{"xhigh", cHigh},
		{"max", cCrit},
		{"auto", cAccent},
		{"future-tier", cMuted},
		{"", cMuted},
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
		{"48", 44}, {" 48 ", 44}, {"100", 96},
		// statusLine.padding 2 with the README's COLUMNS=$((COLUMNS - 4)) adjustment
		{"96", 92},
	}
	for _, tt := range tests {
		if got := contentWidth(tt.columns); got != tt.want {
			t.Errorf("contentWidth(%q) = %d, want %d", tt.columns, got, tt.want)
		}
	}
}

func TestRenderPaddingAdjustedWidth(t *testing.T) {
	// A 100-column terminal with statusLine.padding 2 and the documented
	// COLUMNS adjustment leaves 92 cells: the wide row 2 still fits whole.
	var buf bytes.Buffer
	Render(&buf, mockupStdin(), &GitStatus{Branch: "main"}, mockupCompact,
		renderOptions{width: contentWidth("96"), now: testNow})
	row2 := strings.Split(stripANSI(buf.String()), "\n")[1]
	if want := "Ctx ▓▓░░░░░░ 316k/1m · 32% · compact ~96% │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26 · 3h9m"; row2 != want {
		t.Errorf("row2 = %q, want %q", row2, want)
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
	// U+2764 + VS16 renders as one 2-cell emoji though it starts in one span
	// and ends in the next.
	spans := []span{{"\u2764", cWhite}, {"\uFE0Fabcdef", cMuted}}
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
	if !strings.HasPrefix(row1, "evil [2Jtitle │ ") {
		t.Errorf("sanitized title should lead row1, got %q", row1)
	}

	for _, invisible := range []string{"\u202E \x07", "\u200B", "\u0301", "\u200B \u2060"} {
		s.SessionName = invisible
		_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100)
		if !strings.HasPrefix(row1, "laima/local │ ") {
			t.Errorf("title %q has no visible cells and should be absent, got %q", invisible, row1)
		}
	}
	if _, row1, _ = renderAt(t, &StdinData{SessionName: "\u200D"}, nil, CompactInfo{}, 100); row1 != "Model —" {
		t.Errorf("an invisible title alone should leave the Model — fallback, got %q", row1)
	}

	s.SessionName = ""
	_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 48)
	if row1 != "laima/local │ Opus 5.5·high" {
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
		CWD:       "/path/to/.claude/worktrees/my-feature",
		Workspace: WorkspaceInfo{ProjectDir: "/path/to/.claude/worktrees/my-feature", GitWorktree: "other-name"},
		Worktree:  &WorktreeInfo{Name: "my-feature"},
	}
	_, row1, _ := renderAt(t, s, &GitStatus{Branch: "worktree-my-feature"}, CompactInfo{}, 100)
	if row1 != "my-feature │ worktree-my-feature [wt:my-feature] │ Opus 4.6" {
		t.Errorf("worktree.name should win over workspace.git_worktree, got %q", row1)
	}

	s.Worktree = nil
	_, row1, _ = renderAt(t, s, &GitStatus{Branch: "main"}, CompactInfo{}, 100)
	if !strings.Contains(row1, "main [wt:other-name]") {
		t.Errorf("should fall back to workspace.git_worktree, got %q", row1)
	}

	// Git lookup failed: the worktree still shows, the PR badge doesn't.
	s.PR = &PRInfo{Number: 9}
	_, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100)
	if row1 != "my-feature │ [wt:other-name] │ Opus 4.6" {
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
	if row1 != "main ●2 ↑1 #1234 ⏳ │ Fable 5 [reviewer]" {
		t.Errorf("wide row1 = %q", row1)
	}
	// Compact starts without file counts or agent.
	_, row1, _ = renderAt(t, s, git, CompactInfo{}, 48)
	if row1 != "main ↑1 #1234 ⏳ │ Fable 5" {
		t.Errorf("compact row1 = %q", row1)
	}

	s.PR = &PRInfo{Number: 42, ReviewState: "approved", Kind: "mr"}
	if _, row1, _ = renderAt(t, s, git, CompactInfo{}, 100); !strings.Contains(row1, "main ●2 ↑1 !42 ✓") {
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
		"title │ repo/sub │ topic ✚1 ↑2 #7 ◌ │ Opus 5.5 · max [agent]",
		"title │ repo/sub │ topic ✚1 ↑2 #7 ◌ │ Opus 5.5 · max",
		"title │ repo/sub │ topic ↑2 #7 ◌ │ Opus 5.5 · max",
		"title │ repo/sub │ topic #7 ◌ │ Opus 5.5 · max",
		"title │ repo/sub │ topic │ Opus 5.5 · max",
		"title │ repo/sub │ topic │ Opus 5.5",
		"title │ topic │ Opus 5.5",
		"title │ Opus 5.5",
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
		{32, "uplift │ …ne-uplift-a │ Opus 5.5"}, // regular steps: directory gone, branch at 12
		{31, "uplift │ …e-uplift-a │ Opus 5.5"},  // the branch shrinks first
		{26, "uplift │ …ift-a │ Opus 5.5"},       // down to 6 cells
		{25, "uplift │ Opus 5.5"},                // then the Git group gives way
	}
	for _, tt := range tests {
		if got := plainText(newIdentityRow(s, git, "").fit(tt.width, false)); got != tt.want {
			t.Errorf("width %d:\n got %q\nwant %q", tt.width, got, tt.want)
		}
	}

	// A long title shrinks after the branch reaches its minimum.
	s.SessionName = "statusline uplift work"
	if got := plainText(newIdentityRow(s, git, "").fit(28, false)); got != "statusl… │ …ift-a │ Opus 5.5" {
		t.Errorf("long title at 28: got %q", got)
	}

	// Floors are measured cells: a 6-cell clip of CJK text is only 5 cells,
	// so the branch takes 7 and the title gives up the difference.
	s.SessionName = "abcdefghijklm"
	cjk := &GitStatus{Branch: "漢字漢字漢字漢字"}
	if got := plainText(newIdentityRow(s, cjk, "").fit(27, false)); got != "abcde… │ …字漢字 │ Opus 5.5" {
		t.Errorf("CJK branch at 27: got %q", got)
	}
	s.SessionName = "漢字漢字漢字漢字"
	if got := plainText(newIdentityRow(s, git, "").fit(27, false)); got != "漢字漢… │ …ift-a │ Opus 5.5" {
		t.Errorf("CJK title at 27: got %q", got)
	}

	// A worktree keeps its [wt:] marker while it shrinks.
	s.SessionName = "uplift"
	s.Worktree = &WorktreeInfo{Name: "statusline-uplift-b"}
	for width, want := range map[int]string{
		31: "uplift │ [wt:…ift-b] │ Opus 5.5",
		36: "uplift │ [wt:…e-uplift-b] │ Opus 5.5",
		25: "uplift │ Opus 5.5",
	} {
		if got := plainText(newIdentityRow(s, git, "").fit(width, false)); got != want {
			t.Errorf("worktree width %d:\n got %q\nwant %q", width, got, want)
		}
	}
}

func TestRenderMinimalIdentity(t *testing.T) {
	_, row1, row2 := renderAt(t, &StdinData{}, nil, CompactInfo{}, 100)
	if row1 != "Model —" || row2 != "Ctx —" {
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
	if _, row1, _ = renderAt(t, s, nil, CompactInfo{}, 100); row1 != "/tmp │ Sonnet 5" {
		t.Errorf("row1 = %q", row1)
	}
}

func TestRenderNoSessionLineCount(t *testing.T) {
	_, row1, row2 := renderAt(t, mockupStdin(), &GitStatus{Branch: "main"}, mockupCompact, 200)
	if strings.Contains(row1+row2, "+48") {
		t.Errorf("session line count should be gone: %q / %q", row1, row2)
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
			"Opus 4.7 · max", "Opus 4.7·max"},
		{"thinking off", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}, Effort: &EffortInfo{Level: "high"}, Thinking: &ThinkingInfo{Enabled: false}},
			"Opus 4.7∅ · high", "Opus 4.7∅·high"},
		{"fast before thinking-off, effort, agent", StdinData{Model: ModelInfo{ID: "claude-opus-5"}, FastMode: true, Thinking: &ThinkingInfo{Enabled: false}, Effort: &EffortInfo{Level: "high"}, Agent: AgentInfo{Name: "reviewer"}},
			"Opus 5⚡∅ · high [reviewer]", "Opus 5⚡∅·high"},
		{"unknown tier", StdinData{Model: ModelInfo{ID: "claude-opus-4-7"}, Effort: &EffortInfo{Level: "future-tier"}}, "Opus 4.7 · future-tier", "Opus 4.7·future-tier"},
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
	for _, want := range []string{cWhite + "Opus 5" + cReset, cWarn + "⚡" + cReset, cMuted + "∅" + cReset, cWarn + "high" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("raw output missing %q: %q", want, raw)
		}
	}
	for level, color := range map[string]string{"auto": cAccent, "max": cCrit, "future-tier": cMuted} {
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
		{"no review state", &PRInfo{Number: 42}, cMuted + "#42" + cReset},
		{"approved", &PRInfo{Number: 42, ReviewState: "approved"}, cMuted + "#42" + cReset + " " + cGitAdd + "✓" + cReset},
		{"pending", &PRInfo{Number: 42, ReviewState: "pending"}, cMuted + "#42" + cReset + " " + cGitMod + "⏳" + cReset},
		{"changes requested", &PRInfo{Number: 42, ReviewState: "changes_requested"}, cMuted + "#42" + cReset + " " + cGitDel + "✗" + cReset},
		{"draft", &PRInfo{Number: 42, ReviewState: "draft"}, cMuted + "#42" + cReset + " " + cMuted + "◌" + cReset},
		{"unknown state shows number only", &PRInfo{Number: 42, ReviewState: "future-state"}, cMuted + "#42" + cReset},
		{"gitlab merge request uses ! prefix", &PRInfo{Number: 42, ReviewState: "approved", Kind: "mr"}, cMuted + "!42" + cReset + " " + cGitAdd + "✓" + cReset},
		{"unknown kind keeps # prefix", &PRInfo{Number: 42, Kind: "cr"}, cMuted + "#42" + cReset},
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
		pct, width  int
		fill, track string
	}{
		{0, 8, "", "░░░░░░░░"},
		{32, 8, "▓▓", "░░░░░░"},
		{50, 8, "▓▓▓▓", "░░░░"},
		{100, 8, "▓▓▓▓▓▓▓▓", ""},
		{150, 8, "▓▓▓▓▓▓▓▓", ""},
		{-5, 8, "", "░░░░░░░░"},
	}
	for _, tt := range tests {
		fill, track := buildProgressBar(tt.pct, tt.width, cOK)
		if fill.text != tt.fill || track.text != tt.track || fill.color != cOK || track.color != cMuted {
			t.Errorf("buildProgressBar(%d, %d) = %+v %+v, want %q %q", tt.pct, tt.width, fill, track, tt.fill, tt.track)
		}
	}
}

func TestRenderContext(t *testing.T) {
	ctx := func(pct *float64, tokens, size int) *StdinData {
		return &StdinData{ContextWindow: ContextInfo{UsedPercentage: pct, TotalInputTokens: tokens, ContextWindowSize: size}}
	}
	enabled := CompactInfo{Enabled: true, ThresholdPct: 83}
	tests := []struct {
		name         string
		stdin        *StdinData
		compact      CompactInfo
		wide, narrow string
	}{
		{"below threshold", ctx(ptrFloat64(42), 84000, 200000), enabled,
			"Ctx ▓▓▓░░░░░ 84k/200k · 42% · compact ~83%", "Ctx 84k/200k"},
		{"crossed threshold", ctx(ptrFloat64(90), 180000, 200000), enabled,
			"Ctx ▓▓▓▓▓▓▓░ 180k/200k · 90% · compact!", "Ctx 180k/200k · compact!"},
		{"compaction disabled", ctx(ptrFloat64(90), 180000, 200000), CompactInfo{},
			"Ctx ▓▓▓▓▓▓▓░ 180k/200k · 90%", "Ctx 180k/200k"},
		{"before first response", ctx(nil, 84000, 200000), enabled,
			"Ctx — · compact ~83%", "Ctx —"},
		{"no alert without usage, even at threshold 0", ctx(nil, 0, 200000), CompactInfo{Enabled: true},
			"Ctx — · compact ~0%", "Ctx —"},
		{"unknown window size", ctx(ptrFloat64(40), 80000, 0), CompactInfo{},
			"Ctx ▓▓▓░░░░░ 40%", "Ctx 40%"},
		{"real zero", ctx(ptrFloat64(0), 0, 200000), CompactInfo{},
			"Ctx ░░░░░░░░ 0/200k · 0%", "Ctx 0/200k"},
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
	s := &StdinData{ContextWindow: ContextInfo{ContextWindowSize: 1000000, UsedPercentage: ptrFloat64(32), TotalInputTokens: 320000}}
	raw, _, _ := renderAt(t, s, nil, CompactInfo{Enabled: true, ThresholdPct: 30}, 100)
	// 32% of the window is green by percent, but 320k tokens is past the 300k band.
	for _, want := range []string{cHigh + "▓▓" + cReset, cHigh + "320k" + cReset, cHigh + "32%" + cReset, cWarn + "compact!" + cReset} {
		if !strings.Contains(raw, want) {
			t.Errorf("raw output missing %q: %q", want, raw)
		}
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
		{"absent", nil, "Ctx —", "Ctx —"},
		{"both", &RateLimits{FiveHour: win(ptrFloat64(42), soon), SevenDay: win(ptrFloat64(15), resetIn(49*time.Hour))},
			"Ctx — │ 5h 42% (2h30m) · 7d 15% (2d1h)", "Ctx — │ 5h 42% 2h30m · 7d 15% 2d1h"},
		{"one window", &RateLimits{SevenDay: win(ptrFloat64(11), resetIn(30*time.Minute))},
			"Ctx — │ 7d 11% (30m)", "Ctx — │ 7d 11% 30m"},
		{"null percentage omitted", &RateLimits{FiveHour: win(nil, soon), SevenDay: win(ptrFloat64(3), nil)},
			"Ctx — │ 7d 3%", "Ctx — │ 7d 3%"},
		{"real zero shown", &RateLimits{FiveHour: win(ptrFloat64(0), soon)},
			"Ctx — │ 5h 0% (2h30m)", "Ctx — │ 5h 0% 2h30m"},
		{"out of range omitted", &RateLimits{FiveHour: win(ptrFloat64(150), soon), SevenDay: win(ptrFloat64(-1), soon)},
			"Ctx —", "Ctx —"},
		{"reset equal to now omitted", &RateLimits{FiveHour: win(ptrFloat64(50), resetIn(0)), SevenDay: win(ptrFloat64(5), resetIn(-time.Minute))},
			"Ctx —", "Ctx —"},
		{"reset half a second ahead is still active", &RateLimits{FiveHour: win(ptrFloat64(50), ptrFloat64(float64(testNow.Unix())+0.5))},
			"Ctx — │ 5h 50% (0m)", "Ctx — │ 5h 50% 0m"},
		{"invalid reset keeps percentage", &RateLimits{FiveHour: win(ptrFloat64(50), ptrFloat64(-1)), SevenDay: win(ptrFloat64(5), ptrFloat64(1e300))},
			"Ctx — │ 5h 50% · 7d 5%", "Ctx — │ 5h 50% · 7d 5%"},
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
	// 70% used with 4h left of 5h: pace capped one step above the raw band.
	s := &StdinData{RateLimits: &RateLimits{FiveHour: &RateLimitWindow{UsedPercentage: ptrFloat64(70), ResetsAt: resetIn(4 * time.Hour)}}}
	raw, _, _ := renderAt(t, s, nil, CompactInfo{}, 100)
	if !strings.Contains(raw, cHigh+"5h 70%"+cReset) || !strings.Contains(raw, cMuted+"(4h)"+cReset) {
		t.Errorf("quota colors wrong: %q", raw)
	}
}

func TestRenderSession(t *testing.T) {
	tests := []struct {
		name string
		cost CostInfo
		want string
	}{
		{"none", CostInfo{}, "Ctx —"},
		{"cost and duration", CostInfo{TotalCostUSD: 1.5, TotalDurationMs: 300000}, "Ctx — │ Est $1.50 · 5m"},
		{"duration only", CostInfo{TotalDurationMs: 3660000}, "Ctx — │ 1h1m"},
		{"negative cost hidden", CostInfo{TotalCostUSD: -2}, "Ctx —"},
	}
	for _, tt := range tests {
		s := &StdinData{Cost: tt.cost}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 100); row2 != tt.want {
			t.Errorf("%s: got %q want %q", tt.name, row2, tt.want)
		}
		if _, _, row2 := renderAt(t, s, nil, CompactInfo{}, 48); row2 != "Ctx —" {
			t.Errorf("%s: compact row omits session totals, got %q", tt.name, row2)
		}
	}
}

func TestRenderUsageRestoresShedParts(t *testing.T) {
	r := newUsageRow(mockupStdin(), CompactInfo{Enabled: true, ThresholdPct: 30}, testNow) // crossed
	tests := []struct {
		width int
		want  string
	}{
		{7, "32%!"},
		{8, "Ctx 32%!"},       // "Ctx " comes back once the windows are gone
		{11, "Ctx 32%!"},      // tokens need 12
		{12, "Ctx 316k/1m!"},  // tokens come back too
		{13, "32%! │ 5h 22%"}, // the 5h window outranks both
		{17, "Ctx 32%! │ 5h 22%"},
		{26, "Ctx 32%! │ 5h 22% · 7d 11%"},
	}
	for _, tt := range tests {
		if got := plainText(r.fit(tt.width, false)); got != tt.want {
			t.Errorf("width %d:\n got %q\nwant %q", tt.width, got, tt.want)
		}
	}
}

func TestRenderUsageDropOrder(t *testing.T) {
	s := mockupStdin()
	r := newUsageRow(s, CompactInfo{Enabled: true, ThresholdPct: 30}, testNow) // crossed
	steps := []string{
		"Ctx ▓▓░░░░░░ 316k/1m · 32% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26 · 3h9m",
		"Ctx ▓▓░░░░░░ 316k/1m · 32% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h) │ Est $26",
		"Ctx ▓▓░░░░░░ 316k/1m · 32% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h)",
		"Ctx 316k/1m · 32% · compact! │ 5h 22% (3h54m) · 7d 11% (6d16h)",
		"Ctx 316k/1m · 32% · compact! │ 5h 22% 3h54m · 7d 11% 6d16h",
		"Ctx 316k/1m · compact! │ 5h 22% 3h54m · 7d 11% 6d16h",
		"Ctx 316k/1m · compact! │ 5h 22% 3h54m · 7d 11%",
		"Ctx 316k/1m · compact! │ 5h 22% · 7d 11%",
		"Ctx 32% · compact! │ 5h 22% · 7d 11%",
		"Ctx 32%! │ 5h 22% · 7d 11%",
		"32%! │ 5h 22% · 7d 11%",
		"32%! │ 5h 22%",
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

func ptrFloat64(f float64) *float64 {
	return &f
}
