package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetCompactThreshold(t *testing.T) {
	tests := []struct {
		name            string
		contextWindow   int
		modelID         string
		claudeJSON      string   // ~/.claude.json contents; empty = file absent
		settings        []string // settings.json contents, lowest → highest precedence; "" = file absent
		envVars         map[string]string
		wantEnabled     bool
		wantWindow      int
		wantCapped      bool
		wantThreshTok   int
		wantThresholdPt int
	}{
		{
			name:            "200k context, auto-compact enabled by default (no files)",
			contextWindow:   200000,
			wantEnabled:     true,
			wantWindow:      200000,
			wantCapped:      false,
			wantThreshTok:   167000,
			wantThresholdPt: 83, // 167k/200k = 83.5 → 83
		},
		{
			name:            "200k context, legacy field absent",
			contextWindow:   200000,
			claudeJSON:      `{"theme": "dark"}`,
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "200k context, legacy explicitly enabled",
			contextWindow:   200000,
			claudeJSON:      `{"autoCompactEnabled": true}`,
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "1M context, no overrides",
			contextWindow:   1000000,
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96, // 967k/1M = 96.7 → 96
		},
		{
			name:            "1M Opus 5.5 with per-model modelSettings autoCompactWindow=400000",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings:        []string{`{"modelSettings": {"claude-opus-5-5": {"effortLevel": "high", "autoCompactWindow": 400000}}}`},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91, // 367k/400k = 91.75 → 91
		},
		{
			name:            "modelSettings matches [1m] and provider model IDs canonically",
			contextWindow:   1000000,
			modelID:         "us.anthropic.claude-opus-5-5-v1:0",
			settings:        []string{`{"modelSettings": {"claude-opus-5-5[1m]": {"autoCompactWindow": 400000}}}`},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "modelSettings for another model does not apply",
			contextWindow:   1000000,
			modelID:         "claude-fable-5-2",
			settings:        []string{`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 400000}}}`},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "modelSettings autoCompactWindow overrides top-level autoCompactWindow in same file",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings:        []string{`{"autoCompactWindow": 600000, "modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 400000}}}`},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "higher-precedence top-level autoCompactWindow resets lower-layer modelSettings",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings: []string{
				`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 400000}}}`,
				`{"autoCompactWindow": 500000}`,
			},
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93, // 467k/500k = 93.4 → 93
		},
		{
			name:            "higher-precedence modelSettings 'auto' clears lower-layer cap",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings: []string{
				`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 400000}}}`,
				`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": "auto"}}}`,
			},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "200k context, CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=70",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "70"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   126000, // 70% of 180000
			wantThresholdPt: 63,
		},
		{
			name:            "200k context, CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=99 (cannot raise the threshold)",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "99"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "200k context, CLAUDE_CODE_AUTO_COMPACT_WINDOW=100000",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "100000"},
			wantEnabled:     true,
			wantWindow:      100000,
			wantCapped:      true,
			wantThreshTok:   67000, // 100k - 20k - 13k
			wantThresholdPt: 67,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW below 100k is clamped up to 100k",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "10000"},
			wantEnabled:     true,
			wantWindow:      100000,
			wantCapped:      true,
			wantThreshTok:   67000,
			wantThresholdPt: 67,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW larger than model window is a no-op",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "500000"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantCapped:      false,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:          "legacy ~/.claude.json disables auto-compact",
			contextWindow: 200000,
			claudeJSON:    `{"autoCompactEnabled": false}`,
			wantEnabled:   false,
		},
		{
			name:          "user settings.json disables auto-compact",
			contextWindow: 200000,
			settings:      []string{`{"autoCompactEnabled": false}`},
			wantEnabled:   false,
		},
		{
			name:            "settings.json true overrides legacy false",
			contextWindow:   200000,
			claudeJSON:      `{"autoCompactEnabled": false}`,
			settings:        []string{`{"autoCompactEnabled": true}`},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:          "higher-precedence settings file wins",
			contextWindow: 200000,
			settings:      []string{`{"autoCompactEnabled": true}`, `{"autoCompactEnabled": false}`},
			wantEnabled:   false,
		},
		{
			name:          "lower-precedence value used when higher file lacks the key",
			contextWindow: 200000,
			settings:      []string{`{"autoCompactEnabled": false}`, `{"theme": "dark"}`},
			wantEnabled:   false,
		},
		{
			name:          "DISABLE_AUTO_COMPACT env kill switch",
			contextWindow: 200000,
			envVars:       map[string]string{"DISABLE_AUTO_COMPACT": "1"},
			wantEnabled:   false,
		},
		{
			name:          "DISABLE_COMPACT env kill switch",
			contextWindow: 200000,
			envVars:       map[string]string{"DISABLE_COMPACT": "true"},
			wantEnabled:   false,
		},
		{
			name:            "autoCompactWindow setting caps a 1M window",
			contextWindow:   1000000,
			settings:        []string{`{"autoCompactWindow": 500000}`},
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "autoCompactWindow setting out of range is ignored",
			contextWindow:   1000000,
			settings:        []string{`{"autoCompactWindow": 50000}`},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "env window takes precedence over modelSettings and autoCompactWindow",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings:        []string{`{"autoCompactWindow": 500000, "modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 400000}}}`},
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "200000"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantCapped:      true,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "server-provided per-model window (number) from autoCompactWindowsCache",
			contextWindow:   1000000,
			modelID:         "claude-fable-5-1[1m]",
			claudeJSON:      `{"autoCompactWindowsCache": {"claude-fable-5-1": 500000}}`,
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "server-provided per-model window (object default) from autoCompactWindowsCache",
			contextWindow:   1000000,
			modelID:         "claude-sonnet-5",
			claudeJSON:      `{"autoCompactWindowsCache": {"claude-sonnet-5": {"default": 500000, "surfaces": {"remote_cowork": {"default": 300000}}}}}`,
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "clientDataCacheSlots rowan_thicket provides window",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			claudeJSON:      `{"clientDataCacheSlots": {"slot1": {"model": "claude-opus-5-5", "at": 100, "data": {"rowan_thicket": {"claude-opus-5-5": 400000}}}}}`,
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "GrowthBook tengu_jaunty_breeze caps Opus 5.5 on 1M window",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			claudeJSON:      `{"cachedGrowthBookFeatures": {"tengu_jaunty_breeze": 400000}}`,
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "GrowthBook tengu_amber_redwood2 caps Opus 4.8 on 1M window",
			contextWindow:   1000000,
			modelID:         "claude-opus-4-8",
			claudeJSON:      `{"cachedGrowthBookFeatures": {"tengu_amber_redwood2": "500k"}}`,
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "per-model cache for a different model is ignored",
			contextWindow:   1000000,
			modelID:         "claude-opus-5",
			claudeJSON:      `{"autoCompactWindowsCache": {"claude-sonnet-5": 500000}}`,
			wantEnabled:     true,
			wantWindow:      1000000,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "autoCompactWindow setting beats per-model cache",
			contextWindow:   1000000,
			modelID:         "claude-sonnet-5",
			claudeJSON:      `{"autoCompactWindowsCache": {"claude-sonnet-5": 300000}}`,
			settings:        []string{`{"autoCompactWindow": 500000}`},
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "CLAUDE_CODE_MAX_OUTPUT_TOKENS below 20k shrinks the output reserve",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_CODE_MAX_OUTPUT_TOKENS": "8000"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   179000, // 200k - 8k - 13k
			wantThresholdPt: 89,
		},
		{
			name:            "CLAUDE_CODE_MAX_OUTPUT_TOKENS above 20k does not grow the reserve",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_CODE_MAX_OUTPUT_TOKENS": "64000"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:          "degenerate: context window too small",
			contextWindow: 20000,
			wantEnabled:   false,
		},
		{
			name:          "degenerate: zero context window",
			contextWindow: 0,
			wantEnabled:   false,
		},
		{
			name:            "invalid CLAUDE_AUTOCOMPACT_PCT_OVERRIDE ignored",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "abc"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=0 ignored",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "0"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=101 ignored",
			contextWindow:   200000,
			envVars:         map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "101"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "invalid legacy JSON defaults to enabled",
			contextWindow:   200000,
			claudeJSON:      `not valid json`,
			wantEnabled:     true,
			wantWindow:      200000,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:          "invalid settings JSON is skipped",
			contextWindow: 200000,
			settings:      []string{`{"autoCompactEnabled": false}`, `{not json`},
			wantEnabled:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, k := range []string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE", "CLAUDE_CODE_AUTO_COMPACT_WINDOW", "CLAUDE_CODE_MAX_OUTPUT_TOKENS", "DISABLE_AUTO_COMPACT", "DISABLE_COMPACT"} {
				t.Setenv(k, "")
			}
			for k, v := range tt.envVars {
				t.Setenv(k, v)
			}

			dir := t.TempDir()
			cfg := CompactConfig{
				ClaudeJSONPath: filepath.Join(dir, "claude.json"),
				ModelID:        tt.modelID,
			}
			if tt.claudeJSON != "" {
				if err := os.WriteFile(cfg.ClaudeJSONPath, []byte(tt.claudeJSON), 0644); err != nil {
					t.Fatal(err)
				}
			}
			for i, content := range tt.settings {
				path := filepath.Join(dir, "settings-"+string(rune('a'+i))+".json")
				cfg.SettingsPaths = append(cfg.SettingsPaths, path)
				if content != "" {
					if err := os.WriteFile(path, []byte(content), 0644); err != nil {
						t.Fatal(err)
					}
				}
			}
			cfg.SettingsPaths = append(cfg.SettingsPaths, filepath.Join(dir, "missing", "settings.json"))

			got := GetCompactThreshold(tt.contextWindow, cfg)
			if got.Enabled != tt.wantEnabled {
				t.Errorf("enabled = %v, want %v", got.Enabled, tt.wantEnabled)
			}
			if got.Window != tt.wantWindow {
				t.Errorf("window = %d, want %d", got.Window, tt.wantWindow)
			}
			if got.Capped != tt.wantCapped {
				t.Errorf("capped = %v, want %v", got.Capped, tt.wantCapped)
			}
			if got.ThresholdTokens != tt.wantThreshTok {
				t.Errorf("thresholdTokens = %d, want %d", got.ThresholdTokens, tt.wantThreshTok)
			}
			if got.ThresholdPct != tt.wantThresholdPt {
				t.Errorf("thresholdPct = %d, want %d", got.ThresholdPct, tt.wantThresholdPt)
			}
			if tt.wantEnabled && got.WarnBefore != compactWarnBefore {
				t.Errorf("warnBefore = %d, want %d", got.WarnBefore, compactWarnBefore)
			}
		})
	}
}

