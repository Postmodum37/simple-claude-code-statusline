package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// CompactConfig points at the files Claude Code consults for auto-compact
// configuration. All paths are optional; missing files are ignored.
type CompactConfig struct {
	// ClaudeJSONPath is the global config (~/.claude.json). Claude Code
	// still honors `autoCompactEnabled` here when no settings file sets it,
	// and caches server-provided per-model auto-compact windows, clientData,
	// and GrowthBook feature flags here.
	ClaudeJSONPath string
	// SettingsPaths are settings.json files ordered from lowest to highest
	// precedence (user → project → local → managed). `autoCompactEnabled`,
	// `autoCompactWindow`, and `modelSettings.<model>.autoCompactWindow` in a
	// higher-precedence file win.
	SettingsPaths []string
	// ModelID selects per-model overrides in settings.json and ~/.claude.json,
	// and identifies current native-1M models whose default "auto" window is 400k.
	ModelID string
	// ClaudeVersion is the CLI version from stdin JSON (e.g. "2.1.358").
	// Payloads from v2.1.336+ compute UsedPercentage against the live active
	// auto-compact window rather than context_window_size.
	ClaudeVersion string
	// UsedPercentage and TotalInputTokens optionally supply the live context
	// usage from stdin JSON. Since Claude Code v2.1.336, UsedPercentage divides
	// by the active auto-compact window, letting auto-resolved windows track
	// sessions raised past 400k (e.g. >180k fixed load, resumed >400k threads,
	// scheduled tasks) or launched with --autocompact.
	UsedPercentage   *float64
	TotalInputTokens int
}

// DefaultCompactConfig builds the config for the current user/project,
// mirroring Claude Code's settings precedence as of v2.1.358.
func DefaultCompactConfig(home, projectDir, modelID string) CompactConfig {
	cfg := CompactConfig{
		ClaudeJSONPath: filepath.Join(home, ".claude.json"),
		ModelID:        modelID,
	}
	cfg.SettingsPaths = append(cfg.SettingsPaths, filepath.Join(home, ".claude", "settings.json"))
	if projectDir != "" {
		cfg.SettingsPaths = append(cfg.SettingsPaths,
			filepath.Join(projectDir, ".claude", "settings.json"),
			filepath.Join(projectDir, ".claude", "settings.local.json"),
		)
	}
	switch runtime.GOOS {
	case "darwin":
		cfg.SettingsPaths = append(cfg.SettingsPaths, "/Library/Application Support/ClaudeCode/managed-settings.json")
	case "linux":
		cfg.SettingsPaths = append(cfg.SettingsPaths, "/etc/claude-code/managed-settings.json")
	}
	return cfg
}

// CompactInfo holds resolved auto-compact state for the context bar.
type CompactInfo struct {
	Enabled         bool
	Window          int  // effective auto-compact window in tokens (<= contextWindowSize)
	Capped          bool // true when Window < contextWindowSize
	ThresholdTokens int  // token count at which auto-compact fires
	ThresholdPct    int  // ThresholdTokens as % of Window (0-100)
	WarnBefore      int  // tokens before ThresholdTokens at which warning begins
}

// Auto-compact constants, verified against Claude Code v2.1.358.
const (
	compactOutputReserve     = 20000  // reserved for the model's response (capped by CLAUDE_CODE_MAX_OUTPUT_TOKENS)
	compactBuffer            = 13000  // auto-compact fires this many tokens before the effective window fills
	compactWarnBefore        = 20000  // Claude Code warns this many tokens before the threshold (Hns in ywt)
	compactWindowMin         = 100000 // smallest accepted autoCompactWindow / CLAUDE_CODE_AUTO_COMPACT_WINDOW
	compactWindowMax         = 1000000
	defaultAutoCompactWindow = 400000 // v2.1.334+ default "auto" window on current native-1M models
	jauntyBreezeMin          = 300000 // minimum accepted value for legacy tengu_jaunty_breeze (Opus 5.5)
)

