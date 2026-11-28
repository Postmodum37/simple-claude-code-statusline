package main

import (
	"encoding/json"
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
	// ModelID selects per-model overrides in settings.json and ~/.claude.json.
	ModelID string
}

// DefaultCompactConfig builds the config for the current user/project,
// mirroring Claude Code's settings precedence as of v2.1.332.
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

// Auto-compact constants, verified against Claude Code v2.1.332.
const (
	compactOutputReserve = 20000  // reserved for the model's response (capped by CLAUDE_CODE_MAX_OUTPUT_TOKENS)
	compactBuffer        = 13000  // auto-compact fires this many tokens before the effective window fills
	compactWarnBefore    = 20000  // Claude Code warns this many tokens before the threshold (Hns in ywt)
	compactWindowMin     = 100000 // smallest accepted autoCompactWindow / CLAUDE_CODE_AUTO_COMPACT_WINDOW
	compactWindowMax     = 1000000
	jauntyBreezeMin      = 300000 // minimum accepted value for tengu_jaunty_breeze (Opus 5.5 experiment)
)

// GetCompactThreshold resolves the auto-compact window and threshold for the
// given context window size, replicating Claude Code v2.1.332's resolution:
//
//	enabled   = !DISABLE_AUTO_COMPACT && !DISABLE_COMPACT && autoCompactEnabled (settings.json, then legacy ~/.claude.json; default true)
//	window    = min(contextWindowSize, CLAUDE_CODE_AUTO_COMPACT_WINDOW
//	              | settings.json (modelSettings.<model>.autoCompactWindow → autoCompactWindow)
//	              | clientDataCacheSlots.rowan_thicket → autoCompactWindowsCache
//	              | GrowthBook experiment cache (tengu_jaunty_breeze / tengu_amber_redwood*))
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

	// 3. Auto-compact window: env var → settings (per-model & top-level) →
	//    clientData / server per-model cache → GrowthBook experiment → model window.
	cappedWindow := resolveAutoCompactWindow(contextWindowSize, cfg.ModelID, settingsLowToHigh, legacy)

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
	if pct, ok := envInt(os.Getenv("CLAUDE_AUTOCOMPACT_PCT_OVERRIDE")); ok && pct >= 1 && pct <= 100 {
		if userThreshold := effectiveWindow * pct / 100; userThreshold < threshold {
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

// resolveAutoCompactWindow returns the effective auto-compact window clamped
// to contextWindowSize, mirroring Claude Code's QS()/IUn()/Sxi() precedence.
func resolveAutoCompactWindow(contextWindowSize int, modelID string, settingsLowToHigh []map[string]any, legacy map[string]any) int {
	// 3a. Environment variable override (clamped to [100k, 1M]).
	if n, ok := envInt(os.Getenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW")); ok && n > 0 {
		n = min(max(n, compactWindowMin), compactWindowMax)
		return min(contextWindowSize, n)
	}

	// 3b. Settings files folded from lowest to highest precedence (mirrors IUn).
	if n, ok := resolveSettingsWindow(settingsLowToHigh, modelID); ok {
		return min(contextWindowSize, n)
	}

	// 3c. ClientData (rowan_thicket) and autoCompactWindowsCache in ~/.claude.json.
	if n, ok := cachedClientDataWindow(legacy, modelID); ok {
		return min(contextWindowSize, n)
	}
	if n, ok := cachedModelWindow(legacy, modelID); ok {
		return min(contextWindowSize, n)
	}

	// 3d. GrowthBook experiments cached in ~/.claude.json (only for 1M models).
	if contextWindowSize >= compactWindowMax {
		if n, ok := cachedExperimentWindow(legacy, modelID); ok {
			return min(contextWindowSize, n)
		}
	}

	return contextWindowSize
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