func TestCanonicalModelID(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"claude-opus-5-5", "claude-opus-5-5"},
		{"claude-opus-5-5[1m]", "claude-opus-5-5"},
		{"us.anthropic.claude-opus-5-5-v1:0", "claude-opus-5-5"},
		{"claude-opus-4-5@20251101", "claude-opus-4-5"},
		{"claude-sonnet-4-20250514", "claude-sonnet-4"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := canonicalModelID(tt.in); got != tt.want {
			t.Errorf("canonicalModelID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestDefaultCompactConfig(t *testing.T) {
	cfg := DefaultCompactConfig("/home/u", "/repo", "claude-opus-5")
	if cfg.ClaudeJSONPath != filepath.FromSlash("/home/u/.claude.json") {
		t.Errorf("ClaudeJSONPath = %q", cfg.ClaudeJSONPath)
	}
	if cfg.ModelID != "claude-opus-5" {
		t.Errorf("ModelID = %q", cfg.ModelID)
	}
	want := []string{"/home/u/.claude/settings.json", "/repo/.claude/settings.json", "/repo/.claude/settings.local.json"}
	if len(cfg.SettingsPaths) < len(want) {
		t.Fatalf("SettingsPaths = %v, want at least %v", cfg.SettingsPaths, want)
	}
	for i, w := range want {
		if w = filepath.FromSlash(w); cfg.SettingsPaths[i] != w {
			t.Errorf("SettingsPaths[%d] = %q, want %q", i, cfg.SettingsPaths[i], w)
		}
	}

	noProject := DefaultCompactConfig("/home/u", "", "")
	if len(noProject.SettingsPaths) != len(cfg.SettingsPaths)-2 {
		t.Errorf("expected fewer paths without a project dir: %v", noProject.SettingsPaths)
	}
}
