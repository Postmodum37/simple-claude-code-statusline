package main

import (
	"fmt"
	"io"
	"math"
	"time"
)

// --- Color constants (Tokyo Night 3-tier luminance palette, xterm-256) ---

const (
	cReset     = "\033[0m"
	cWhite     = "\033[38;5;254m" // primary crisp text (model name)
	cSoft      = "\033[38;5;146m" // secondary text (branch, title, cost)
	cDim       = "\033[38;5;242m" // quiet chrome (labels, reset times, duration, separators)
	cTrack     = "\033[38;5;238m" // subtle unfilled rail track
	cAccent    = "\033[38;5;111m" // bright blue (directory, auto effort)
	cWorktree  = "\033[38;5;141m" // soft purple (worktree slug)
	cOK        = "\033[38;5;114m" // green (0-50%)
	cWarn      = "\033[38;5;214m" // amber/yellow (51-75%)
	cHigh      = "\033[38;5;208m" // orange (76-90%)
	cCrit      = "\033[38;5;203m" // Tokyo Night coral red (91%+)
	cGitAdd    = "\033[38;5;114m" // green
	cGitMod    = "\033[38;5;214m" // yellow
	cGitDel    = "\033[38;5;203m" // coral red
	cGitAhead  = "\033[38;5;81m"  // cyan
	cGitBehind = "\033[38;5;208m" // orange
)

// paint wraps s in an ANSI color and reset.
func paint(color, s string) string {
	return color + s + cReset
}

// --- Severity levels ---

// level is a semantic severity; signals are combined with max/min.
type level int

const (
	lvlOK level = iota
	lvlWarn
	lvlHigh
	lvlCrit
)

var levelColor = [...]string{lvlOK: cOK, lvlWarn: cWarn, lvlHigh: cHigh, lvlCrit: cCrit}

// pctLevel maps a usage percentage to a severity: ≤50 ok, ≤75 warn, ≤90 high.
func pctLevel(pct int) level {
	switch {
	case pct <= 50:
		return lvlOK
	case pct <= 75:
		return lvlWarn
	case pct <= 90:
		return lvlHigh
	default:
		return lvlCrit
	}
}

// Absolute-token quality bands. Model quality degrades with the number of
// tokens in context regardless of how big the window is: practitioners put
// the safe zone at roughly 100–150k tokens and the Claude Code team describes
// context rot setting in around 300–400k on 1M windows. On a 200k window these
// bands never override the percent bands; on larger windows they tighten them.
const (
	ctxTokensOK   = 150000 // ≤150k: fine
	ctxTokensWarn = 300000 // ≤300k: getting long
	ctxTokensHigh = 400000 // ≤400k: rot zone approaching; beyond: expect degraded recall
)

func tokenLevel(tokens int) level {
	switch {
	case tokens <= ctxTokensOK:
		return lvlOK
	case tokens <= ctxTokensWarn:
		return lvlWarn
	case tokens <= ctxTokensHigh:
		return lvlHigh
	default:
		return lvlCrit
	}
}

// contextColor colors context usage by the worse of the percent-of-window band
// and the absolute-token band. Identical to the percent band for windows of
// 200k or less.
func contextColor(pct, tokens int) string {
	return levelColor[max(pctLevel(pct), tokenLevel(tokens))]
}

// Rate-limit window lengths in seconds.
const (
	fiveHourWindowSecs = 5 * 3600
	sevenDayWindowSecs = 7 * 24 * 3600
)

// Pace projection needs a meaningful slice of the window before it says
// anything: one heavy hour at the start of a 5h window (or one heavy day at
// the start of a 7d window) extrapolates to absurd numbers. Elapsed time is
// clamped to at least this fraction of the window before projecting.
const paceMinElapsedFraction = 0.25

