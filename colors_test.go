package main

import (
	"testing"
)

func TestTranslateMinecraftColors(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"Hello World", "Hello World\x1b[0m"},
		{"§aGreen", "\x1b[0m\x1b[92mGreen\x1b[0m"},
		{"§cRed §bAqua", "\x1b[0m\x1b[91mRed \x1b[0m\x1b[96mAqua\x1b[0m"},
		{"§lBold§r Reset", "\x1b[1mBold\x1b[0m\x1b[0m Reset\x1b[0m"},
		{"§AUppercase", "\x1b[0m\x1b[92mUppercase\x1b[0m"},
		{"§zInvalid", "§zInvalid\x1b[0m"},
		{"Trailing §", "Trailing §\x1b[0m"},
		{"Mixed §6Gold §kObf §rReset", "Mixed \x1b[0m\x1b[33mGold \x1b[5mObf \x1b[0m\x1b[0mReset\x1b[0m"},
		{"§lBold§aGreen", "\x1b[1mBold\x1b[0m\x1b[92mGreen\x1b[0m"}, // Bold is reset by §a
	}

	for _, tt := range tests {
		actual := TranslateMinecraftColors(tt.input)
		if actual != tt.expected {
			t.Errorf("TranslateMinecraftColors(%q) = %q, expected %q", tt.input, actual, tt.expected)
		}
	}
}