// GetCompactThreshold resolves the auto-compact window and threshold for the
// given context window size, replicating Claude Code v2.1.358's resolution:
//
//	enabled   = !DISABLE_AUTO_COMPACT && !DISABLE_COMPACT && autoCompactEnabled (settings.json, then legacy ~/.claude.json; default true)
//	window    = min(contextWindowSize, CLAUDE_CODE_AUTO_COMPACT_WINDOW (numeric or k/M shorthand, clamped 100k–1M)
//	              | settings.json (modelSettings.<model>.autoCompactWindow → autoCompactWindow)
//	              | clientDataCacheSlots.rowan_thicket → autoCompactWindowsCache
//	              | GrowthBook experiment cache (tengu_jaunty_breeze / tengu_amber_redwood*)
//	              | 400k built-in "auto" default on current native-1M models)
//	            reconciled against live (TotalInputTokens, UsedPercentage) when present
//	effective = window − min(maxOutputTokens, 20000)
//	threshold = effective − 13000   (CLAUDE_AUTOCOMPACT_PCT_OVERRIDE can only lower it)
//
// ThresholdPct is relative to the resolved Window (so a 400k cap on a 1M model
// reports Window=400000, Capped=true, ThresholdTokens=367000, ThresholdPct=91).
func GetCompactThreshold(contextWindowSize int, cfg CompactConfig) CompactInfo {
	if contextWindowSize <= 0 {
		return CompactInfo{}
	}

	// 1. Kill switches.
	if envTruthy(os.Getenv("DISABLE_AUTO_COMPACT")) || envTruthy(os.Getenv("DISABLE_COMPACT")) {
		return CompactInfo{}
	}

	// 2. autoCompactEnabled: settings files (highest precedence wins), then
	//    legacy ~/.claude.json, default true.
	settingsLowToHigh := loadSettingsInOrder(cfg.SettingsPaths)
	legacy := readJSONObject(cfg.ClaudeJSONPath)

	enabled := true
	if v, ok := lookupBoolHighest(settingsLowToHigh, "autoCompactEnabled"); ok {
		enabled = v
	} else if v, ok := legacy["autoCompactEnabled"].(bool); ok {
		enabled = v
	}
	if !enabled {
		return CompactInfo{}
	}

	pctOverride, hasPctOverride := parseAutoCompactPctOverride()

	// 3. Auto-compact window: env var → settings (per-model & top-level) →
	//    clientData / server per-model cache → GrowthBook experiment →
	//    built-in 400k auto default (native-1M models unless PCT_OVERRIDE set) →
	//    model window, then reconciled with observed live used_percentage.
	cappedWindow, src := resolveAutoCompactWindow(contextWindowSize, cfg.ModelID, settingsLowToHigh, legacy, hasPctOverride)
	cappedWindow = reconcileObservedWindow(cappedWindow, src, contextWindowSize, cfg.TotalInputTokens, cfg.UsedPercentage, cfg.ClaudeVersion)

	// 4. Output reserve: 20k, or less when the max output is configured lower.
	outputReserve := compactOutputReserve
	if n, ok := envInt(os.Getenv("CLAUDE_CODE_MAX_OUTPUT_TOKENS")); ok && n > 0 && n < outputReserve {
		outputReserve = n
	}
	effectiveWindow := cappedWindow - outputReserve
	if effectiveWindow <= 0 {
		return CompactInfo{}
	}

	// 5. Threshold, optionally lowered by CLAUDE_AUTOCOMPACT_PCT_OVERRIDE.
	threshold := effectiveWindow - compactBuffer
	if hasPctOverride {
		if userThreshold := effectiveWindow * pctOverride / 100; userThreshold < threshold {
			threshold = userThreshold
		}
	}
	if threshold <= 0 {
		return CompactInfo{
			Enabled:    true,
			Window:     cappedWindow,
			Capped:     cappedWindow < contextWindowSize,
			WarnBefore: compactWarnBefore,
		}
	}

	// 6. Percentage against the resolved auto-compact Window, clamped.
	thresholdPct := threshold * 100 / cappedWindow
	if thresholdPct < 0 {
		thresholdPct = 0
	}
	if thresholdPct > 100 {
		thresholdPct = 100
	}
	return CompactInfo{
		Enabled:         true,
		Window:          cappedWindow,
		Capped:          cappedWindow < contextWindowSize,
		ThresholdTokens: threshold,
		ThresholdPct:    thresholdPct,
		WarnBefore:      compactWarnBefore,
	}
}