// usageColor colors a rate-limit window by pace rather than raw fill: 70% used
// with 30 minutes left is fine, 40% used with 4.5h left will run out. It
// projects end-of-window usage from the fraction of the window elapsed.
//
// Pace can relax the raw-fill band (pctLevel) freely but raise it by at most
// one step, so a window that is barely used can never show red no matter how
// bursty the start was. Floors keep a nearly exhausted window visibly urgent
// regardless of pace. Falls back to the raw-fill bands when the reset time is
// unknown.
func usageColor(usedPct int, windowSecs int, resetsAt, now time.Time) string {
	raw := pctLevel(usedPct)
	if resetsAt.IsZero() || windowSecs <= 0 {
		return levelColor[raw]
	}
	window := float64(windowSecs)
	elapsed := window - resetsAt.Sub(now).Seconds()
	elapsed = min(max(elapsed, window*paceMinElapsedFraction), window)
	projected := float64(usedPct) * window / elapsed

	var pace level
	switch {
	case projected < 85:
		pace = lvlOK
	case projected < 100:
		pace = lvlWarn
	case projected < 120:
		pace = lvlHigh
	default:
		pace = lvlCrit
	}

	lvl := min(pace, raw+1) // pace may escalate the raw-fill band by at most one step
	// Floors: a nearly empty window blocks you no matter the pace.
	switch {
	case usedPct >= 90:
		lvl = lvlCrit
	case usedPct >= 75:
		lvl = max(lvl, lvlHigh)
	}
	return levelColor[lvl]
}

// effortColor returns the color for an effort level. "auto" is a mode that
// dynamically selects effort, so it gets the accent color rather than a slot
// on the cost gradient. Unknown levels fall back to dim for forward
// compatibility with future tiers.
func effortColor(level string) string {
	switch level {
	case "low":
		return cDim
	case "medium":
		return cSoft
	case "high":
		return cWarn
	case "xhigh":
		return cHigh
	case "max":
		return cCrit
	case "auto":
		return cAccent
	default:
		return cDim
	}
}

// --- Thin rail progress bar ---

// contextBarWidth is the wide row's thin-rail context gauge length in cells.
const contextBarWidth = 10

// buildProgressBar renders a sleek thin-line rail of width cells: heavy "━"
// for filled cells, light "─" for the unfilled track, and an optional "┆"
// auto-compact threshold tick when tickPct >= 0 and still ahead of fill.
// Adjacent cells with the same color are merged into a single span.
func buildProgressBar(pct, width int, color string, tickPct int, warnTick bool) []span {
	if width <= 0 {
		return nil
	}
	filled := min(max((pct*width+50)/100, 0), width)
	tickPos := -1
	if tickPct >= 0 {
		tickPos = min(max(tickPct*width/100, 0), width-1)
	}
	tickColor := cDim
	if warnTick {
		tickColor = cWarn
	}

	var out []span
	push := func(ch, col string) {
		if n := len(out); n > 0 && out[n-1].color == col {
			out[n-1].text += ch
			return
		}
		out = append(out, span{ch, col})
	}
	for i := 0; i < width; i++ {
		switch {
		case i == tickPos && i >= filled:
			push("┆", tickColor)
		case i < filled:
			push("━", color)
		default:
			push("─", cTrack)
		}
	}
	return out
}

// --- Render ---

// Render writes the two statusline rows to w, each fitted to opts.width.
func Render(w io.Writer, stdin *StdinData, git *GitStatus, compact CompactInfo, opts renderOptions) {
	identity, usage := renderRows(stdin, git, compact, opts)
	paintSpans(w, identity)
	io.WriteString(w, "\n")
	paintSpans(w, usage)
}

// renderRows builds both rows as plain spans. Each row is fitted on its own,
// so a long branch never costs the quota windows their space.
func renderRows(stdin *StdinData, git *GitStatus, compact CompactInfo, opts renderOptions) (identity, usage []span) {
	width := max(opts.width, 1)
	wide := width >= wideMinWidth
	return newIdentityRow(stdin, git, opts.home).fit(width, wide),
		newUsageRow(stdin, compact, opts.now).fit(width, wide)
}

// --- Row 1: identity ---

