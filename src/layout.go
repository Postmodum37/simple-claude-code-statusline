package main

import (
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// renderOptions carries the per-invocation environment the renderer needs.
type renderOptions struct {
	width int       // content cells available per row (see contentWidth)
	home  string    // $HOME, for path abbreviation
	now   time.Time // one clock reading shared by every countdown
}

// span is a run of text in one color. Rows are measured as plain spans and
// painted only once they fit, so ANSI codes never count toward width.
type span struct {
	text, color string
}

const (
	defaultColumns = 80 // when COLUMNS is missing or malformed
	hostReserve    = 4  // columns Claude Code keeps beside the statusline
	wideMinWidth   = 72 // content cells at which rows start in their wide form
)

// contentWidth converts Claude Code's COLUMNS value into the cell budget for
// each row: COLUMNS − 4, defaulting to 80 columns, never below one cell.
func contentWidth(columns string) int {
	n, err := strconv.Atoi(strings.TrimSpace(columns))
	if err != nil || n <= 0 {
		n = defaultColumns
	}
	return max(n-hostReserve, 1)
}

// cleanLabel makes untrusted text safe to measure and print: invalid UTF-8
// becomes U+FFFD, control characters become spaces, bidi controls are
// removed, and whitespace is trimmed and collapsed. Combining marks and emoji
// joiners are kept. Text that occupies no cells (zero-width characters, a lone
// combining mark) comes back empty, so it counts as absent.
func cleanLabel(text string) string {
	var b strings.Builder
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		text = text[size:]
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteRune(utf8.RuneError)
		case isBidiControl(r):
		case unicode.IsControl(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	// Only spaces taking cells means nothing visible (e.g. "\u200B \u2060").
	if cellWidth(strings.ReplaceAll(out, " ", "")) == 0 {
		return ""
	}
	return out
}

// isBidiControl reports the invisible marks, embeddings, overrides and
// isolates that can reorder surrounding terminal text.
func isBidiControl(r rune) bool {
	switch {
	case r == '؜', r == '‎', r == '‏':
		return true
	case r >= '‪' && r <= '‮':
		return true
	case r >= '⁦' && r <= '⁩':
		return true
	}
	return false
}

// cellWidth is the number of terminal cells text occupies.
func cellWidth(text string) int {
	return uniseg.StringWidth(text)
}

// grapheme is one user-perceived character and its cell width.
type grapheme struct {
	text  string
	width int
}

func graphemes(text string) []grapheme {
	var out []grapheme
	state := -1
	for len(text) > 0 {
		var cluster string
		var w int
		cluster, text, w, state = uniseg.FirstGraphemeClusterInString(text, state)
		out = append(out, grapheme{cluster, w})
	}
	return out
}

// clipText shortens text to at most width cells on grapheme boundaries,
// marking the cut with "…" (no space beside it). keepTail keeps the end
// (paths, branches) instead of the beginning (titles).
func clipText(text string, width int, keepTail bool) string {
	if cellWidth(text) <= width {
		return text
	}
	if width <= 0 {
		return ""
	}
	gs := graphemes(text)
	if !keepTail {
		return joinGraphemes(gs[:headFit(gs, width-1)]) + "…"
	}
	start, used := len(gs), 0
	for start > 0 && used+gs[start-1].width <= width-1 {
		start--
		used += gs[start].width
	}
	for start < len(gs) && gs[start].text == " " {
		start++
	}
	return "…" + joinGraphemes(gs[start:])
}

// headFit counts the leading graphemes that fit in room cells, leaving out
// trailing spaces so an ellipsis sits against the text.
func headFit(gs []grapheme, room int) int {
	n, used := 0, 0
	for n < len(gs) && used+gs[n].width <= room {
		used += gs[n].width
		n++
	}
	for n > 0 && gs[n-1].text == " " {
		n--
	}
	return n
}

func joinGraphemes(gs []grapheme) string {
	var b strings.Builder
	for _, g := range gs {
		b.WriteString(g.text)
	}
	return b.String()
}

// clipSpans keeps the beginning of a colored row within width cells, ending
// in a muted "…" when anything was cut. Graphemes are found in the joined
// text, so a cluster spanning two spans is kept or cut whole.
func clipSpans(spans []span, width int) []span {
	if spansWidth(spans) <= width {
		return spans
	}
	if width <= 0 {
		return nil
	}
	gs := graphemes(plainText(spans))
	keep := len(joinGraphemes(gs[:headFit(gs, width-1)])) // bytes
	var out []span
	for _, s := range spans {
		if keep <= 0 {
			break
		}
		if len(s.text) > keep {
			out = append(out, span{s.text[:keep], s.color})
			break
		}
		out = append(out, s)
		keep -= len(s.text)
	}
	return append(out, span{"…", cMuted})
}

func plainText(spans []span) string {
	var b strings.Builder
	for _, s := range spans {
		b.WriteString(s.text)
	}
	return b.String()
}

func spansWidth(spans []span) int {
	return cellWidth(plainText(spans))
}

// group is one " │ "-separated section of a row; its non-empty subgroups are
// joined with " · ".
type group [][]span

// joinGroups flattens the populated groups of a row with their separators, so
// a missing value never leaves an orphan separator.
func joinGroups(groups []group) []span {
	var out []span
	for _, g := range groups {
		var subs [][]span
		for _, sub := range g {
			if len(sub) > 0 {
				subs = append(subs, sub)
			}
		}
		if len(subs) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, span{" │ ", cMuted})
		}
		for i, sub := range subs {
			if i > 0 {
				out = append(out, span{" · ", cMuted})
			}
			out = append(out, sub...)
		}
	}
	return out
}

// joinWords joins pieces with plain spaces.
func joinWords(pieces [][]span) []span {
	var out []span
	for _, p := range pieces {
		if len(p) == 0 {
			continue
		}
		if len(out) > 0 {
			out = append(out, span{" ", ""})
		}
		out = append(out, p...)
	}
	return out
}

// shed is one degradation step: it sets a layout flag to the value that
// hides or shortens a part of the row.
type shed struct {
	flag *bool
	to   bool
}

// fitSteps builds a row, then applies the steps in order, least important
// first, rebuilding after each, until the row fits in width cells. With
// restore, it then gives back each part it shed, most important first,
// wherever that part still fits. It reports whether the row fits.
func fitSteps(width int, build func() []span, steps []shed, restore bool) ([]span, bool) {
	row := build()
	before := make([]bool, len(steps))
	n := 0
	for ; n < len(steps) && spansWidth(row) > width; n++ {
		before[n] = *steps[n].flag
		*steps[n].flag = steps[n].to
		row = build()
	}
	if spansWidth(row) > width {
		return row, false
	}
	for i := n - 1; restore && i >= 0; i-- {
		if before[i] == steps[i].to {
			continue // the step changed nothing
		}
		*steps[i].flag = before[i]
		if candidate := build(); spansWidth(candidate) <= width {
			row = candidate
		} else {
			*steps[i].flag = steps[i].to
		}
	}
	return row, true
}

// paintSpans writes spans with their colors; it owns every color reset.
func paintSpans(w io.Writer, spans []span) {
	var b strings.Builder
	for _, s := range spans {
		if s.text == "" {
			continue
		}
		if s.color == "" {
			b.WriteString(s.text)
			continue
		}
		b.WriteString(paint(s.color, s.text))
	}
	io.WriteString(w, b.String())
}