type windowSource int

const (
	windowSourceModel    windowSource = iota // full contextWindowSize (no cap configured)
	windowSourceDefault                      // built-in 400k auto default for native-1M models
	windowSourceCache                        // ~/.claude.json server/experiment cache
	windowSourceExplicit                     // CLAUDE_CODE_AUTO_COMPACT_WINDOW or numeric settings.json
)

// resolveAutoCompactWindow returns the effective auto-compact window clamped
// to contextWindowSize and its provenance, mirroring Claude Code v2.1.358's
// resolveAutoCompactWindow precedence.
func resolveAutoCompactWindow(contextWindowSize int, modelID string, settingsLowToHigh []map[string]any, legacy map[string]any, hasPctOverride bool) (int, windowSource) {
	// 3a. Environment variable override (k/M shorthands supported, clamped to [100k, 1M]).
	if n, ok := parseEnvCompactWindow(os.Getenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW")); ok {
		return min(contextWindowSize, n), windowSourceExplicit
	}

	// 3b. Settings files folded from lowest to highest precedence (mirrors IUn).
	if n, ok := resolveSettingsWindow(settingsLowToHigh, modelID); ok {
		return min(contextWindowSize, n), windowSourceExplicit
	}

	// 3c. ClientData (rowan_thicket) and autoCompactWindowsCache in ~/.claude.json.
	if n, ok := cachedClientDataWindow(legacy, modelID); ok {
		return min(contextWindowSize, n), windowSourceCache
	}
	if n, ok := cachedModelWindow(legacy, modelID); ok {
		return min(contextWindowSize, n), windowSourceCache
	}

	// 3d. GrowthBook experiments cached in ~/.claude.json (only for 1M models).
	if contextWindowSize >= compactWindowMax {
		if n, ok := cachedExperimentWindow(legacy, modelID); ok {
			return min(contextWindowSize, n), windowSourceCache
		}
		// 3e. Built-in v2.1.334+ "auto" default (400k) on current native-1M
		//     models; skipped when CLAUDE_AUTOCOMPACT_PCT_OVERRIDE is active
		//     (Claude Code keeps the full 1M auto window for pct overrides).
		if !hasPctOverride && isDefault400kModel(modelID) {
			return defaultAutoCompactWindow, windowSourceDefault
		}
	}

	return contextWindowSize, windowSourceModel
}

func parseAutoCompactPctOverride() (int, bool) {
	if pct, ok := envInt(os.Getenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE")); ok && pct >= 1 && pct <= 100 {
		return pct, true
	}
	return 0, false
}

// isDefault400kModel reports whether modelID is a current native-1M model whose
// "auto" auto-compact window defaults to 400k tokens in Claude Code v2.1.358
// (Fable/Mythos 5+, Opus 4.7+, Sonnet 5+, Haiku 5.5+).
func isDefault400kModel(modelID string) bool {
	canon := canonicalModelID(modelID)
	rest, ok := strings.CutPrefix(canon, "claude-")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "-")
	if len(parts) < 2 || !isDigits(parts[1]) {
		return false
	}
	major, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	minor := 0
	if len(parts) >= 3 && isDigits(parts[2]) {
		if m, err := strconv.Atoi(parts[2]); err == nil {
			minor = m
		}
	}
	switch parts[0] {
	case "fable", "mythos":
		return major >= 5
	case "opus":
		return major > 4 || (major == 4 && minor >= 7)
	case "sonnet":
		return major >= 5
	case "haiku":
		return major > 5 || (major == 5 && minor >= 5)
	default:
		return false
	}
}