// Label limits applied in staged degradation before groups are dropped.
const (
	medWorktreeCells = 20 // first shrink for long worktree/branch names
	shortLabelCells  = 12 // tight shrink for title, branch, worktree
	shortPathCells   = 14 // directory shrink
	shortTitleCells  = 16 // first shrink for session title
)

// identityRow is row 1's data:
// {model}[⚡][∅][·{effort}] [{agent}]   {dir} {branch} wt/{worktree} {+N ~M -D ↑N ↓M #PR✓}   {title}
type identityRow struct {
	model, effort, agent         string
	fast, thinkingOff            bool
	dir, branch, worktree, title string
	git                          *GitStatus // nil unless a branch was resolved
	pr                           *PRInfo
}

// identityLayout selects which parts of row 1 are shown and how.
type identityLayout struct {
	groupSep                               string // "   " wide, "  " compact
	agent, fileCounts, aheadBehind, pr     bool
	medGit, shortGit, shortDir, shortTitle bool
	tightTitle                             bool
	showBranch, effort, showDir, showGit   bool
	showTitle                              bool
}

func newIdentityRow(stdin *StdinData, git *GitStatus, home string) identityRow {
	dir := stdin.Workspace.CurrentDir
	if dir == "" {
		dir = stdin.CWD
	}
	worktree := cleanLabel(stdin.Workspace.GitWorktree)
	if stdin.Worktree != nil {
		if name := cleanLabel(stdin.Worktree.Name); name != "" {
			worktree = name
		}
	}
	abbrDir := cleanLabel(AbbreviatePathForWorktree(dir, stdin.Workspace.ProjectDir, home, worktree))
	// Avoid duplicating a sibling worktree directory name that equals the worktree slug.
	if worktree != "" && abbrDir == worktree {
		abbrDir = ""
	}
	r := identityRow{
		model:    cleanLabel(ModelDisplayName(stdin.Model.ID, stdin.Model.DisplayName)),
		agent:    cleanLabel(stdin.Agent.Name),
		fast:     stdin.FastMode,
		dir:      abbrDir,
		worktree: worktree,
		title:    cleanLabel(stdin.SessionName),
		pr:       stdin.PR,
		// Thinking is on by default (and can't be disabled on some models),
		// so only the exception is marked.
		thinkingOff: stdin.Thinking != nil && !stdin.Thinking.Enabled,
	}
	if git != nil {
		if branch := cleanLabel(git.Branch); branch != "" {
			r.git = git
			// Claude Code auto-names --worktree branches "worktree-<name>";
			// keep git counts/PR but don't print the duplicated branch label.
			if worktree == "" || branch != "worktree-"+worktree {
				r.branch = branch
			}
		}
	}
	if stdin.Effort != nil {
		r.effort = cleanLabel(stdin.Effort.Level)
	}
	return r
}

func (r identityRow) fit(width int, wide bool) []span {
	sep := "  "
	if wide {
		sep = "   "
	}
	l := identityLayout{
		groupSep:    sep,
		agent:       wide,
		fileCounts:  wide,
		aheadBehind: true,
		pr:          true,
		showBranch:  true,
		effort:      true,
		showDir:     true,
		showGit:     true,
		showTitle:   true,
	}
	build := func() []span { return r.build(l) }
	if len(build()) == 0 {
		return clipSpans([]span{{"Model —", cDim}}, width)
	}
	steps := []shed{
		{&l.agent, false},
		{&l.fileCounts, false},
		{&l.aheadBehind, false},
		{&l.pr, false},
		{&l.medGit, true},
		{&l.shortDir, true},
		{&l.shortTitle, true},
		{&l.shortGit, true},
		{&l.tightTitle, true},
	}
	if r.worktree != "" {
		steps = append(steps, shed{&l.showBranch, false})
	}
	steps = append(steps, shed{&l.effort, false})
	if r.title != "" || r.branch != "" || r.worktree != "" {
		steps = append(steps, shed{&l.showDir, false})
	}
	if row, ok := fitSteps(width, build, steps, false); ok {
		return row
	}
	if row, ok := r.fitTitledGit(width); ok {
		return row
	}
	if r.title != "" {
		l.showGit = false
		if row := build(); spansWidth(row) <= width {
			return row
		}
	}
	return r.fitMinimal(width)
}

