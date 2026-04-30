package main

import (
	"strings"
)

var colorMap = map[byte]string{
	'0': "\x1b[30m",
	'1': "\x1b[34m",
	'2': "\x1b[32m",
	'3': "\x1b[36m",
	'4': "\x1b[31m",
	'5': "\x1b[35m",
	'6': "\x1b[33m",
	'7': "\x1b[37m",
	'8': "\x1b[90m",
	'9': "\x1b[94m",
	'a': "\x1b[92m",
	'b': "\x1b[96m",
	'c': "\x1b[91m",
	'd': "\x1b[95m",
	'e': "\x1b[93m",
	'f': "\x1b[97m",
	'k': "\x1b[5m", // Blink as placeholder for obfuscated
	'l': "\x1b[1m",
	'm': "\x1b[9m",
	'n': "\x1b[4m",
	'o': "\x1b[3m",
	'r': "\x1b[0m",
}

// TranslateMinecraftColors converts Minecraft section codes (§) to ANSI escape sequences.
// It follows Minecraft's behavior where color codes reset previous formatting.
func TranslateMinecraftColors(s string) string {
	var builder strings.Builder
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		if runes[i] == '§' && i+1 < len(runes) {
			code := byte(runes[i+1])
			// Minecraft codes are case-insensitive for letters
			if code >= 'A' && code <= 'Z' {
				code = code + ('a' - 'A')
			}
			if ansi, ok := colorMap[code]; ok {
				// In Minecraft, any color code (0-9, a-f) or reset (r) resets previous formatting.
				if (code >= '0' && code <= '9') || (code >= 'a' && code <= 'f') || code == 'r' {
					builder.WriteString("\x1b[0m")
				}
				builder.WriteString(ansi)
				i++ // skip the code char
				continue
			}
		}
		builder.WriteRune(runes[i])
	}
	// Always reset at the end of the string to prevent color bleed.
	builder.WriteString("\x1b[0m")
	return builder.String()
}
