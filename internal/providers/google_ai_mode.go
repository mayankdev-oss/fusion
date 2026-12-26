package providers

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

//go:embed google_ai_mode.py
var googleBridge string

type aiModeResponse struct {
	Ready       bool
	Error, Text string
	Citations   []struct{ Title, URL, Source, Snippet string }
}

type googleAIMode struct {
	key      string
	scope    model.PermissionScope
	fallback *SearXNGAdapter
	run      func(context.Context, map[string]any) (aiModeResponse, error)
}

// Keep credentials off command lines, away from Python tracebacks and out of
// the JSON response. Isolated mode also excludes imports from the current dir.
func runGoogleAI(ctx context.Context, input map[string]any) (aiModeResponse, error) {
	var result aiModeResponse
	python, err := googlePython()
	if err != nil {
		return result, err
	}
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", "-c", googleBridge)
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(name) {
		case "BROWSERLESS_API_KEY", "GROQ_API_KEY", "MONID_API_KEY", "REDDIT_ACCESS_TOKEN":
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return result, errors.New("invalid Google AI Mode input")
	}
	cmd.Stdin = bytes.NewReader(payload)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("Google AI Mode Python helper failed")
	}
	if out.Len() > defaultMaxBodyBytes || json.Unmarshal(out.Bytes(), &result) != nil {
		return result, errors.New("invalid Google AI Mode response")
	}
	switch result.Error {
	case "":
		return result, nil
	case "ImportError", "ModuleNotFoundError":
		return result, errors.New(googleImportError)
	case "BrowserlessQuotaError":
		return result, &TypedAdapterError{Code: "quota", Message: "check Browserless key and remaining units", Block: true}
	case "ChallengeError", "RateLimitError":
		return result, &TypedAdapterError{Code: "blocked", Message: "Google AI Mode was rate limited or blocked", Block: true}
	default:
		return result, errors.New("Google AI Mode returned no usable answer")
	}
}

func (a *googleAIMode) Meta() model.AdapterMeta {
	return model.AdapterMeta{Provider: model.ProviderGoogle, Slug: searXNGSlug, Version: VersionSearXNG, Backend: model.GoogleAIModeBackend, SupportsSearch: true, AvailabilityClass: model.AvailabilityBestEffort, Notes: "Google AI Mode via Browserless (uses units). Standard web search if unavailable."}
}

func (a *googleAIMode) HealthCheck(ctx context.Context) (model.SmokeTestRun, error) {
	start := time.Now()
	r := model.SmokeTestRun{ID: newSmokeID(searXNGSlug, start), StartedAt: start, AdapterSlug: searXNGSlug, Backend: model.GoogleAIModeBackend}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := a.run(ctx, map[string]any{"check": true})
	r.ElapsedMS = time.Since(start).Milliseconds()
	if err == nil && !res.Ready {
		err = errors.New("Python helper is not ready")
	}
	if err != nil {
		r.Result = "fail"
		r.Detail = err.Error()
		return r, err
	}
	r.Result = "partial"
	r.Detail = googleHelperName + " available. Browserless key and quota not tested."
	return r, nil
}

func (a *googleAIMode) Search(ctx context.Context, req model.SearchRequest, limits model.ModeLimits, emit func(model.AdapterEvent)) (model.ProviderStatus, error) {
	start := time.Now()
	st := model.ProviderStatus{Provider: model.ProviderGoogle, AdapterSlug: searXNGSlug, AdapterBackend: model.GoogleAIModeBackend, AvailabilityClass: model.AvailabilityBestEffort, Stage: "search", CircuitState: model.CircuitClosed, CostState: model.CostUnknown}
	lang := strings.Split(strings.ReplaceAll(req.Locale, "_", "-"), "-")[0]
	if lang == "" {
		lang = "en"
	}
	// Include cold runtime extraction and leave six seconds of the standard
	// 40-second retrieval window for web fallback. Do not retry Browserless.
	bounded, cancel := context.WithTimeout(ctx, 34*time.Second)
	defer cancel()
	res, err := a.run(bounded, map[string]any{"query": req.Query, "geo": req.Geo, "lang": lang, "key": a.key})
	sources := a.sources(res, req.Query, limits.SearXNGResults, start.UTC())
	if err == nil && len(sources) == 0 {
		err = errors.New("Google AI Mode returned an empty answer")
	}
	if err != nil {
		reason := security.RedactSecrets(err.Error(), a.key)
		if ctx.Err() == nil && a.fallback != nil {
			// Preserve the true upstream of each web snippet and report the fallback.
			fb, fbErr := a.fallback.Search(ctx, req, limits, func(ev model.AdapterEvent) {
				if emit != nil && ev.Status == nil {
					emit(ev)
				}
			})
			if fbErr == nil && fb.State == model.ProviderOK {
				fb.State = model.ProviderPartial
			}
			if fb.DegradedReason != nil {
				reason += " · " + *fb.DegradedReason
			}
			fb.DegradedReason = strPtr("Google AI Mode: " + reason + " · using web search")
			fb.CostState = model.CostUnknown
			fb.CostUSD = nil
			st, err = fb, fbErr
		} else {
			st.State = model.ProviderDegraded
			if errors.Is(err, context.Canceled) {
				st.State = model.ProviderCancelled
			}
			if errors.Is(err, context.DeadlineExceeded) {
				st.State = model.ProviderTimeout
			}
			st.ErrorCode = strPtr(errorCode(err))
			st.DegradedReason = strPtr(reason)
		}
	} else {
		for i := range sources {
			if emit != nil {
				emit(model.AdapterEvent{Source: &sources[i]})
			}
		}
		st.State = model.ProviderOK
		st.ResultCount = len(sources)
	}
	st.ElapsedMS = time.Since(start).Milliseconds()
	if emit != nil {
		emit(model.AdapterEvent{Status: &st})
	}
	return st, err
}