// Narrowest Git label (branch or worktree name) and title kept together in
// fitTitledGit before the Git group gives way.
const minTitledGitCells = 6

// fitTitledGit keeps {model}  {git}  {title} in a narrow titled row after the
// directory is gone. The Git label shrinks first down to minTitledGitCells,
// then the title shrinks to that floor too.
func (r identityRow) fitTitledGit(width int) ([]span, bool) {
	name, color, pre := r.branch, cSoft, ""
	if r.worktree != "" {
		name, color, pre = r.worktree, cWorktree, "wt/"
	}
	if r.title == "" || name == "" {
		return nil, false
	}
	const sep = "  "
	var model []span
	room := width - len(sep) - cellWidth(pre)
	if r.model != "" {
		model = r.modelHead()
		room -= len(sep) + spansWidth(model)
	}
	titleMax, gitMax := min(cellWidth(r.title), shortLabelCells), min(cellWidth(name), shortLabelCells)
	titleFloor, gitFloor := min(titleMax, minTitledGitCells), min(gitMax, minTitledGitCells)
	for budget := titleMax; budget >= titleFloor; budget-- {
		title := clipText(r.title, budget, false)
		if cellWidth(title) < titleFloor {
			break
		}
		git := clipText(name, min(gitMax, room-cellWidth(title)), true)
		if cellWidth(git) < gitFloor {
			continue
		}
		var gitSpans []span
		if pre != "" {
			gitSpans = append(gitSpans, span{pre, cDim})
		}
		gitSpans = append(gitSpans, span{git, color})
		var groups [][]span
		if model != nil {
			groups = append(groups, model)
		}
		groups = append(groups, gitSpans, []span{{title, cSoft}})
		return joinSpans(groups, span{sep, ""}), true
	}
	return nil, false
}

func (r identityRow) build(l identityLayout) []span {
	var groups [][]span
	if r.model != "" {
		groups = append(groups, r.modelGroup(l))
	}

	var loc [][]span
	if l.showDir && r.dir != "" {
		dir := r.dir
		if l.shortDir {
			dir = clipText(dir, shortPathCells, true)
		}
		loc = append(loc, []span{{dir, cAccent}})
	}
	if l.showGit {
		if g := r.gitSpans(l); len(g) > 0 {
			loc = append(loc, g)
		}
	}
	if len(loc) > 0 {
		groups = append(groups, joinWords(loc))
	}

	if l.showTitle && r.title != "" {
		title := r.title
		switch {
		case l.tightTitle:
			title = clipText(title, shortLabelCells, false)
		case l.shortTitle:
			title = clipText(title, shortTitleCells, false)
		}
		groups = append(groups, []span{{title, cSoft}})
	}
	return joinSpans(groups, span{l.groupSep, ""})
}

// gitSpans renders the Git portion of the workspace cluster. The worktree comes
// from Claude Code's input, so it shows even when the Git lookup failed; counts
// and the PR badge need a resolved branch.
func (r identityRow) gitSpans(l identityLayout) []span {
	short := func(s string) string {
		switch {
		case l.shortGit:
			return clipText(s, shortLabelCells, true)
		case l.medGit:
			return clipText(s, medWorktreeCells, true)
		default:
			return s
		}
	}
	var pieces [][]span
	if l.showBranch && r.branch != "" {
		pieces = append(pieces, []span{{short(r.branch), cSoft}})
	}
	if r.worktree != "" {
		pieces = append(pieces, []span{{"wt/", cDim}, {short(r.worktree), cWorktree}})
	}
	if r.git != nil {
		for _, st := range []struct {
			show  bool
			n     int
			glyph string
			color string
		}{
			{l.fileCounts, r.git.Added, "+", cGitAdd},
			{l.fileCounts, r.git.Modified, "~", cGitMod},
			{l.fileCounts, r.git.Deleted, "-", cGitDel},
			{l.aheadBehind, r.git.Ahead, "↑", cGitAhead},
			{l.aheadBehind, r.git.Behind, "↓", cGitBehind},
		} {
			if st.show && st.n > 0 {
				pieces = append(pieces, []span{{fmt.Sprintf("%s%d", st.glyph, st.n), st.color}})
			}
		}
		if l.pr {
			if badge := prBadge(r.pr); len(badge) > 0 {
				pieces = append(pieces, badge)
			}
		}
	}
	return joinWords(pieces)
}