// reconcileObservedWindow reconciles the statically resolved window against
// Claude Code v2.1.336+'s live used_percentage (which divides total_input_tokens
// by the active auto-compact window). This detects sessions that legitimately
// run past 400k on "auto" (resumed >400k conversations, >180k fixed-load raises
// to a larger toWindow, scheduled/self-hosted tasks, or pre-v2.1.334 runs) as
// well as one-launch --autocompact overrides not saved to settings.json.
func reconcileObservedWindow(window int, src windowSource, contextWindowSize, tokens int, usedPct *float64, claudeVersion string) int {
	if usedPct == nil || tokens <= 0 || contextWindowSize <= 0 {
		return window
	}
	rawPct := *usedPct
	if !(rawPct >= 0 && rawPct <= 100) { // rejects NaN and out-of-range
		return window
	}
	p := int(math.Round(rawPct))
	v336Plus := versionAtLeast(claudeVersion, 2, 1, 336)

	// At saturation (100%), a smaller resolved cap shouldn't shadow a
	// full-window session already near contextWindowSize (e.g. 995k/1M).
	if p == 100 && (src != windowSourceExplicit || v336Plus) && window < contextWindowSize &&
		pctMatchesWindow(p, tokens, contextWindowSize) {
		return contextWindowSize
	}

	if pctMatchesWindow(p, tokens, window) {
		return window
	}

	// Only payloads older than v2.1.336 (or missing a version field) can report
	// used_percentage against context_window_size while a smaller explicit cap
	// is active. Keep that guard strictly for pre-v2.1.336 / versionless inputs
	// so v2.1.336+ --autocompact or server-managed overrides reconcile cleanly
	// at every token count. Even without a version, tokens > window with an
	// unsaturated p < 100 proves the active window is larger than window.
	if src == windowSourceExplicit && !v336Plus {
		if window < contextWindowSize {
			if tokens <= window || p == 100 {
				return window
			}
		} else if p <= rawExpectedPct(tokens, contextWindowSize)+1 {
			return window
		}
	}

	// 1. Check if the session is running uncapped at the full contextWindowSize.
	if pctMatchesWindow(p, tokens, contextWindowSize) {
		return contextWindowSize
	}

	// 2. Infer an intermediate runtime window (e.g. >180k fixed-load raise to
	//    600k, --autocompact 500k, or 400k auto on a future unlisted model).
	//    Require p >= 10 so ±0.5% integer rounding stays within ±5% error.
	if p >= 10 && p < 100 {
		if inferred, ok := inferWindowFromPct(tokens, p, contextWindowSize); ok {
			return inferred
		}
	}

	return window
}

// versionAtLeast reports whether a semver string like "2.1.358" (with optional
// leading "v" or pre-release/build suffix) is >= wantMajor.wantMinor.wantPatch.
func versionAtLeast(v string, wantMajor, wantMinor, wantPatch int) bool {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	parts := strings.Split(v, ".")
	if len(parts) < 3 {
		return false
	}
	if !isDigits(parts[0]) || !isDigits(parts[1]) || !isDigits(parts[2]) {
		return false
	}
	maj, err0 := strconv.Atoi(parts[0])
	minV, err1 := strconv.Atoi(parts[1])
	pat, err2 := strconv.Atoi(parts[2])
	if err0 != nil || err1 != nil || err2 != nil {
		return false
	}
	if maj != wantMajor {
		return maj > wantMajor
	}
	if minV != wantMinor {
		return minV > wantMinor
	}
	return pat >= wantPatch
}

func rawExpectedPct(tokens, window int) int {
	if window <= 0 {
		return 0
	}
	return (tokens*100 + window/2) / window
}

func pctMatchesWindow(p, tokens, window int) bool {
	raw := rawExpectedPct(tokens, window)
	if raw >= 100 {
		// Claude Code clamps used_percentage to 100 once tokens >= window.
		// Accept p==99 only right at 100% (e.g. floor vs round at 99.5%),
		// never when raw is far above 100% (e.g. 990k/400k = 248%).
		return p == 100 || (raw == 100 && p == 99)
	}
	return absInt(p-raw) <= 1
}

