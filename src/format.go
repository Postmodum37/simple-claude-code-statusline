package main

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// FormatTokens formats a token count with human-readable suffixes.
// e.g., 42000 → "42k", 1000000 → "1m"
func FormatTokens(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%dm", n/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

// FormatDuration formats seconds into a human-readable duration.
// Days: "1d0h", Hours: "1h5m", Minutes: "3m". Negative values clamped to 0.
func FormatDuration(secs int) string {
	if secs < 0 {
		secs = 0
	}
	mins := secs / 60
	hours := mins / 60
	days := hours / 24

	if days > 0 {
		return fmt.Sprintf("%dd%dh", days, hours%24)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh%dm", hours, mins%60)
	}
	return fmt.Sprintf("%dm", mins)
}

// FormatCost formats a USD cost for display.
// Returns empty string for zero. Uses 2 decimal places under $10, integer above.
func FormatCost(usd float64) string {
	if usd == 0 {
		return ""
	}
	intPart := int(math.Floor(usd))
	if intPart >= 10 {
		return fmt.Sprintf("$%d", intPart)
	}
	return fmt.Sprintf("$%.2f", usd)
}

// FormatResetTime formats a reset time relative to now.
// Skips zero sub-units (e.g., 2h exactly → "2h", not "2h0m").
// Returns "0m" for past times.
func FormatResetTime(resetsAt, now time.Time) string {
	diff := int(resetsAt.Sub(now).Seconds())
	if diff < 0 {
		return "0m"
	}

	days := diff / 86400
	hours := (diff % 86400) / 3600
	mins := (diff % 3600) / 60

	if days > 0 {
		if hours > 0 {
			return fmt.Sprintf("%dd%dh", days, hours)
		}
		return fmt.Sprintf("%dd", days)
	}
	if hours > 0 {
		if mins > 0 {
			return fmt.Sprintf("%dh%dm", hours, mins)
		}
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dm", mins)
}

// AbbreviatePath abbreviates a directory path for display.
// Inside the project (cwd is projectDir or below it), it shows
// "repoName/relative". Otherwise it uses fish-style abbreviation: the home
// directory becomes "~" (unless home is "/", which would turn every path into
// "~/…"), intermediate segments shrink to their first character
// (hidden dirs keep dot + first character), and the last segment stays full.
// Containment is by whole path components, so /work/app2 is not inside /work/app.
func AbbreviatePath(cwd, projectDir, home string) string {
	if cwd == "" {
		return ""
	}
	if rel, ok := pathWithin(cwd, projectDir); ok {
		name := filepath.Base(filepath.Clean(projectDir))
		switch {
		case rel == "":
			return name
		case name == "/":
			return "/" + rel
		}
		return name + "/" + rel
	}

	display := cwd
	if rel, ok := pathWithin(cwd, home); ok && filepath.Clean(home) != "/" {
		display = "~"
		if rel != "" {
			display += "/" + rel
		}
	}

	var segments []string
	for _, p := range strings.Split(display, "/") {
		if p != "" {
			segments = append(segments, p)
		}
	}
	startsWithSlash := strings.HasPrefix(display, "/")

	// Short paths (two parts or fewer, counting a leading "/") show as-is:
	// "/tmp" and "~/foo" stay whole.
	totalParts := len(segments)
	if startsWithSlash {
		totalParts++
	}
	if totalParts <= 2 {
		return display
	}

	var b strings.Builder
	if startsWithSlash {
		b.WriteString("/")
	}
	for _, seg := range segments[:len(segments)-1] {
		b.WriteString(abbreviateSegment(seg))
		b.WriteString("/")
	}
	b.WriteString(segments[len(segments)-1])
	return b.String()
}

// pathWithin reports whether path is base or below it, comparing whole path
// components, and returns the remainder relative to base ("" when equal).
func pathWithin(path, base string) (string, bool) {
	if base == "" {
		return "", false
	}
	path, base = filepath.Clean(path), filepath.Clean(base)
	if path == base {
		return "", true
	}
	prefix := base
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	if strings.HasPrefix(path, prefix) {
		return path[len(prefix):], true
	}
	return "", false
}

// abbreviateSegment keeps the first character of a path segment (whole runes,
// never a partial UTF-8 sequence); hidden directories keep the dot too.
func abbreviateSegment(seg string) string {
	if seg == "~" {
		return seg
	}
	n := 1
	if strings.HasPrefix(seg, ".") {
		n = 2
	}
	end := 0
	for i := 0; i < n && end < len(seg); i++ {
		_, size := utf8.DecodeRuneInString(seg[end:])
		end += size
	}
	return seg[:end]
}