// modelHead is the model name with its fast and thinking-off markers.
func (r identityRow) modelHead() []span {
	head := []span{{r.model, cWhite}}
	if r.fast {
		head = append(head, span{"⚡", cWarn})
	}
	if r.thinkingOff {
		head = append(head, span{"∅", cDim})
	}
	return head
}

func (r identityRow) modelGroup(l identityLayout) []span {
	out := r.modelHead()
	if l.effort && r.effort != "" {
		out = append(out, span{"·", cDim}, span{r.effort, effortColor(r.effort)})
	}
	if l.agent && r.agent != "" {
		out = append(out, span{" ", ""}, span{"[" + r.agent + "]", cDim})
	}
	return out
}

// fitMinimal is the last resort for very narrow rows: the anchored model
// beside the first available identity (title → worktree → directory → branch),
// shrinking the identity first and keeping the identity alone only when both
// cannot fit minimally.
func (r identityRow) fitMinimal(width int) []span {
	var id span
	keepTail := true
	switch {
	case r.title != "":
		id, keepTail = span{r.title, cSoft}, false
	case r.worktree != "":
		id = span{r.worktree, cWorktree}
	case r.dir != "":
		id = span{r.dir, cAccent}
	case r.branch != "":
		id = span{r.branch, cSoft}
	}
	var model []span
	if r.model != "" {
		model = r.modelHead()
	}
	switch {
	case id.text == "":
		return clipSpans(model, width)
	case model == nil:
		return []span{{clipText(id.text, width, keepTail), id.color}}
	}

	const sep = "  "
	const sepCells = 2
	idCells, modelCells := cellWidth(id.text), spansWidth(model)
	minID, minModel := min(idCells, 3), min(modelCells, 4)
	if minID+sepCells+minModel > width {
		return []span{{clipText(id.text, width, keepTail), id.color}}
	}
	idRoom := min(idCells, max(minID, width-sepCells-modelCells))
	modelRoom := width - sepCells - idRoom
	out := append([]span(nil), clipSpans(model, modelRoom)...)
	out = append(out, span{sep, ""}, span{clipText(id.text, idRoom, keepTail), id.color})
	return out
}

// prBadge formats the open-PR badge, e.g. "#1234✓" (or "!1234✓" for a GitLab
// merge request, mirroring Claude Code's own footer). Returns nil when there
// is no PR.
func prBadge(pr *PRInfo) []span {
	if pr == nil || pr.Number <= 0 {
		return nil
	}
	prefix := "#"
	if pr.Kind == "mr" {
		prefix = "!"
	}
	badge := []span{{fmt.Sprintf("%s%d", prefix, pr.Number), cDim}}
	var glyph span
	switch pr.ReviewState {
	case "approved":
		glyph = span{"✓", cGitAdd}
	case "pending":
		glyph = span{"⏳", cGitMod}
	case "changes_requested":
		glyph = span{"✗", cGitDel}
	case "draft":
		glyph = span{"◌", cDim}
	default:
		return badge
	}
	return append(badge, glyph)
}

// --- Row 2: context, quotas, and session ---

// usageRow is row 2's data:
// {rail} {pct}% {tokens}/{window}[↻] [↻ {left} left | ↻ compact!]   5h {pct}% {reset}  7d {pct}% {reset}   ~{cost} {duration}
type usageRow struct {
	known          bool // used_percentage arrived (false before the first API response)
	pct            int  // percentage against display window (effective auto-compact window when capped)
	tokens, denom  int
	capped         bool // auto-compact caps the model's full context window
	color          string
	compactOn      bool
	thresholdPct   int
	warnLeft       int  // >0 when within compact.WarnBefore tokens of triggering
	alert          bool // context has reached the auto-compact threshold
	quotas         [2]*quotaWindow
	cost, duration string
}

