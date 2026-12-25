package security

import (
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"unicode"
)

var (
	// ErrInvalidURL indicates a malformed, disallowed-scheme, or unsafe URL.
	ErrInvalidURL = errors.New("invalid or unsafe URL")
)

// trackingExactParams lists well-known tracking/attribution query parameter names (lowercase).
var trackingExactParams = map[string]bool{
	"fbclid":      true,
	"gclid":       true,
	"gclsrc":      true,
	"dclid":       true,
	"gbraid":      true,
	"wbraid":      true,
	"msclkid":     true,
	"mc_eid":      true,
	"mc_cid":      true,
	"igshid":      true,
	"si":          true,
	"ref":         true,
	"ref_src":     true,
	"ref_url":     true,
	"mkt_tok":     true,
	"_hsenc":      true,
	"_hsmi":       true,
	"yclid":       true,
	"vero_id":     true,
	"oly_enc_id":  true,
	"oly_anon_id": true,
	"spm":         true,
}

// ValidateHTTPURL validates that raw is an absolute http or https URL with a non-empty host,
// no embedded credentials, and no control characters. It returns a normalized URL string
// with lowercased scheme/host and default ports stripped.
func ValidateHTTPURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty URL", ErrInvalidURL)
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("%w: contains control character or whitespace", ErrInvalidURL)
		}
	}

	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%w: unsupported scheme %q (only http/https allowed)", ErrInvalidURL, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("%w: missing host", ErrInvalidURL)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidURL)
	}

	u.Scheme = scheme
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port != "" && !((scheme == "http" && port == "80") || (scheme == "https" && port == "443")) {
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]:" + port
		} else {
			u.Host = host + ":" + port
		}
	} else {
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]"
		} else {
			u.Host = host
		}
	}

	return u.String(), nil
}

// StripTrackingParams validates raw with ValidateHTTPURL, removes known tracking query
// parameters (utm_*, fbclid, gclid, ref, mc_eid, si, etc.), and sorts remaining query
// parameters deterministically for deduplication.
func StripTrackingParams(raw string) (string, error) {
	normalized, err := ValidateHTTPURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return "", err
	}

	if u.RawQuery == "" {
		return u.String(), nil
	}

	q := u.Query()
	for key := range q {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "utm_") || trackingExactParams[lower] {
			q.Del(key)
		}
	}
	for key, vals := range q {
		if len(vals) > 1 {
			sort.Strings(vals)
			q[key] = vals
		}
	}

	// url.Values.Encode sorts keys lexicographically.
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// BuildOpenURLCommand validates raw via ValidateHTTPURL and returns a non-shell
// executable name and argument slice suitable for exec.Command.
func BuildOpenURLCommand(goos, raw string) (string, []string, error) {
	safeURL, err := ValidateHTTPURL(raw)
	if err != nil {
		return "", nil, err
	}
	switch goos {
	case "windows":
		// Avoid cmd /c start and rundll32; explorer.exe opens HTTP(S) URLs directly as one argv.
		return "explorer.exe", []string{safeURL}, nil
	case "darwin":
		return "open", []string{safeURL}, nil
	default:
		return "xdg-open", []string{safeURL}, nil
	}
}

// SafeOpenURL validates raw as an HTTP(S) URL and launches the OS handler directly
// without invoking a shell.
func SafeOpenURL(raw string) error {
	name, args, err := BuildOpenURLCommand(runtime.GOOS, raw)
	if err != nil {
		return err
	}
	cmd := exec.Command(name, args...)
	return cmd.Start()
}
