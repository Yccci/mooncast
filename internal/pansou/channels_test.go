package pansou

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"mooncast/internal/database"
)

func TestNormalizeTelegramChannels(t *testing.T) {
	got, err := NormalizeTelegramChannels([]string{
		"https://t.me/s/tgsearchers7",
		"@TGSearchers7",
		"t.me/other_channel",
		"",
		"  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "tgsearchers7" || got[1] != "other_channel" {
		t.Fatalf("got %v", got)
	}
}

func TestMergeKnownAndEnabledKeepsDisabledListed(t *testing.T) {
	all, on, err := MergeKnownAndEnabled(
		[]string{"tgsearchers7", "example_channel"},
		[]string{"example_channel"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0] != "tgsearchers7" || all[1] != "example_channel" {
		t.Fatalf("known = %v", all)
	}
	if len(on) != 1 || on[0] != "example_channel" {
		t.Fatalf("enabled = %v", on)
	}
}

func TestNormalizeTelegramChannelsRejectsInvalid(t *testing.T) {
	_, err := NormalizeTelegramChannels([]string{"no"})
	if err == nil || !strings.Contains(err.Error(), "频道名无效") {
		t.Fatalf("expected invalid name error, got %v", err)
	}
}

func TestDefaultTelegramChannelsNormalize(t *testing.T) {
	got, err := NormalizeTelegramChannels(DefaultTelegramChannels)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(DefaultTelegramChannels) {
		t.Fatalf("got %d defaults, want %d", len(got), len(DefaultTelegramChannels))
	}
	if len(got) < 150 {
		t.Fatalf("too few default channels: %d", len(got))
	}
	seen := map[string]struct{}{}
	for _, name := range got {
		if _, ok := seen[name]; ok {
			t.Fatalf("duplicate default channel %q", name)
		}
		seen[name] = struct{}{}
	}
	for _, need := range []string{"tgsearchers7", "q66share", "lsp115", "jisou"} {
		if _, ok := seen[need]; !ok {
			t.Fatalf("missing default channel %q", need)
		}
	}
}

func TestEnsureDefaultChannelCatalogSeedsAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.SetSetting(ctx, "pansou_channels", `["custom_channel"]`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultChannelCatalog(ctx, db); err != nil {
		t.Fatal(err)
	}
	enabled := parseChannelSlice(mustSetting(t, db, "pansou_channels"))
	known := parseChannelSlice(mustSetting(t, db, "pansou_known_channels"))
	if len(enabled) < len(DefaultTelegramChannels) {
		t.Fatalf("enabled %d, want at least %d", len(enabled), len(DefaultTelegramChannels))
	}
	if enabled[0] != "custom_channel" {
		t.Fatalf("custom channel should stay first, got %q", enabled[0])
	}
	if !containsChannel(enabled, "tgsearchers7") || !containsChannel(known, "q66share") {
		t.Fatalf("defaults not merged: enabled=%d known=%d", len(enabled), len(known))
	}

	raw, _ := json.Marshal([]string{"custom_channel"})
	if err := db.SetSetting(ctx, "pansou_channels", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultChannelCatalog(ctx, db); err != nil {
		t.Fatal(err)
	}
	enabled = parseChannelSlice(mustSetting(t, db, "pansou_channels"))
	if len(enabled) != 1 || enabled[0] != "custom_channel" {
		t.Fatalf("second seed should not re-enable defaults, got %v", enabled)
	}
}

func mustSetting(t *testing.T, db *database.DB, key string) string {
	t.Helper()
	v, err := db.GetSetting(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func containsChannel(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}