// usageLayout selects which parts of row 2 are shown and how.
type usageLayout struct {
	groupSep                string // "   " wide, "  " compact
	bar, pair               bool
	showWarn, shortWarn     bool
	shortAlert, tinyAlert   bool
	reset, window           [2]bool // indexed like usageRow.quotas: 5h, 7d
	cost, duration          bool
}

// quotaWindow is one rate-limit window normalized for display.
type quotaWindow struct {
	label, color string
	pct          int
	reset        string // countdown; empty when the reset time is unknown
}

func newUsageRow(stdin *StdinData, compact CompactInfo, now time.Time) usageRow {
	cw := stdin.ContextWindow
	denom := cw.ContextWindowSize
	capped := compact.Enabled && compact.Capped && compact.Window > 0
	if capped {
		denom = compact.Window
	}

	r := usageRow{
		tokens:       cw.TotalInputTokens,
		denom:        denom,
		capped:       capped,
		compactOn:    compact.Enabled,
		thresholdPct: compact.ThresholdPct,
	}
	if cw.UsedPercentage != nil {
		r.known = true
		if capped && denom > 0 && r.tokens > 0 && !versionAtLeast(stdin.Version, 2, 1, 336) {
			r.pct = min(100, max(0, (r.tokens*100+denom/2)/denom))
		} else {
			r.pct = int(*cw.UsedPercentage)
		}
		if compact.Enabled {
			if compact.ThresholdTokens > 0 {
				if r.tokens >= compact.ThresholdTokens {
					r.alert = true
				} else if compact.WarnBefore > 0 && compact.ThresholdTokens-r.tokens <= compact.WarnBefore {
					r.warnLeft = compact.ThresholdTokens - r.tokens
				}
			} else if r.pct >= compact.ThresholdPct {
				r.alert = true
			}
		}
		r.color = contextColor(r.pct, r.tokens)
		if r.alert {
			r.color = cCrit
		}
	}
	if rl := stdin.RateLimits; rl != nil {
		r.quotas[0] = newQuotaWindow("5h", fiveHourWindowSecs, rl.FiveHour, now)
		r.quotas[1] = newQuotaWindow("7d", sevenDayWindowSecs, rl.SevenDay, now)
	}
	if usd := stdin.Cost.TotalCostUSD; usd > 0 {
		r.cost = FormatCost(usd)
	}
	if ms := stdin.Cost.TotalDurationMs; ms > 0 {
		r.duration = FormatDuration(ms / 1000)
	}
	return r
}

// newQuotaWindow normalizes a rate-limit window. It returns nil when the
// window is absent, its percentage is null or outside 0–100, or its supplied
// reset time has already passed. An unusable reset time keeps the percentage
// without a countdown.
func newQuotaWindow(label string, windowSecs int, w *RateLimitWindow, now time.Time) *quotaWindow {
	if w == nil || w.UsedPercentage == nil {
		return nil
	}
	used := *w.UsedPercentage
	if !(used >= 0 && used <= 100) { // also rejects NaN
		return nil
	}
	pct := int(used)
	var resetsAt time.Time
	if w.ResetsAt != nil && *w.ResetsAt > 0 && *w.ResetsAt < maxResetEpoch {
		sec, frac := math.Modf(*w.ResetsAt)
		resetsAt = time.Unix(int64(sec), int64(frac*1e9))
		if !resetsAt.After(now) {
			return nil
		}
	}
	q := &quotaWindow{label: label, pct: pct, color: usageColor(pct, windowSecs, resetsAt, now)}
	if !resetsAt.IsZero() {
		q.reset = FormatResetTime(resetsAt, now)
	}
	return q
}

// maxResetEpoch bounds plausible resets_at values (year ~2286) so a garbage
// value can't overflow the int64 conversion.
const maxResetEpoch = 1e10

