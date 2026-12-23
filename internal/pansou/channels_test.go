package pansou

import (
	"strings"
	"testing"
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
