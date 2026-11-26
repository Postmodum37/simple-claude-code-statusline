package main

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"
)

// --- Color constants (Tokyo Night palette) ---

const (
	cReset     = "\033[0m"
	cAccent    = "\033[38;5;111m" // bright blue
	cMuted     = "\033[38;5;146m" // muted text
	cWhite     = "\033[38;5;254m" // white
	cOK        = "\033[38;5;114m" // green (0-50%)
	cWarn      = "\033[38;5;214m" // yellow (51-75%)
	cHigh      = "\033[38;5;208m" // orange (76-90%)
	cCrit      = "\033[38;5;196m" // red (91%+)
	cGitAdd    = "\033[38;5;114m" // green
	cGitMod    = "\033[38;5;214m" // yellow
	cGitDel    = "\033[38;5;196m" // red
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
// on the cost gradient. Unknown levels fall back to muted for forward
// compatibility with future tiers.
func effortColor(level string) string {
	switch level {
	case "low":
		return cMuted
	case "medium":
		return cWhite
	case "high":
		return cWarn
	case "xhigh":
		return cHigh
	case "max":
		return cCrit
	case "auto":
		return cAccent
	default:
		return cMuted
	}
}

// --- Progress bar ---

// contextBarWidth is the wide row's context bar length in cells.
const contextBarWidth = 8

// buildProgressBar renders a bar of width cells as a filled span in color and
// a muted track.
func buildProgressBar(pct, width int, color string) (fill, track span) {
	filled := min(max(pct*width/100, 0), width)
	return span{strings.Repeat("▓", filled), color}, span{strings.Repeat("░", width-filled), cMuted}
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

// Label limits applied before identifying groups are dropped.
const (
	shortLabelCells = 12 // title, branch, worktree
	shortPathCells  = 14 // directory
)

// identityRow is row 1's data: {title} │ {dir} │ {branch} [wt:{name}] {git status} {PR} │ {model}[⚡][∅] · {effort} [{agent}]
type identityRow struct {
	title, dir, branch, worktree string
	git                          *GitStatus // nil unless a branch was resolved
	pr                           *PRInfo
	model, effort, agent         string
	fast, thinkingOff            bool
}

// identityLayout selects which parts of row 1 are shown and how.
type identityLayout struct {
	attachEffort                         bool // "Opus 5.5·high" instead of "Opus 5.5 · high"
	agent, fileCounts, aheadBehind, pr   bool
	shortTitle, shortBranch, shortDir    bool
	showBranch, effort, showDir, showGit bool
}

func newIdentityRow(stdin *StdinData, git *GitStatus, home string) identityRow {
	dir := stdin.Workspace.CurrentDir
	if dir == "" {
		dir = stdin.CWD
	}
	r := identityRow{
		title: cleanLabel(stdin.SessionName),
		dir:   cleanLabel(AbbreviatePath(dir, stdin.Workspace.ProjectDir, home)),
		pr:    stdin.PR,
		model: cleanLabel(ModelDisplayName(stdin.Model.ID, stdin.Model.DisplayName)),
		agent: cleanLabel(stdin.Agent.Name),
		fast:  stdin.FastMode,
		// Thinking is on by default (and can't be disabled on some models),
		// so only the exception is marked.
		thinkingOff: stdin.Thinking != nil && !stdin.Thinking.Enabled,
	}
	if git != nil {
		if branch := cleanLabel(git.Branch); branch != "" {
			r.branch, r.git = branch, git
		}
	}
	r.worktree = cleanLabel(stdin.Workspace.GitWorktree)
	if stdin.Worktree != nil {
		if name := cleanLabel(stdin.Worktree.Name); name != "" {
			r.worktree = name
		}
	}
	if stdin.Effort != nil {
		r.effort = cleanLabel(stdin.Effort.Level)
	}
	return r
}

func (r identityRow) fit(width int, wide bool) []span {
	l := identityLayout{
		attachEffort: !wide,
		agent:        wide,
		fileCounts:   wide,
		aheadBehind:  true,
		pr:           true,
		showBranch:   true,
		effort:       true,
		showDir:      true,
		showGit:      true,
	}
	build := func() []span { return r.build(l) }
	if len(build()) == 0 {
		return clipSpans([]span{{"Model —", cMuted}}, width)
	}
	steps := []shed{
		{&l.agent, false},
		{&l.fileCounts, false},
		{&l.aheadBehind, false},
		{&l.pr, false},
		{&l.shortTitle, true},
		{&l.shortBranch, true},
		{&l.shortDir, true},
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

// fitTitledGit keeps title │ Git │ model in a narrow titled row after the
// directory is gone. The Git label (worktree, else branch) gives way first:
// the title keeps up to 12 cells as long as the Git label can still show at
// least minTitledGitCells, then the title shrinks to that floor too. Floors
// are measured cells, so wide characters can't leave a label a cell short.
func (r identityRow) fitTitledGit(width int) ([]span, bool) {
	name, color, pre, post := r.branch, cAccent, "", ""
	if r.worktree != "" {
		name, color, pre, post = r.worktree, cMuted, "[wt:", "]"
	}
	if r.title == "" || name == "" {
		return nil, false
	}
	var model []span
	room := width - 3 - cellWidth(pre+post) // one " │ " between title and Git
	if r.model != "" {
		model = r.modelHead()
		room -= 3 + spansWidth(model)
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
		groups := []group{{{{title, cWhite}}}, {{{pre + git + post, color}}}}
		if model != nil {
			groups = append(groups, group{model})
		}
		return joinGroups(groups), true
	}
	return nil, false
}

func (r identityRow) build(l identityLayout) []span {
	var groups []group
	if r.title != "" {
		title := r.title
		if l.shortTitle {
			title = clipText(title, shortLabelCells, false)
		}
		groups = append(groups, group{{{title, cWhite}}})
	}
	if l.showDir && r.dir != "" {
		dir := r.dir
		if l.shortDir {
			dir = clipText(dir, shortPathCells, true)
		}
		groups = append(groups, group{{{dir, cAccent}}})
	}
	if l.showGit {
		groups = append(groups, group{r.gitSpans(l)})
	}
	if r.model != "" {
		groups = append(groups, r.modelGroup(l))
	}
	return joinGroups(groups)
}

// gitSpans renders the Git group. The worktree comes from Claude Code's input,
// so it shows even when the Git lookup failed; counts and the PR badge need a
// resolved branch.
func (r identityRow) gitSpans(l identityLayout) []span {
	short := func(s string) string {
		if l.shortBranch {
			return clipText(s, shortLabelCells, true)
		}
		return s
	}
	var pieces [][]span
	if l.showBranch && r.branch != "" {
		pieces = append(pieces, []span{{short(r.branch), cAccent}})
	}
	if r.worktree != "" {
		pieces = append(pieces, []span{{"[wt:" + short(r.worktree) + "]", cMuted}})
	}
	if r.git != nil {
		for _, st := range []struct {
			show  bool
			n     int
			glyph string
			color string
		}{
			{l.fileCounts, r.git.Added, "✚", cGitAdd},
			{l.fileCounts, r.git.Modified, "●", cGitMod},
			{l.fileCounts, r.git.Deleted, "✖", cGitDel},
			{l.aheadBehind, r.git.Ahead, "↑", cGitAhead},
			{l.aheadBehind, r.git.Behind, "↓", cGitBehind},
		} {
			if st.show && st.n > 0 {
				pieces = append(pieces, []span{{fmt.Sprintf("%s%d", st.glyph, st.n), st.color}})
			}
		}
		if l.pr {
			pieces = append(pieces, prBadge(r.pr))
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
		head = append(head, span{"∅", cMuted})
	}
	return head
}

func (r identityRow) modelGroup(l identityLayout) group {
	g := group{r.modelHead()}
	if l.effort && r.effort != "" {
		effort := span{r.effort, effortColor(r.effort)}
		if l.attachEffort {
			g[0] = append(g[0], span{"·", cMuted}, effort)
		} else {
			g = append(g, []span{effort})
		}
	}
	if l.agent && r.agent != "" {
		last := len(g) - 1
		g[last] = append(g[last], span{" ", ""}, span{"[" + r.agent + "]", cMuted})
	}
	return g
}

// fitMinimal is the last resort for very narrow rows: the first available
// identity (title → worktree → directory → branch) beside the model, shrinking
// the identity first and dropping the model only when neither fits minimally.
func (r identityRow) fitMinimal(width int) []span {
	var id span
	keepTail := true
	switch {
	case r.title != "":
		id, keepTail = span{r.title, cWhite}, false
	case r.worktree != "":
		id = span{r.worktree, cMuted}
	case r.dir != "":
		id = span{r.dir, cAccent}
	case r.branch != "":
		id = span{r.branch, cAccent}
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

	const sepCells = 3 // " │ "
	idCells, modelCells := cellWidth(id.text), spansWidth(model)
	minID, minModel := min(idCells, 2), min(modelCells, 2)
	if minID+sepCells+minModel > width {
		return []span{{clipText(id.text, width, keepTail), id.color}}
	}
	idRoom := min(idCells, max(minID, width-sepCells-modelCells))
	out := []span{{clipText(id.text, idRoom, keepTail), id.color}, {" │ ", cMuted}}
	return append(out, clipSpans(model, width-sepCells-idRoom)...)
}

// prBadge formats the open-PR badge, e.g. "#1234 ⏳" (or "!1234 ⏳" for a
// GitLab merge request, mirroring Claude Code's own footer). Returns nil when
// there is no PR.
func prBadge(pr *PRInfo) []span {
	if pr == nil || pr.Number <= 0 {
		return nil
	}
	prefix := "#"
	if pr.Kind == "mr" {
		prefix = "!"
	}
	badge := []span{{fmt.Sprintf("%s%d", prefix, pr.Number), cMuted}}
	var glyph span
	switch pr.ReviewState {
	case "approved":
		glyph = span{"✓", cGitAdd}
	case "pending":
		glyph = span{"⏳", cGitMod}
	case "changes_requested":
		glyph = span{"✗", cGitDel}
	case "draft":
		glyph = span{"◌", cMuted}
	default:
		return badge
	}
	return append(badge, span{" ", ""}, glyph)
}

// --- Row 2: context and limits ---

// usageRow is row 2's data: Ctx {bar} {tokens}/{max} · {pct}% · compact ~N% │ 5h N% ({reset}) · 7d N% ({reset}) │ Est ${cost} · {duration}
type usageRow struct {
	known          bool // used_percentage arrived (false before the first API response)
	pct            int
	tokens, size   int
	color          string
	compactOn      bool
	threshold      int
	alert          bool // context has reached the auto-compact threshold
	quotas         [2]*quotaWindow
	cost, duration string
}

// usageLayout selects which parts of row 2 are shown and how.
type usageLayout struct {
	label, bar, pair, pct, estimate bool
	parenReset, shortAlert          bool
	reset, window                   [2]bool // indexed like usageRow.quotas: 5h, 7d
	cost, duration                  bool
}

// quotaWindow is one rate-limit window normalized for display.
type quotaWindow struct {
	label, color string
	pct          int
	reset        string // countdown; empty when the reset time is unknown
}

func newUsageRow(stdin *StdinData, compact CompactInfo, now time.Time) usageRow {
	cw := stdin.ContextWindow
	r := usageRow{
		tokens:    cw.TotalInputTokens,
		size:      cw.ContextWindowSize,
		compactOn: compact.Enabled,
		threshold: compact.ThresholdPct,
	}
	if cw.UsedPercentage != nil {
		r.known = true
		r.pct = int(*cw.UsedPercentage)
		r.color = contextColor(r.pct, r.tokens)
		r.alert = compact.Enabled && r.pct >= compact.ThresholdPct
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
// reset time has already passed (Claude Code drops such windows itself; older
// payloads may still carry them). An unusable reset time keeps the percentage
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
	l := usageLayout{
		label:      true,
		bar:        wide,
		pair:       true,
		pct:        wide,
		estimate:   wide,
		parenReset: wide,
		reset:      [2]bool{true, true},
		window:     [2]bool{true, true},
		cost:       wide,
		duration:   wide,
	}
	build := func() []span { return r.build(l) }
	// Parts shed to fit come back, most important first, where they still
	// fit: once the windows are gone, "Ctx 97%!" can return in 8 cells.
	row, ok := fitSteps(width, build, []shed{
		{&l.duration, false},
		{&l.cost, false},
		{&l.estimate, false},
		{&l.bar, false},
		{&l.parenReset, false},
		{&l.pct, false},
		{&l.reset[1], false},
		{&l.reset[0], false},
		{&l.pair, false},
		{&l.shortAlert, true},
		{&l.label, false},
		{&l.window[1], false},
		{&l.window[0], false},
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
	return joinGroups([]group{r.contextGroup(l), r.quotaGroup(l), r.sessionGroup(l)})
}

func (r usageRow) contextGroup(l usageLayout) group {
	var head []span
	if l.label {
		head = append(head, span{"Ctx ", cMuted})
	}
	if !r.known {
		g := group{append(head, span{"—", cMuted})}
		if r.compactOn && l.estimate {
			g = append(g, []span{{fmt.Sprintf("compact ~%d%%", r.threshold), cMuted}})
		}
		return g
	}

	if l.bar {
		fill, track := buildProgressBar(r.pct, contextBarWidth, r.color)
		head = append(head, fill, track, span{" ", ""})
	}
	pct := span{fmt.Sprintf("%d%%", r.pct), r.color}
	g := group{head}
	if l.pair && r.size > 0 {
		g[0] = append(g[0], span{FormatTokens(r.tokens), r.color}, span{"/", cMuted}, span{FormatTokens(r.size), cMuted})
		if l.pct {
			g = append(g, []span{pct})
		}
	} else {
		g[0] = append(g[0], pct)
	}

	switch {
	case r.alert && l.shortAlert:
		last := len(g) - 1
		g[last] = append(g[last], span{"!", cWarn})
	case r.alert:
		g = append(g, []span{{"compact!", cWarn}})
	case r.compactOn && l.estimate:
		g = append(g, []span{{fmt.Sprintf("compact ~%d%%", r.threshold), cMuted}})
	}
	return g
}

func (r usageRow) quotaGroup(l usageLayout) group {
	var g group
	for i, q := range r.quotas {
		if q == nil || !l.window[i] {
			continue
		}
		sub := []span{{q.label + " " + fmt.Sprintf("%d%%", q.pct), q.color}}
		if q.reset != "" && l.reset[i] {
			reset := q.reset
			if l.parenReset {
				reset = "(" + reset + ")"
			}
			sub = append(sub, span{" ", ""}, span{reset, cMuted})
		}
		g = append(g, sub)
	}
	return g
}

func (r usageRow) sessionGroup(l usageLayout) group {
	var g group
	if l.cost && r.cost != "" {
		g = append(g, []span{{"Est ", cMuted}, {r.cost, cWhite}})
	}
	if l.duration && r.duration != "" {
		g = append(g, []span{{r.duration, cWhite}})
	}
	return g
}
