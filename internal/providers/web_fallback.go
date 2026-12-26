package providers

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	ddgFallbackBackend = "ddg_fallback"
	defaultDDGBaseURL  = "https://html.duckduckgo.com/html/"
	ddgBrowserUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36"
	ddgFallbackMaxCap  = 20
)

var (
	// Matches <a ... class="result__a" ... href="...">...</a> regardless of attribute order or quote style.
	ddgAnchorTagPattern = regexp.MustCompile(`(?is)<a\b[^>]*\bclass\s*=\s*["'][^"']*\bresult__a\b[^"']*["'][^>]*>(.*?)</a>`)
	ddgHrefAttrPattern  = regexp.MustCompile(`(?is)\bhref\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)
	// Matches result snippet elements in DuckDuckGo HTML/Lite markup.
	ddgSnippetPattern = regexp.MustCompile(`(?is)<(?:a|div|td)\b[^>]*\bclass\s*=\s*["'][^"']*\bresult__snippet\b[^"']*["'][^>]*>(.*?)</(?:a|div|td)>`)
	ddgSpacePattern   = regexp.MustCompile(`\s+`)
)

// SearchDDGFallback executes a pure-Go DuckDuckGo HTML web search fallback when a local
// SearXNG instance is unreachable. It never solves or bypasses CAPTCHA/anti-bot challenges:
// challenge pages or HTTP 202/403/429 responses immediately return a Block TypedAdapterError.
func SearchDDGFallback(ctx context.Context, client *http.Client, baseURL, query string, limit int) ([]model.Source, error) {
	if limit <= 0 || limit > ddgFallbackMaxCap {
		limit = ddgFallbackMaxCap
	}
	base := strings.TrimSpace(baseURL)
	if base == "" {
		base = defaultDDGBaseURL
	}
	if _, err := security.ValidateHTTPURL(base); err != nil {
		return nil, &TypedAdapterError{Code: "invalid_config", Message: "invalid DuckDuckGo fallback URL: " + err.Error(), Err: err}
	}

	u, err := url.Parse(base)
	if err != nil {
		return nil, &TypedAdapterError{Code: "invalid_config", Message: err.Error(), Err: err}
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()

	reqCtx, cancel := withBoundedTimeout(ctx, defaultHTTPTimeout)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &TypedAdapterError{Code: "network", Message: err.Error(), Err: err}
	}
	httpReq.Header.Set("User-Agent", ddgBrowserUA)
	httpReq.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	httpReq.Header.Set("Accept-Language", "en-US,en;q=0.9")

	resp, err := ensureHTTPClient(client).Do(httpReq)
	if err != nil {
		if errors.Is(reqCtx.Err(), context.DeadlineExceeded) {
			return nil, &TypedAdapterError{Code: "timeout", Message: "DuckDuckGo fallback request timed out", Retryable: true, Err: err}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, err
		}
		return nil, &TypedAdapterError{Code: "network", Message: err.Error(), Retryable: true, Err: err}
	}
	defer resp.Body.Close()

	// DuckDuckGo returns HTTP 202 for bot/anomaly challenges and 403/429 for blocks/rate limits.
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, &TypedAdapterError{
			Code:      "blocked",
			Message:   fmt.Sprintf("DuckDuckGo fallback blocked or challenged (HTTP %d); stopping without bypass", resp.StatusCode),
			Block:     true,
			Retryable: false,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, httpStatusToTypedError("DuckDuckGo fallback", resp.StatusCode)
	}

	bodyBytes, err := readBoundedBody(resp.Body, defaultMaxBodyBytes)
	if err != nil {
		return nil, err
	}
	bodyStr := string(bodyBytes)

	if isDDGChallengePage(bodyStr) {
		return nil, &TypedAdapterError{
			Code:      "blocked",
			Message:   "DuckDuckGo returned a CAPTCHA/anti-bot challenge; stopping without bypass",
			Block:     true,
			Retryable: false,
		}
	}

	sources := parseDDGHTMLResults(bodyStr, limit, time.Now().UTC())
	if len(sources) == 0 && strings.Contains(strings.ToLower(bodyStr), "captcha") {
		return nil, &TypedAdapterError{
			Code:      "blocked",
			Message:   "DuckDuckGo returned a CAPTCHA page; stopping without bypass",
			Block:     true,
			Retryable: false,
		}
	}

	return sources, nil
}

func isDDGChallengePage(body string) bool {
	lower := strings.ToLower(body)
	markers := []string{
		"anomaly-modal",
		"challenge-form",
		"challenge-submit",
		"cc=botnet",
		"unfortunately, bots use duckduckgo",
		"bots use duckduckgo",
		"g-recaptcha",
		"h-captcha",
		"cf-turnstile",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

func parseDDGHTMLResults(body string, limit int, retrievedAt time.Time) []model.Source {
	anchorLocs := ddgAnchorTagPattern.FindAllStringSubmatchIndex(body, -1)
	if len(anchorLocs) == 0 {
		return nil
	}

	sources := make([]model.Source, 0, min(len(anchorLocs), limit))
	scope := security.DefaultLivePermissionScope()
	version := VersionSearXNG

	for i, loc := range anchorLocs {
		if len(sources) >= limit {
			break
		}
		openTag := body[loc[0]:loc[1]]
		rawTitle := body[loc[2]:loc[3]]

		hrefMatch := ddgHrefAttrPattern.FindStringSubmatch(openTag)
		if len(hrefMatch) == 0 {
			continue
		}
		rawHref := firstNonEmpty(hrefMatch[1], hrefMatch[2], hrefMatch[3])
		rawHref = html.UnescapeString(strings.TrimSpace(rawHref))

		finalURL, err := unwrapDDGURL(rawHref)
		if err != nil {
			continue
		}

		// Bound snippet lookup to the slice between this result anchor and the next anchor.
		blockEnd := len(body)
		if i+1 < len(anchorLocs) {
			blockEnd = anchorLocs[i+1][0]
		}
		block := body[loc[1]:blockEnd]

		title := cleanDDGText(rawTitle)
		var excerpt string
		if sm := ddgSnippetPattern.FindStringSubmatch(block); len(sm) >= 2 {
			excerpt = truncateRunes(cleanDDGText(sm[1]), defaultMaxExcerpt)
		}
		if title == "" && excerpt == "" {
			continue
		}

		var titlePtr *string
		if title != "" {
			titlePtr = strPtr(title)
		}
		rank := len(sources) + 1

		sources = append(sources, model.Source{
			Provider:          model.ProviderGoogle,
			AdapterSlug:       searXNGSlug,
			AdapterBackend:    ddgFallbackBackend,
			AdapterVersion:    strPtr(version),
			AvailabilityClass: model.AvailabilityBestEffort,
			Upstream:          strPtr("duckduckgo"),
			CanonicalURL:      finalURL,
			LinkKind:          model.LinkOriginal,
			Title:             titlePtr,
			BodyExcerpt:       excerpt,
			RetrievedAt:       retrievedAt,
			EvidenceKind:      model.EvidenceKindSERPSnippet,
			Engagement:        map[string]int{},
			ProviderRank:      intPtr(rank),
			EvidenceLabel:     model.EvidenceSearchSnippet,
			PermissionScope:   scope,
		})
	}

	return sources
}

// unwrapDDGURL extracts the destination URL from DuckDuckGo /l/?uddg=<encoded> redirect links
// and validates the resulting URL with security.ValidateHTTPURL.
func unwrapDDGURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", security.ErrInvalidURL
	}
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	} else if strings.HasPrefix(s, "/") {
		s = "https://duckduckgo.com" + s
	}

	parsed, err := url.Parse(s)
	if err != nil {
		return "", err
	}
	if uddg := parsed.Query().Get("uddg"); uddg != "" {
		s = uddg
	}
	return security.ValidateHTTPURL(s)
}

func cleanDDGText(raw string) string {
	noTags := stripHTMLTags(raw)
	unescaped := html.UnescapeString(noTags)
	sanitized := security.SanitizeTerminal(unescaped)
	return strings.TrimSpace(ddgSpacePattern.ReplaceAllString(sanitized, " "))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
