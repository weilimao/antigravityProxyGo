//go:build windows

package edge

import (
	"os"
	"strings"
)

const additionalBrowserArgsEnvKey = "AGP_WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"

// splitBrowserArgs splits a Chromium switch string on whitespace while keeping quoted segments intact.
func splitBrowserArgs(raw string) []string {
	var tokens []string
	var cur strings.Builder
	inQuotes := false

	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch == '"' {
			inQuotes = !inQuotes
			cur.WriteByte(ch)
			continue
		}
		if !inQuotes && (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') {
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteByte(ch)
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

// mergeAdditionalBrowserArgs merges Wails-provided browser args with AGP_WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS,
// coalescing --disable-features and --enable-features lists so built-in flags like msSmartScreenProtection are preserved.
func mergeAdditionalBrowserArgs(baseArgs, extraArgs string) string {
	var otherTokens []string
	seenOther := make(map[string]bool)

	var disableFeatures []string
	seenDisable := make(map[string]bool)

	var enableFeatures []string
	seenEnable := make(map[string]bool)

	addFeatures := func(list string, target *[]string, seen map[string]bool) {
		for _, part := range strings.Split(list, ",") {
			feat := strings.TrimSpace(part)
			if feat == "" || seen[feat] {
				continue
			}
			seen[feat] = true
			*target = append(*target, feat)
		}
	}

	process := func(raw string) {
		for _, tok := range splitBrowserArgs(raw) {
			if strings.HasPrefix(tok, "--disable-features=") {
				addFeatures(strings.TrimPrefix(tok, "--disable-features="), &disableFeatures, seenDisable)
				continue
			}
			if strings.HasPrefix(tok, "--enable-features=") {
				addFeatures(strings.TrimPrefix(tok, "--enable-features="), &enableFeatures, seenEnable)
				continue
			}
			if !seenOther[tok] {
				seenOther[tok] = true
				otherTokens = append(otherTokens, tok)
			}
		}
	}

	process(baseArgs)
	process(extraArgs)

	if len(disableFeatures) > 0 {
		otherTokens = append(otherTokens, "--disable-features="+strings.Join(disableFeatures, ","))
	}
	if len(enableFeatures) > 0 {
		otherTokens = append(otherTokens, "--enable-features="+strings.Join(enableFeatures, ","))
	}
	return strings.Join(otherTokens, " ")
}

func resolveMergedAdditionalBrowserArgs(baseArgs string) string {
	return mergeAdditionalBrowserArgs(baseArgs, os.Getenv(additionalBrowserArgsEnvKey))
}