func (a *googleAIMode) sources(result aiModeResponse, query string, limit int, now time.Time) []model.Source {
	if limit <= 0 {
		limit = searXNGMaxResults
	}
	clean := func(s string) string {
		return strings.TrimSpace(security.SanitizeTerminal(security.RedactSecrets(s, a.key)))
	}
	answer := CleanGoogleAIAnswer(clean(result.Text), query)
	if answer == "" {
		return nil
	}
	var out []model.Source
	seen := map[string]bool{}
	add := func(raw, title, text, upstream string) {
		link, err := security.ValidateHTTPURL(raw)
		if err != nil || seen[link] || (a.key != "" && strings.Contains(link, a.key)) || len(out) >= limit {
			return
		}
		seen[link] = true
		out = append(out, model.Source{Provider: model.ProviderGoogle, AdapterSlug: searXNGSlug, AdapterBackend: model.GoogleAIModeBackend, AdapterVersion: strPtr(VersionSearXNG), Upstream: strPtr(upstream),
			AvailabilityClass: model.AvailabilityBestEffort, CanonicalURL: link, LinkKind: model.LinkOriginal, Title: strPtr(title), BodyExcerpt: text, RetrievedAt: now,
			ProviderRank: intPtr(len(out) + 1), EvidenceKind: model.EvidenceKindSERPSnippet, EvidenceLabel: model.EvidenceSearchSnippet, PermissionScope: a.scope})
	}
	add("https://www.google.com/search?udm=50&q="+url.QueryEscape(query), "Google AI Mode Answer", truncateRunes(answer, 16000), "google_ai_mode")
	for _, c := range result.Citations {
		title := clean(c.Title)
		if title == "" {
			title = clean(c.Source)
		}
		snippet := clean(c.Snippet)
		if title == "" && snippet == "" {
			continue
		}
		if snippet == "" {
			snippet = title
		}
		add(c.URL, truncateRunes(title, 300), truncateRunes(snippet, defaultMaxExcerpt), "google_ai_mode_ref")
	}
	return out
}

// CleanGoogleAIAnswer also handles old snapshots where the Python parser
// flattened the entire page. Google sometimes joins neighboring button labels,
// so match on compacted lines but preserve the original answer formatting.
func CleanGoogleAIAnswer(text, query string) string {
	compact := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(s), ""))
	}
	lines := strings.Split(text, "\n")
	start, end := 0, len(lines)
	q := compact(query)
	// A footer marker cuts off the entire feedback/voice widget, including
	// buttons that can have different wording for signed-in users.
	for i, line := range lines {
		key := compact(line)
		if strings.HasPrefix(key, "aicanmakemistakes,sodouble-checkresponses") ||
			strings.HasPrefix(key, "acopyofthischatwillbeincluded") ||
			strings.HasPrefix(key, "acopyofthischatandthecontentyousharedwillbeincluded") ||
			strings.HasPrefix(key, "googlemayuseaccountandsystemdatatounderstandyourfeedback") ||
			strings.HasPrefix(key, "signintogetmorefromaimode") ||
			strings.HasPrefix(key, "skiptopreviousprompttranscribing") ||
			key == "aimoderesponseisready" {
			end = i
			break
		}
	}
	// Only consume interface labels at the leading edge. A real paragraph
	// about searching or voice controls must survive unchanged.
	for start < end {
		k := compact(lines[start])
		header := strings.HasPrefix(k, "skiptomaincontentaccessibilityhelp") ||
			strings.HasPrefix(k, "aimodeallimagesvideos") ||
			strings.HasPrefix(k, "opensidebarnewthread") ||
			strings.HasPrefix(k, "aimodeconversation:") ||
			strings.HasPrefix(k, "copiedcopyedit")
		wrapped := start > 0 || end < len(lines)
		if k == "" || header || (wrapped && (k == q || k == "copyedit"+q ||
			k == "searching" || k == "searching..." || k == "searching…" ||
			k == "thinking" || k == "thinking…" || k == "thinking...")) {
			start++
			continue
		}
		break
	}
	body := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
	switch compact(body) {
	case "searching", "searching…", "searching...", "thinking…", "thinking...":
		return ""
	}
	body = strings.ReplaceAll(body, "[Highlight start] ", "")
	body = strings.ReplaceAll(body, " [Highlight end]", "")
	body = strings.ReplaceAll(body, "[Highlight start]", "")
	return strings.TrimSpace(strings.ReplaceAll(body, "[Highlight end]", ""))
}
