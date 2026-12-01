//go:build utter

package i18n

import "strings"

// brandRewrite rewrites user-visible "Voxt" mentions to "Utter" in the -tags utter build,
// while leaving paths/identifiers like "VoxtNew" or "/Voxt" untouched.
func brandRewrite(s string) string {
	if !strings.Contains(s, "Voxt") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], "Voxt") {
			prevSlash := i > 0 && s[i-1] == '/'
			nextNew := strings.HasPrefix(s[i+4:], "New")
			if !prevSlash && !nextNew {
				b.WriteString("Utter")
				i += 4
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
