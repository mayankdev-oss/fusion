// Package security provides untrusted-content sanitization, URL validation and
// tracking-parameter stripping, secret redaction, authorization policy checks,
// and safe non-shell URL launching for fusion.
package security

import (
	"regexp"
	"sort"
	"strings"
)

// ANSI escape sequence patterns covering 7-bit and 8-bit C1 (UTF-8 U+0080..U+009F) forms.
// Ordered so longer terminated sequences (OSC/DCS/APC/PM/SOS) match before CSI or 2-byte escapes.
var ansiPattern = regexp.MustCompile(
	`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)?|` + // OSC ... BEL or ST
		`\x{009d}[^\x07\x{009c}]*(?:\x07|\x{009c})?|` + // 8-bit OSC ... BEL or ST
		`\x1b[P_^X][^\x1b]*(?:\x1b\\)?|` + // DCS / APC / PM / SOS ... ST
		`\x{0090}[^\x{009c}]*(?:\x{009c})?|` + // 8-bit DCS ... ST
		`\x1b\[[0-?]*[ -/]*[@-~]|` + // CSI
		`\x{009b}[0-?]*[ -/]*[@-~]|` + // 8-bit CSI
		`\x1b[@-Z\\-_]`, // 2-byte ESC sequence
)

var (
	groqKeyPattern    = regexp.MustCompile(`\bgsk_[A-Za-z0-9_-]{8,}`)
	bearerPattern     = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	kvSecretPattern   = regexp.MustCompile(`(?i)\b(GROQ_API_KEY|MONID_API_KEY|BROWSERLESS_API_KEY|api_key|apikey|api-key|access_token|auth_token|token|authorization)\s*([=:])\s*("[^"]*"|'[^']*'|[^\s&,;]+)`)
)

// SanitizeTerminal removes ANSI CSI/OSC/DCS escape sequences, Unicode bidi override
// and isolate controls, and control characters other than '\n' and '\t'.
// Carriage returns ('\r') are stripped to prevent terminal line-overwrite spoofing.
func SanitizeTerminal(s string) string {
	if s == "" {
		return ""
	}
	cleaned := ansiPattern.ReplaceAllString(s, "")

	var b strings.Builder
	b.Grow(len(cleaned))
	for _, r := range cleaned {
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if isControlOrBidi(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isControlOrBidi(r rune) bool {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	switch r {
	case '\u061c', // Arabic Letter Mark
		'\u200e', '\u200f', // LRM, RLM
		'\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // LRE..RLO
		'\u2066', '\u2067', '\u2068', '\u2069': // LRI..PDI
		return true
	default:
		return false
	}
}

// RedactSecrets masks known secret formats (Groq gsk_* keys, Bearer tokens,
// api_key=/GROQ_API_KEY=/token= assignments) and any caller-supplied secret strings.
func RedactSecrets(s string, extraSecrets ...string) string {
	if s == "" {
		return ""
	}
	out := s

	// Replace caller-supplied secrets longest-first to avoid partial leaks.
	filtered := make([]string, 0, len(extraSecrets))
	for _, sec := range extraSecrets {
		if trimmed := strings.TrimSpace(sec); trimmed != "" {
			filtered = append(filtered, trimmed)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		return len(filtered[i]) > len(filtered[j])
	})
	for _, sec := range filtered {
		out = strings.ReplaceAll(out, sec, "[REDACTED]")
	}

	out = groqKeyPattern.ReplaceAllString(out, "[REDACTED]")
	out = bearerPattern.ReplaceAllString(out, "Bearer [REDACTED]")
	out = kvSecretPattern.ReplaceAllString(out, "${1}${2}[REDACTED]")
	return out
}