func inferWindowFromPct(tokens, pct, maxWindow int) (int, bool) {
	if tokens <= 0 || pct <= 0 || pct >= 100 || maxWindow < compactWindowMin {
		return 0, false
	}
	raw := (tokens*100 + pct/2) / pct
	clamped := min(max(raw, compactWindowMin), maxWindow)

	// Prefer an exact percentage match on 50k then 10k steps before allowing ±1%
	// tolerance, keeping non-round load-raised windows tightly centered.
	for _, tol := range []int{0, 1} {
		for _, step := range []int{50000, 10000} {
			snapped := ((clamped + step/2) / step) * step
			snapped = min(max(snapped, compactWindowMin), maxWindow)
			if absInt(pct-rawExpectedPct(tokens, snapped)) <= tol {
				return snapped, true
			}
		}
	}
	if pctMatchesWindow(pct, tokens, clamped) {
		return clamped, true
	}
	return 0, false
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// windowSetting represents an autoCompactWindow value in settings.json: either
// unset, "auto", or a numeric token count in [compactWindowMin, compactWindowMax].
type windowSetting struct {
	set  bool
	auto bool
	val  int
}

func parseWindowSetting(v any) windowSetting {
	switch x := v.(type) {
	case string:
		if strings.EqualFold(strings.TrimSpace(x), "auto") {
			return windowSetting{set: true, auto: true}
		}
	case float64:
		n := int(x)
		if float64(n) == x && n >= compactWindowMin && n <= compactWindowMax {
			return windowSetting{set: true, val: n}
		}
	}
	return windowSetting{}
}

// resolveSettingsWindow folds settings layers from lowest to highest precedence
// mirroring Claude Code's IUn():
//   - Within a file, modelSettings.<model>.autoCompactWindow overrides top-level autoCompactWindow.
//   - A higher-precedence top-level autoCompactWindow resets lower-layer per-model overrides.
//   - "auto" clears a lower-layer cap and falls through to server/default resolution.
func resolveSettingsWindow(settingsLowToHigh []map[string]any, modelID string) (int, bool) {
	var def windowSetting
	byModel := map[string]windowSetting{}

	for _, m := range settingsLowToHigh {
		fileByModel := map[string]windowSetting{}
		if ms, ok := m["modelSettings"].(map[string]any); ok {
			for k, rawEntry := range ms {
				entry, ok := rawEntry.(map[string]any)
				if !ok {
					continue
				}
				ws := parseWindowSetting(entry["autoCompactWindow"])
				if !ws.set {
					continue
				}
				canon := canonicalModelID(k)
				if canon == "" {
					continue
				}
				// Prefer exact canonical key if both canonical and variant appear in one file.
				if k == canon || !fileByModel[canon].set {
					fileByModel[canon] = ws
				}
			}
		}

		if top := parseWindowSetting(m["autoCompactWindow"]); top.set {
			def = top
			byModel = fileByModel
		} else {
			for k, ws := range fileByModel {
				byModel[k] = ws
			}
		}
	}

	canon := canonicalModelID(modelID)
	chosen := def
	if canon != "" && byModel[canon].set {
		chosen = byModel[canon]
	}
	if chosen.set && !chosen.auto {
		return chosen.val, true
	}
	return 0, false
}

// canonicalModelID normalizes a model ID so variants like
// "claude-opus-5-5[1m]", "us.anthropic.claude-opus-5-5-v1:0", or
// "claude-opus-4-5@20251101" match settings keys like "claude-opus-5-5".
func canonicalModelID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, "claude-"); idx > 0 {
		s = s[idx:]
	}
	if idx := strings.IndexAny(s, "[@:"); idx != -1 {
		s = s[:idx]
	}
	// Strip Bedrock "-v1" / "-v2" version trailer.
	if idx := strings.LastIndex(s, "-v"); idx > 0 && idx+2 < len(s) && isDigits(s[idx+2:]) {
		s = s[:idx]
	}
	// Strip 8-digit release date suffix (e.g. "-20251101").
	if len(s) > 9 && s[len(s)-9] == '-' && isDigits(s[len(s)-8:]) {
		s = s[:len(s)-9]
	}
	return s
}

// --- helpers ---

