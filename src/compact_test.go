package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetCompactThreshold(t *testing.T) {
	tests := []struct {
		name             string
		contextWindow    int
		modelID          string
		claudeVersion    string
		claudeJSON       string   // ~/.claude.json contents; empty = file absent
		settings         []string // settings.json contents, lowest → highest precedence; "" = file absent
		envVars          map[string]string
		usedPct          *float64
		totalInputTokens int
		wantEnabled      bool
		wantWindow       int
		wantCapped       bool
		wantThreshTok    int
		wantThresholdPt  int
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
			name:            "modelSettings for another model does not apply (fable-5-2 keeps 400k auto default)",
			contextWindow:   1000000,
			modelID:         "claude-fable-5-2",
			settings:        []string{`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 500000}}}`},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "modelSettings for another model does not apply (non-native 1M Opus 4.6 stays 1M)",
			contextWindow:   1000000,
			modelID:         "claude-opus-4-6[1m]",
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
			name:            "higher-precedence modelSettings 'auto' clears lower-layer cap to 400k default on Opus 5.5",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-5",
			settings: []string{
				`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": 500000}}}`,
				`{"modelSettings": {"claude-opus-5-5": {"autoCompactWindow": "auto"}}}`,
			},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "higher-precedence modelSettings 'auto' clears lower-layer cap to 1M on non-native 1M Opus 4.6",
			contextWindow:   1000000,
			modelID:         "claude-opus-4-6[1m]",
			settings: []string{
				`{"modelSettings": {"claude-opus-4-6": {"autoCompactWindow": 400000}}}`,
				`{"modelSettings": {"claude-opus-4-6": {"autoCompactWindow": "auto"}}}`,
			},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "v2.1.358 Opus 5.6 defaults to 400k on auto",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "v2.1.358 Sonnet 5.6 defaults to 400k on auto",
			contextWindow:   1000000,
			modelID:         "claude-sonnet-5-6",
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "explicit /autocompact 1M in modelSettings opts out of 400k default",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			settings:        []string{`{"modelSettings": {"claude-opus-5-6": {"autoCompactWindow": 1000000}}}`},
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
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW parses lowercase k suffix",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "500k"},
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW parses uppercase K suffix",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "200K"},
			wantEnabled:     true,
			wantWindow:      200000,
			wantCapped:      true,
			wantThreshTok:   167000,
			wantThresholdPt: 83,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW parses 1M suffix to opt out of 400k default",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "1M"},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW parses decimal M suffix",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "0.5m"},
			wantEnabled:     true,
			wantWindow:      500000,
			wantCapped:      true,
			wantThreshTok:   467000,
			wantThresholdPt: 93,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW 50k clamps up to 100k",
			contextWindow:   1000000,
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "50k"},
			wantEnabled:     true,
			wantWindow:      100000,
			wantCapped:      true,
			wantThreshTok:   67000,
			wantThresholdPt: 67,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW 2M clamps down to 1M",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "2M"},
			wantEnabled:     true,
			wantWindow:      1000000,
			wantCapped:      false,
			wantThreshTok:   967000,
			wantThresholdPt: 96,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW invalid value is ignored (falls back to 400k default)",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "not-a-size"},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "CLAUDE_CODE_AUTO_COMPACT_WINDOW zero or negative value is ignored",
			contextWindow:   1000000,
			modelID:         "claude-opus-5-6",
			envVars:         map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "-200k"},
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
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
			name:            "per-model cache for a different model is ignored (Opus 5 keeps 400k default)",
			contextWindow:   1000000,
			modelID:         "claude-opus-5",
			claudeJSON:      `{"autoCompactWindowsCache": {"claude-sonnet-5": 500000}}`,
			wantEnabled:     true,
			wantWindow:      400000,
			wantCapped:      true,
			wantThreshTok:   367000,
			wantThresholdPt: 91,
		},
		{
			name:            "per-model cache for a different model is ignored (Opus 4.6 1M stays 1M)",
			contextWindow:   1000000,
			modelID:         "claude-opus-4-6[1m]",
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
		{
			name:             "v2.1.358 live 400k auto session confirmed at 200k/50%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(50),
			totalInputTokens: 200000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "v2.1.358 live 400k auto session stays capped on overshoot (410k/100%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(100),
			totalInputTokens: 410000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "v2.1.358 resumed >400k session on auto reconciles to 1M (450k/45%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(45),
			totalInputTokens: 450000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 scheduled/pre-334 1M session on auto reconciles to 1M (200k/20%)",
			contextWindow:    1000000,
			modelID:          "claude-sonnet-5-6",
			usedPct:          ptrFloat64(20),
			totalInputTokens: 200000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 near-1M session on auto reconciles to 1M at 990k/99%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(99),
			totalInputTokens: 990000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 full-1M session on auto reconciles to 1M at 996k/100%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(100),
			totalInputTokens: 996000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 load-raised (>180k fixed load) auto session infers 600k window (450k/75%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(75),
			totalInputTokens: 450000,
			wantEnabled:      true,
			wantWindow:       600000,
			wantCapped:       true,
			wantThreshTok:    567000,
			wantThresholdPt:  94,
		},
		{
			name:             "v2.1.358 --autocompact 500k flag overrides explicit 1M setting (250k/50%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			settings:         []string{`{"autoCompactWindow": 1000000}`},
			usedPct:          ptrFloat64(50),
			totalInputTokens: 250000,
			wantEnabled:      true,
			wantWindow:       500000,
			wantCapped:       true,
			wantThreshTok:    467000,
			wantThresholdPt:  93,
		},
		{
			name:             "v2.1.358 CLAUDE_AUTOCOMPACT_PCT_OVERRIDE skips 400k default on native-1M auto",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			claudeVersion:    "2.1.358",
			envVars:          map[string]string{"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "50"},
			usedPct:          ptrFloat64(1),
			totalInputTokens: 9000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    490000, // 50% of 980000
			wantThresholdPt:  49,
		},
		{
			name:             "v2.1.358 --autocompact 1M over saved 400k setting reconciles at 100k/10%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			claudeVersion:    "2.1.358",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(10),
			totalInputTokens: 100000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 --autocompact 1M over saved 400k setting reconciles at 370k/37% (no false compact!)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			claudeVersion:    "2.1.358",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(37),
			totalInputTokens: 370000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 --autocompact 1M over saved 400k setting reconciles at 450k/45%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			claudeVersion:    "2.1.358",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(45),
			totalInputTokens: 450000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "v2.1.358 --autocompact 1M over saved 400k setting reconciles at 946k/95%",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			claudeVersion:    "2.1.358",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(95),
			totalInputTokens: 946000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "versionless payload with saved 400k still reconciles at 946k/95% (unsaturated above cap)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(95),
			totalInputTokens: 946000,
			wantEnabled:      true,
			wantWindow:       1000000,
			wantCapped:       false,
			wantThreshTok:    967000,
			wantThresholdPt:  96,
		},
		{
			name:             "pre-v2.1.336 explicit 400k setting preserved when used_percentage is T/1M (271k/27%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-5",
			claudeVersion:    "2.1.332",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(27),
			totalInputTokens: 271000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "versionless explicit 400k setting preserved when used_percentage is T/1M (271k/27%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-5",
			settings:         []string{`{"autoCompactWindow": 400000}`},
			usedPct:          ptrFloat64(27),
			totalInputTokens: 271000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "tiny token count on auto keeps 400k default without rounding jitter (4k/0%)",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			usedPct:          ptrFloat64(0),
			totalInputTokens: 4000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "unlisted future 1M model infers 400k from live 200k/50%",
			contextWindow:    1000000,
			modelID:          "claude-future-6",
			usedPct:          ptrFloat64(50),
			totalInputTokens: 200000,
			wantEnabled:      true,
			wantWindow:       400000,
			wantCapped:       true,
			wantThreshTok:    367000,
			wantThresholdPt:  91,
		},
		{
			name:             "auto-compact disabled stays disabled even with live used_percentage",
			contextWindow:    1000000,
			modelID:          "claude-opus-5-6",
			envVars:          map[string]string{"DISABLE_AUTO_COMPACT": "1"},
			usedPct:          ptrFloat64(50),
			totalInputTokens: 200000,
			wantEnabled:      false,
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
				ClaudeJSONPath:   filepath.Join(dir, "claude.json"),
				ModelID:          tt.modelID,
				ClaudeVersion:    tt.claudeVersion,
				UsedPercentage:   tt.usedPct,
				TotalInputTokens: tt.totalInputTokens,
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
		{"claude-opus-5-6", "claude-opus-5-6"},
		{"us.anthropic.claude-sonnet-5-6", "claude-sonnet-5-6"},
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

func TestIsDefault400kModel(t *testing.T) {
	tests := []struct {
		id   string
		want bool
	}{
		{"claude-opus-5-6", true},
		{"claude-opus-5-6[1m]", true},
		{"us.anthropic.claude-opus-5-6-v1:0", true},
		{"claude-sonnet-5-6", true},
		{"us.anthropic.claude-sonnet-5-6", true},
		{"claude-opus-5-5", true},
		{"claude-sonnet-5-5", true},
		{"claude-haiku-5-5", true},
		{"claude-opus-5", true},
		{"claude-sonnet-5", true},
		{"claude-opus-4-8", true},
		{"claude-opus-4-7", true},
		{"claude-fable-5", true},
		{"claude-fable-5-2", true},
		{"claude-mythos-5-2", true},
		{"claude-opus-4-6[1m]", false},
		{"claude-sonnet-4-6[1m]", false},
		{"claude-opus-4-5@20251101", false},
		{"claude-haiku-4-5", false},
		{"claude-3-5-sonnet-20241022", false},
		{"custom-gateway-model", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := isDefault400kModel(tt.id); got != tt.want {
			t.Errorf("isDefault400kModel(%q) = %v, want %v", tt.id, got, tt.want)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	tests := []struct {
		v    string
		want bool
	}{
		{"2.1.358", true},
		{"2.1.336", true},
		{"v2.1.336", true},
		{"2.1.336-beta.1", true},
		{"2.2.0", true},
		{"3.0.0", true},
		{"2.1.335", false},
		{"2.1.332", false},
		{"2.0.999", false},
		{"1.9.999", false},
		{"", false},
		{"not-a-version", false},
		{"2.1", false},
	}
	for _, tt := range tests {
		if got := versionAtLeast(tt.v, 2, 1, 336); got != tt.want {
			t.Errorf("versionAtLeast(%q, 2, 1, 336) = %v, want %v", tt.v, got, tt.want)
		}
	}
}

func TestInferWindowFromPctNonRoundSweep(t *testing.T) {
	// Non-round load-raised window (e.g. 625k): inferred window should stay
	// tightly bounded around the true window across the session.
	const trueWindow = 625000
	for tokens := 300000; tokens < trueWindow-40000; tokens += 5000 {
		p := rawExpectedPct(tokens, trueWindow)
		got, ok := inferWindowFromPct(tokens, p, 1000000)
		if !ok {
			t.Fatalf("inferWindowFromPct(%d, %d) failed", tokens, p)
		}
		if diff := absInt(got - trueWindow); diff > 10000 {
			t.Errorf("tokens=%d p=%d: inferred %d, diff=%d (>10k from %d)", tokens, p, got, diff, trueWindow)
		}
	}
}

func TestParseEnvCompactWindow(t *testing.T) {
	tests := []struct {
		in     string
		want   int
		wantOK bool
	}{
		{"200000", 200000, true},
		{"+200000", 200000, true},
		{" 400000 ", 400000, true},
		{"200_000", 200000, true},
		{"200,000", 200000, true},
		{"200000.7", 200001, true},
		{"2e5", 200000, true},
		{"1e5", 100000, true},
		{"200k", 200000, true},
		{"+200k", 200000, true},
		{"200 k", 200000, true},
		{"200K", 200000, true},
		{"400k", 400000, true},
		{"500K", 500000, true},
		{"1m", 1000000, true},
		{"1M", 1000000, true},
		{" 500k ", 500000, true},
		{"0.5m", 500000, true},
		{".5m", 500000, true},
		{"0.5M", 500000, true},
		{"5.m", 1000000, true},
		{"250.5k", 250500, true},
		{"10000", 100000, true},
		{"200", 100000, true},
		{"50k", 100000, true},
		{"2000000", 1000000, true},
		{"2M", 1000000, true},
		{"1.5M", 1000000, true},
		{"9999999999999999999999M", 0, false},
		{"99999999999999999999999", 0, false},
		{"", 0, false},
		{"   ", 0, false},
		{"0", 0, false},
		{"0k", 0, false},
		{"0M", 0, false},
		{"0.0m", 0, false},
		{"-100", 0, false},
		{"-200k", 0, false},
		{"auto", 0, false},
		{"abc", 0, false},
		{"200kb", 0, false},
		{"500000abc", 0, false},
		{"_200000", 0, false},
		{"200000,", 0, false},
		{".", 0, false},
		{"k", 0, false},
		{"M", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseEnvCompactWindow(tt.in)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("parseEnvCompactWindow(%q) = (%d, %v), want (%d, %v)", tt.in, got, ok, tt.want, tt.wantOK)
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