func (r usageRow) fit(width int, wide bool) []span {
	sep := "  "
	if wide {
		sep = "   "
	}
	l := usageLayout{
		groupSep: sep,
		bar:      wide,
		pair:     true,
		showWarn: true,
		reset:    [2]bool{true, true},
		window:   [2]bool{true, true},
		cost:     wide,
		duration: wide,
	}
	build := func() []span { return r.build(l) }
	// Parts shed to fit come back, most important first, where they still fit.
	row, ok := fitSteps(width, build, []shed{
		{&l.duration, false},
		{&l.cost, false},
		{&l.bar, false},
		{&l.shortWarn, true},
		{&l.reset[1], false},
		{&l.reset[0], false},
		{&l.pair, false},
		{&l.showWarn, false},
		{&l.shortAlert, true},
		{&l.window[1], false},
		{&l.window[0], false},
		{&l.tinyAlert, true},
	}, true)
	if ok {
		return row
	}
	// Only the context group is left: clip it, keeping a crossed threshold's
	// "!" in the final cell.
	if r.alert {
		return append(clipSpans(row[:len(row)-1], width-1), row[len(row)-1])
	}
	return clipSpans(row, width)
}

func (r usageRow) build(l usageLayout) []span {
	return joinSpans([][]span{r.contextGroup(l), r.quotaGroup(l), r.sessionGroup(l)}, span{l.groupSep, ""})
}

func (r usageRow) contextGroup(l usageLayout) []span {
	tickPct := -1
	if r.compactOn {
		tickPct = r.thresholdPct
	}
	if !r.known {
		var out []span
		if l.bar {
			out = append(out, buildProgressBar(0, contextBarWidth, cOK, tickPct, false)...)
			out = append(out, span{" ", ""})
		}
		return append(out, span{"—", cDim})
	}

	var pieces [][]span
	if l.bar {
		pieces = append(pieces, buildProgressBar(r.pct, contextBarWidth, r.color, tickPct, r.warnLeft > 0 || r.alert))
	}

	pctSpan := []span{{fmt.Sprintf("%d%%", r.pct), r.color}}
	if r.alert && l.tinyAlert {
		pctSpan = append(pctSpan, span{"!", cWarn})
	}
	pieces = append(pieces, pctSpan)

	if l.pair && r.denom > 0 {
		pair := FormatTokens(r.tokens) + "/" + FormatTokens(r.denom)
		if r.capped {
			pair += "↻"
		}
		pieces = append(pieces, []span{{pair, cDim}})
	}

	switch {
	case r.alert && l.tinyAlert:
		// "!" already attached to pctSpan above.
	case r.alert && l.shortAlert:
		pieces = append(pieces, []span{{"↻!", cWarn}})
	case r.alert:
		pieces = append(pieces, []span{{"↻ compact!", cWarn}})
	case r.warnLeft > 0 && l.showWarn:
		if l.shortWarn {
			pieces = append(pieces, []span{{"↻" + FormatTokens(r.warnLeft), cWarn}})
		} else {
			pieces = append(pieces, []span{{"↻ " + FormatTokens(r.warnLeft) + " left", cWarn}})
		}
	}

	return joinWords(pieces)
}

func (r usageRow) quotaGroup(l usageLayout) []span {
	var wins [][]span
	for i, q := range r.quotas {
		if q == nil || !l.window[i] {
			continue
		}
		sub := []span{{q.label + " ", cDim}, {fmt.Sprintf("%d%%", q.pct), q.color}}
		if q.reset != "" && l.reset[i] {
			sub = append(sub, span{" " + q.reset, cDim})
		}
		wins = append(wins, sub)
	}
	return joinSpans(wins, span{"  ", ""})
}

func (r usageRow) sessionGroup(l usageLayout) []span {
	var pieces [][]span
	if l.cost && r.cost != "" {
		pieces = append(pieces, []span{{"~", cDim}, {r.cost, cSoft}})
	}
	if l.duration && r.duration != "" {
		pieces = append(pieces, []span{{r.duration, cDim}})
	}
	return joinWords(pieces)
}