// loadSettingsInOrder reads each settings file in lowest → highest precedence
// order, skipping missing or malformed files.
func loadSettingsInOrder(paths []string) []map[string]any {
	var out []map[string]any
	for _, p := range paths {
		if m := readJSONObject(p); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func readJSONObject(path string) map[string]any {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	return m
}

func lookupBoolHighest(settingsLowToHigh []map[string]any, key string) (bool, bool) {
	for i := len(settingsLowToHigh) - 1; i >= 0; i-- {
		if v, ok := settingsLowToHigh[i][key].(bool); ok {
			return v, true
		}
	}
	return false, false
}

// cachedClientDataWindow reads server clientData rowan_thicket per-model
// auto-compact windows from clientDataCacheSlots in ~/.claude.json.
func cachedClientDataWindow(legacy map[string]any, modelID string) (int, bool) {
	if modelID == "" || legacy == nil {
		return 0, false
	}
	slots, ok := legacy["clientDataCacheSlots"].(map[string]any)
	if !ok {
		return 0, false
	}
	canon := canonicalModelID(modelID)
	var newestAt float64
	var found int
	var hasFound bool

	for _, rawSlot := range slots {
		slot, ok := rawSlot.(map[string]any)
		if !ok {
			continue
		}
		if slotModel, _ := slot["model"].(string); slotModel != "" &&
			slotModel != modelID && canonicalModelID(slotModel) != canon {
			continue
		}
		data, ok := slot["data"].(map[string]any)
		if !ok {
			continue
		}
		thicket, ok := data["rowan_thicket"].(map[string]any)
		if !ok {
			continue
		}
		n, ok := lookupModelWindowEntry(thicket, modelID, canon)
		if !ok {
			continue
		}
		at, _ := slot["at"].(float64)
		if !hasFound || at >= newestAt {
			newestAt, found, hasFound = at, n, true
		}
	}
	return found, hasFound
}

// cachedModelWindow reads Claude Code's server-provided auto-compact window
// for the model from `autoCompactWindowsCache` in ~/.claude.json. Entries are
// either a bare number or an object with a numeric `default`.
func cachedModelWindow(legacy map[string]any, modelID string) (int, bool) {
	if modelID == "" || legacy == nil {
		return 0, false
	}
	cache, ok := legacy["autoCompactWindowsCache"].(map[string]any)
	if !ok {
		return 0, false
	}
	return lookupModelWindowEntry(cache, modelID, canonicalModelID(modelID))
}

func lookupModelWindowEntry(table map[string]any, modelID, canon string) (int, bool) {
	keys := []string{modelID}
	if canon != "" && canon != modelID {
		keys = append(keys, canon)
	}
	for _, k := range keys {
		raw, exists := table[k]
		if !exists {
			continue
		}
		var n float64
		switch v := raw.(type) {
		case float64:
			n = v
		case map[string]any:
			d, ok := v["default"].(float64)
			if !ok {
				continue
			}
			n = d
		default:
			continue
		}
		if n >= compactWindowMin && n <= compactWindowMax {
			return int(n), true
		}
	}
	return 0, false
}

// cachedExperimentWindow reads GrowthBook experiment windows cached in
// ~/.claude.json (tengu_jaunty_breeze for Opus 5.5, tengu_amber_redwood2/3
// for Opus 4.8).
func cachedExperimentWindow(legacy map[string]any, modelID string) (int, bool) {
	if modelID == "" || legacy == nil {
		return 0, false
	}
	gb, ok := legacy["cachedGrowthBookFeatures"].(map[string]any)
	if !ok {
		return 0, false
	}
	switch canonicalModelID(modelID) {
	case "claude-opus-5-5":
		if v, ok := gb["tengu_jaunty_breeze"].(float64); ok {
			n := int(v)
			if float64(n) == v && n >= jauntyBreezeMin && n < compactWindowMax {
				return n, true
			}
		}
	case "claude-opus-4-8":
		for _, key := range []string{"tengu_amber_redwood2", "tengu_amber_redwood3"} {
			if s, ok := gb[key].(string); ok && s != "" {
				if n, ok := parseCompactTokenString(s); ok {
					return n, true
				}
			}
		}
	}
	return 0, false
}

// parseCompactTokenString parses token shorthands like "400k" or "400000" into
// an integer token count within [compactWindowMin, compactWindowMax].
func parseCompactTokenString(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "auto" {
		return 0, false
	}
	mult := 1
	if strings.HasSuffix(s, "k") {
		mult = 1000
		s = strings.TrimSuffix(s, "k")
	} else if strings.HasSuffix(s, "m") {
		mult = 1000000
		s = strings.TrimSuffix(s, "m")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	val := n * mult
	if val < compactWindowMin || val > compactWindowMax {
		return 0, false
	}
	return val, true
}

// maxEnvCompactTokens bounds accepted CLAUDE_CODE_AUTO_COMPACT_WINDOW inputs
// to JS safe-integer range so absurd overflow strings (e.g. 23-digit numbers)
// are ignored just like Claude Code v2.1.358, while realistic values > 1M (e.g.
// "2M", "2000000") still clamp to compactWindowMax.
const maxEnvCompactTokens = 9007199254740991.0 // 2^53 - 1 (Number.MAX_SAFE_INTEGER)

// parseEnvCompactWindow parses CLAUDE_CODE_AUTO_COMPACT_WINDOW values such as
// "200000", "200_000", "200,000", "+200k", "400K", "500 k", "1M", "0.5m",
// ".5m", or "2e5". Positive values within safe integer range clamp to
// [compactWindowMin, compactWindowMax]; invalid or non-positive values return
// (0, false) so Claude Code's normal resolution proceeds.
func parseEnvCompactWindow(s string) (int, bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0, false
	}
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "k"):
		mult = 1000
		s = strings.TrimSpace(strings.TrimSuffix(s, "k"))
	case strings.HasSuffix(s, "m"):
		mult = 1000000
		s = strings.TrimSpace(strings.TrimSuffix(s, "m"))
	}
	s = strings.TrimPrefix(s, "+")
	if s == "" {
		return 0, false
	}

	cleaned := stripNumericSeparators(s)
	if !isUnsignedFloat(cleaned) {
		return 0, false
	}
	f, err := strconv.ParseFloat(cleaned, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	total := f * mult
	if math.IsInf(total, 0) || total > maxEnvCompactTokens {
		return 0, false
	}
	if total >= float64(compactWindowMax) {
		return compactWindowMax, true
	}
	val := int(math.Round(total))
	if val <= 0 {
		return 0, false
	}
	return min(max(val, compactWindowMin), compactWindowMax), true
}

// stripNumericSeparators removes "_" and "," separators only when placed
// between digits (so "200_000" and "200,000" normalize cleanly while "_200" or
// "200," remain invalid).
func stripNumericSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if (s[i] == '_' || s[i] == ',') &&
			i > 0 && i+1 < len(s) &&
			s[i-1] >= '0' && s[i-1] <= '9' &&
			s[i+1] >= '0' && s[i+1] <= '9' {
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// isUnsignedFloat accepts unsigned decimal/scientific forms such as "200000",
// "0.5", ".5", "5.", "200000.7", or "2e5" (no leading sign, hex, NaN, or Inf).
func isUnsignedFloat(s string) bool {
	if s == "" {
		return false
	}
	mantissa := s
	if idx := strings.IndexByte(s, 'e'); idx >= 0 {
		mantissa = s[:idx]
		exp := s[idx+1:]
		if len(exp) > 0 && (exp[0] == '+' || exp[0] == '-') {
			exp = exp[1:]
		}
		if !isDigits(exp) {
			return false
		}
	}
	if mantissa == "" {
		return false
	}
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		left, right := mantissa[:dot], mantissa[dot+1:]
		if left == "" && right == "" {
			return false
		}
		return (left == "" || isDigits(left)) && (right == "" || isDigits(right))
	}
	return isDigits(mantissa)
}

func envInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return n, true
}

// envTruthy mirrors Claude Code's boolean env parsing: "1", "true", "yes", "on".
func envTruthy(s string) bool {
	switch s {
	case "1", "true", "TRUE", "True", "yes", "YES", "on", "ON":
		return true
	}
	return false
}
