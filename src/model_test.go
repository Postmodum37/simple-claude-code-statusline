package main

import "testing"

func TestModelDisplayName(t *testing.T) {
	tests := []struct {
		name        string
		id          string
		displayName string
		want        string
	}{
		{
			name: "new format opus with minor version",
			id:   "claude-opus-4-6",
			want: "Opus 4.6",
		},
		{
			name: "new format opus with minor and date",
			id:   "claude-opus-4-5-20251101",
			want: "Opus 4.5",
		},
		{
			name: "new format sonnet with minor version",
			id:   "claude-sonnet-4-6",
			want: "Sonnet 4.6",
		},
		{
			name: "new format sonnet major only with date",
			id:   "claude-sonnet-4-20250514",
			want: "Sonnet 4",
		},
		{
			name: "new format haiku with minor and date",
			id:   "claude-haiku-4-5-20251001",
			want: "Haiku 4.5",
		},
		{
			name: "old format with major.minor before model name",
			id:   "claude-3-5-sonnet-20241022",
			want: "Sonnet 3.5",
		},
		{
			name: "strip [1m] context suffix",
			id:   "claude-opus-4-6[1m]",
			want: "Opus 4.6",
		},
		{
			name: "fable single-digit version",
			id:   "claude-fable-5",
			want: "Fable 5",
		},
		{
			name: "fable with [1m] context suffix",
			id:   "claude-fable-5[1m]",
			want: "Fable 5",
		},
		{
			name: "fable with date suffix",
			id:   "claude-fable-5-20260601",
			want: "Fable 5",
		},
		{
			name: "sonnet single-digit version",
			id:   "claude-sonnet-5",
			want: "Sonnet 5",
		},
		{
			name: "sonnet single-digit with [1m] context suffix",
			id:   "claude-sonnet-5[1m]",
			want: "Sonnet 5",
		},
		{
			name: "opus single-digit version",
			id:   "claude-opus-5",
			want: "Opus 5",
		},
		{
			name: "fable with minor version",
			id:   "claude-fable-5-1",
			want: "Fable 5.1",
		},
		{
			name: "mythos single-digit version",
			id:   "claude-mythos-5",
			want: "Mythos 5",
		},
		{
			name: "mythos with minor version and [1m] suffix",
			id:   "claude-mythos-5-1[1m]",
			want: "Mythos 5.1",
		},
		{
			name: "opus 5.5",
			id:   "claude-opus-5-5",
			want: "Opus 5.5",
		},
		{
			name: "opus 5.5 with [1m] context suffix",
			id:   "claude-opus-5-5[1m]",
			want: "Opus 5.5",
		},
		{
			name: "haiku 5.5",
			id:   "claude-haiku-5-5",
			want: "Haiku 5.5",
		},
		{
			name: "sonnet 5.5",
			id:   "claude-sonnet-5-5",
			want: "Sonnet 5.5",
		},
		{
			name: "fable 5.2",
			id:   "claude-fable-5-2",
			want: "Fable 5.2",
		},
		{
			name: "mythos 5.2",
			id:   "claude-mythos-5-2",
			want: "Mythos 5.2",
		},
		{
			name: "opus 5.6",
			id:   "claude-opus-5-6",
			want: "Opus 5.6",
		},
		{
			name: "opus 5.6 with [1m] context suffix",
			id:   "claude-opus-5-6[1m]",
			want: "Opus 5.6",
		},
		{
			name: "opus 5.6 bedrock",
			id:   "us.anthropic.claude-opus-5-6",
			want: "Opus 5.6",
		},
		{
			name: "opus 5.6 bedrock with version suffix",
			id:   "us.anthropic.claude-opus-5-6-v1:0",
			want: "Opus 5.6",
		},
		{
			name: "sonnet 5.6",
			id:   "claude-sonnet-5-6",
			want: "Sonnet 5.6",
		},
		{
			name: "sonnet 5.6 with [1m] context suffix",
			id:   "claude-sonnet-5-6[1m]",
			want: "Sonnet 5.6",
		},
		{
			name: "sonnet 5.6 bedrock",
			id:   "us.anthropic.claude-sonnet-5-6",
			want: "Sonnet 5.6",
		},
		{
			name: "sonnet 5.6 bedrock with version suffix",
			id:   "us.anthropic.claude-sonnet-5-6-v1:0",
			want: "Sonnet 5.6",
		},
		{
			name: "bedrock cross-region id with version suffix",
			id:   "us.anthropic.claude-opus-4-6-v1:0",
			want: "Opus 4.6",
		},
		{
			name: "bedrock id without date",
			id:   "anthropic.claude-opus-5",
			want: "Opus 5",
		},
		{
			name: "bedrock global id with date and version suffix",
			id:   "global.anthropic.claude-sonnet-4-5-20250929-v1:0",
			want: "Sonnet 4.5",
		},
		{
			name: "bedrock old-format id",
			id:   "anthropic.claude-3-5-sonnet-20241022-v2:0",
			want: "Sonnet 3.5",
		},
		{
			name: "vertex id with @date snapshot",
			id:   "claude-opus-4-5@20251101",
			want: "Opus 4.5",
		},
		{
			name:        "empty id falls back to first word of display name",
			id:          "",
			displayName: "Claude 4 Opus",
			want:        "Claude",
		},
		{
			name:        "empty id and empty display name",
			id:          "",
			displayName: "",
			want:        "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ModelDisplayName(tt.id, tt.displayName)
			if got != tt.want {
				t.Errorf("ModelDisplayName(%q, %q) = %q, want %q", tt.id, tt.displayName, got, tt.want)
			}
		})
	}
}
