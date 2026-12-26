package research

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"github.com/mayankdev-oss/fusion/internal/config"
	"github.com/mayankdev-oss/fusion/internal/model"
	"github.com/mayankdev-oss/fusion/internal/security"
)

const (
	defaultMaxConcurrency = 4
	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 100 * time.Millisecond
)

// OrchestratorOptions wires replaceable adapters, circuit-breaker gate, spend
// recorder, authorization policy, and optional synthesis client.
type OrchestratorOptions struct {
	Adapters       AdapterLookup
	Health         HealthGate
	Spend          SpendRecorder
	Policy         *security.Policy
	LLM            LLMClient
	MaxConcurrency int // 0 defaults to 4; capped at 4.
	MaxRetries     int // 0 defaults to 2; negative disables retries; capped at 2 (BR-8).
	RetryBaseDelay time.Duration
	Sleep          func(ctx context.Context, d time.Duration) error
	Now            func() time.Time
	OnEvent        func(model.AdapterEvent)
	GroqConfirmed  bool
	GroqConfig     config.Config
	SynthesisOpts  SynthesisOptions
}

// Orchestrator coordinates bounded concurrent provider retrieval, circuit-breaker
// gating, Deep-mode Reddit enrichment, snapshot freezing, and optional synthesis.
type Orchestrator struct {
	opts OrchestratorOptions
}

// NewOrchestrator constructs an Orchestrator with safe v0.3 defaults.
func NewOrchestrator(opts OrchestratorOptions) *Orchestrator {
	if opts.MaxConcurrency <= 0 {
		opts.MaxConcurrency = defaultMaxConcurrency
	}
	if opts.MaxConcurrency > defaultMaxConcurrency {
		opts.MaxConcurrency = defaultMaxConcurrency
	}
	if opts.MaxRetries == 0 {
		opts.MaxRetries = defaultMaxRetries
	} else if opts.MaxRetries < 0 {
		opts.MaxRetries = 0
	} else if opts.MaxRetries > defaultMaxRetries {
		opts.MaxRetries = defaultMaxRetries
	}
	if opts.RetryBaseDelay <= 0 {
		opts.RetryBaseDelay = defaultRetryBaseDelay
	}
	if opts.Sleep == nil {
		opts.Sleep = sleepWithContext
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Orchestrator{opts: opts}
}

// ResearchResult holds the complete outcome of an orchestrated search run,
// including partial allowed evidence when providers or synthesis fail.
type ResearchResult struct {
	Plan             ExecutionPlan
	Snapshot         model.EvidenceSnapshot
	SourcesByID      map[string]model.Source
	Edges            []model.SourceEdge
	Trend            *model.TopicTrendReport
	Report           *model.Report
	SynthesisResult  *SynthesisResult
	SynthesisErr     error
	NormalizeStats   NormalizeStats
	ProviderStatuses []model.ProviderStatus
	ElapsedMS        int64
}

// Run executes plan with up to 4 concurrent authorized providers, respecting
// HealthGate circuit breakers (BR-4), bounded transient retries (BR-8), context
// cancellation, deadlines, optional Deep Reddit enrichment, and optional synthesis.
func (o *Orchestrator) Run(ctx context.Context, plan ExecutionPlan) (ResearchResult, error) {
	start := o.opts.Now()
	result := ResearchResult{
		Plan: plan,
	}

	if o.opts.Adapters == nil {
		return result, errors.New("orchestrator requires non-nil Adapters lookup")
	}

	totalCtx := ctx
	var cancelTotal context.CancelFunc
	if plan.TotalDeadline > 0 {
		totalCtx, cancelTotal = context.WithTimeout(ctx, plan.TotalDeadline)
		defer cancelTotal()
	}

	var (
		mu       sync.Mutex
		emitMu   sync.Mutex
		sources  []model.Source
		trend    *model.TopicTrendReport
		statuses []model.ProviderStatus
	)

	// Record any providers denied during planning so status transparency is preserved.
	for p, reason := range plan.DeniedProviders {
		r := reason
		st := model.ProviderStatus{
			Provider:          p,
			AdapterSlug:       string(p),
			AdapterBackend:    "policy",
			Stage:             "plan",
			State:             model.ProviderDisabled,
			AvailabilityClass: model.AvailabilityBestEffort,
			DegradedReason:    &r,
			CircuitState:      model.CircuitClosed,
			CostState:         model.CostZeroLocal,
		}
		statuses = append(statuses, st)
	}

	emitSafe := func(ev model.AdapterEvent) {
		if o.opts.OnEvent == nil {
			return
		}
		emitMu.Lock()
		o.opts.OnEvent(ev)
		emitMu.Unlock()
	}

	// Stage 1: concurrent primary retrieval bounded by semaphore (<= 4).
	primaryCtx := totalCtx
	var cancelPrimary context.CancelFunc
	if plan.PrimaryStageDeadline > 0 {
		primaryCtx, cancelPrimary = context.WithTimeout(totalCtx, plan.PrimaryStageDeadline)
		defer cancelPrimary()
	}

	sem := make(chan struct{}, o.opts.MaxConcurrency)
	var wg sync.WaitGroup

	for _, provider := range plan.AllowedProviders {
		p := provider
		adapter, ok := o.opts.Adapters.Get(p)
		if !ok || adapter == nil {
			reason := fmt.Sprintf("no adapter registered for %s", p)
			st := model.ProviderStatus{
				Provider:          p,
				AdapterSlug:       string(p),
				AdapterBackend:    "unregistered",
				Stage:             "primary",
				State:             model.ProviderUnsupportedByConfig,
				AvailabilityClass: model.AvailabilityBestEffort,
				DegradedReason:    &reason,
				CircuitState:      model.CircuitClosed,
				CostState:         model.CostZeroLocal,
			}
			mu.Lock()
			statuses = append(statuses, st)
			mu.Unlock()
			emitSafe(model.AdapterEvent{Status: &st})
			continue
		}

		wg.Add(1)
		go func(prov model.Provider, ad model.Adapter) {
			defer wg.Done()

			// Acquire semaphore respecting cancellation.
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-primaryCtx.Done():
				reason := primaryCtx.Err().Error()
				state := model.ProviderCancelled
				if errors.Is(primaryCtx.Err(), context.DeadlineExceeded) {
					state = model.ProviderTimeout
				}
				meta := ad.Meta()
				st := model.ProviderStatus{
					Provider:          prov,
					AdapterSlug:       meta.Slug,
					AdapterBackend:    meta.Backend,
					Stage:             "primary",
					State:             state,
					AvailabilityClass: meta.AvailabilityClass,
					DegradedReason:    &reason,
					CircuitState:      model.CircuitClosed,
					CostState:         model.CostZeroLocal,
				}
				mu.Lock()
				statuses = append(statuses, st)
				mu.Unlock()
				emitSafe(model.AdapterEvent{Status: &st})
				return
			}

			meta := ad.Meta()
			// BR-4: check circuit breaker before invoking adapter.
			if o.opts.Health != nil {
				allowed, circState, reason := o.opts.Health.Allow(meta.Slug, meta.Backend, o.opts.Now())
				if !allowed {
					if reason == "" {
						reason = "circuit open"
					}
					st := model.ProviderStatus{
						Provider:          prov,
						AdapterSlug:       meta.Slug,
						AdapterBackend:    meta.Backend,
						Stage:             "primary",
						State:             model.ProviderSkippedCircuitOpen,
						AvailabilityClass: meta.AvailabilityClass,
						DegradedReason:    &reason,
						CircuitState:      circState,
						CostState:         model.CostZeroLocal,
					}
					mu.Lock()
					statuses = append(statuses, st)
					mu.Unlock()
					emitSafe(model.AdapterEvent{Status: &st})
					return
				}
			}

			var provSources []model.Source
			var provTrend *model.TopicTrendReport
			var localMu sync.Mutex
			collectEmit := func(ev model.AdapterEvent) {
				if ev.Source != nil {
					localMu.Lock()
					provSources = append(provSources, *ev.Source)
					localMu.Unlock()
				}
				if ev.Trend != nil {
					localMu.Lock()
					tc := *ev.Trend
					provTrend = &tc
					localMu.Unlock()
				}
				emitSafe(ev)
			}

			st := o.runAdapterWithRetry(primaryCtx, ad, plan.Request, plan.Request.Limits, collectEmit)

			mu.Lock()
			statuses = append(statuses, st)
			sources = append(sources, provSources...)
			if provTrend != nil {
				trend = provTrend
			}
			mu.Unlock()
			emitSafe(model.AdapterEvent{Status: &st})
		}(p, adapter)
	}

	wg.Wait()

	// Stage 2: Deep-mode bounded Reddit thread enrichment (up to RedditEnrichmentPosts, max 5 default).
	if plan.Request.Mode == model.ModeDeep &&
		plan.Request.EnrichmentEnabled &&
		plan.Request.Limits.RedditEnrichmentPosts > 0 &&
		plan.EnrichStageDeadline > 0 &&
		totalCtx.Err() == nil {
		if redditAd, ok := o.opts.Adapters.Get(model.ProviderReddit); ok && redditAd != nil {
			meta := redditAd.Meta()
			if meta.SupportsThreadEnrich {
				if enricher, implements := redditAd.(ThreadEnricher); implements {
					postURLs := selectRedditPostsForEnrichment(plan.Request.Query, sources, plan.Request.Limits.RedditEnrichmentPosts, o.opts.Now())
					if len(postURLs) > 0 {
						enrichCtx, cancelEnrich := context.WithTimeout(totalCtx, plan.EnrichStageDeadline)
						var enrichedSources []model.Source
						var enrichMu sync.Mutex
						enrichEmit := func(ev model.AdapterEvent) {
							if ev.Source != nil {
								enrichMu.Lock()
								enrichedSources = append(enrichedSources, *ev.Source)
								enrichMu.Unlock()
							}
							emitSafe(ev)
						}
						commentsPerPost := plan.Request.Limits.RedditCommentsPerPost
						if commentsPerPost <= 0 {
							commentsPerPost = 10
						}
						enrichStart := o.opts.Now()
						enrichStatus, enrichErr := enricher.EnrichThreads(
							enrichCtx,
							plan.Request,
							postURLs,
							commentsPerPost,
							plan.Request.Limits.RedditReplyDepth,
							enrichEmit,
						)
						cancelEnrich()
						if enrichStatus.Stage == "" {
							enrichStatus.Stage = "enrich"
						}
						if enrichStatus.Provider == "" {
							enrichStatus.Provider = model.ProviderReddit
						}
						if enrichStatus.AdapterSlug == "" {
							enrichStatus.AdapterSlug = meta.Slug
						}
						if enrichStatus.AdapterBackend == "" {
							enrichStatus.AdapterBackend = meta.Backend
						}
						if enrichStatus.AvailabilityClass == "" {
							enrichStatus.AvailabilityClass = meta.AvailabilityClass
						}
						if enrichStatus.ElapsedMS == 0 {
							enrichStatus.ElapsedMS = o.opts.Now().Sub(enrichStart).Milliseconds()
						}
						if enrichErr != nil && enrichStatus.State == "" {
							reason := enrichErr.Error()
							enrichStatus.State = model.ProviderDegraded
							enrichStatus.DegradedReason = &reason
						}
						if enrichStatus.State == "" {
							enrichStatus.State = model.ProviderOK
						}
						if enrichStatus.CostState == "" {
							enrichStatus.CostState = model.CostZeroLocal
						}
						sources = append(sources, enrichedSources...)
						statuses = append(statuses, enrichStatus)
						emitSafe(model.AdapterEvent{Status: &enrichStatus})
					}
				}
			}
		}
	}

	// Build frozen EvidenceSnapshot from all retrieved permitted sources.
	snapshot, sourcesByID, edges, normStats, trendCopy, err := buildSnapshotInternal(
		plan.Request,
		sources,
		trend,
		statuses,
		o.opts.Now(),
	)
	if err != nil {
		result.ProviderStatuses = statuses
		result.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
		return result, err
	}

	result.Snapshot = snapshot
	result.SourcesByID = sourcesByID
	result.Edges = edges
	result.Trend = trendCopy
	result.NormalizeStats = normStats
	result.ProviderStatuses = snapshot.ProviderStatuses

	// Optional Synthesis (never auto-falls back to Groq; failure preserves sources/snapshot).
	if plan.Request.AIEnabled && o.opts.LLM != nil {
		synthOpts := o.opts.SynthesisOpts
		if synthOpts.Policy == nil {
			synthOpts.Policy = o.opts.Policy
		}
		if synthOpts.MaxCompletionTokens <= 0 {
			synthOpts.MaxCompletionTokens = plan.Request.Limits.MaxCompletionTokens
		}

		if o.opts.LLM.Backend() == model.InferenceGroq {
			// Enforce explicit opt-in guard even when wired directly.
			if !o.opts.GroqConfirmed || !o.opts.GroqConfig.Inference.GroqEnabled {
				result.SynthesisErr = errors.New("groq synthesis refused: explicit opt-in and confirmation required (BR-10)")
			} else {
				res, synthErr := o.runGroqSynthesisWithBudget(totalCtx, plan.SynthesisDeadline, snapshot, sourcesByID, o.opts.LLM, o.opts.GroqConfig, plan.EstimatedCost, synthOpts)
				if synthErr != nil {
					result.SynthesisErr = synthErr
				} else {
					r := res.Report
					result.Report = &r
					result.SynthesisResult = &res
				}
			}
		} else {
			synthCtx := totalCtx
			var cancelSynth context.CancelFunc
			if plan.SynthesisDeadline > 0 {
				synthCtx, cancelSynth = context.WithTimeout(totalCtx, plan.SynthesisDeadline)
				defer cancelSynth()
			}
			res, synthErr := Synthesize(synthCtx, snapshot, sourcesByID, o.opts.LLM, synthOpts)
			if o.opts.Spend != nil {
				day := o.opts.Now().UTC().Format("2006-01-02")
				_ = o.opts.Spend.RecordLocalZero(day, o.opts.LLM.Name())
			}
			if synthErr != nil {
				result.SynthesisErr = synthErr
			} else {
				r := res.Report
				result.Report = &r
				result.SynthesisResult = &res
			}
		}
	}

	result.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
	return result, nil
}

// ReSynthesizeGroq explicitly re-synthesizes an EXISTING frozen EvidenceSnapshot
// using Groq with zero adapter calls and zero re-fetch (BR-10).
// Requires confirmed=true, groq_enabled=true, GROQ_API_KEY, and SpendRecorder reservation/reconciliation.
func (o *Orchestrator) ReSynthesizeGroq(
	ctx context.Context,
	snapshot model.EvidenceSnapshot,
	sourcesByID map[string]model.Source,
	groqClient LLMClient,
	cfg config.Config,
	confirmed bool,
	estimatedCost model.MicroUSD,
) (SynthesisResult, error) {
	if !confirmed {
		return SynthesisResult{}, errors.New("groq re-synthesis refused: explicit user confirmation required (BR-10)")
	}
	if !cfg.Inference.GroqEnabled {
		return SynthesisResult{}, errors.New("groq re-synthesis refused: inference.groq_enabled is false")
	}
	if strings.TrimSpace(cfg.GroqAPIKey()) == "" {
		return SynthesisResult{}, errors.New("groq re-synthesis refused: GROQ_API_KEY is not set")
	}
	if groqClient == nil || groqClient.Backend() != model.InferenceGroq {
		return SynthesisResult{}, errors.New("groq re-synthesis requires a groq LLMClient")
	}

	synthOpts := o.opts.SynthesisOpts
	if synthOpts.Policy == nil {
		synthOpts.Policy = o.opts.Policy
	}
	if synthOpts.MaxCompletionTokens <= 0 {
		synthOpts.MaxCompletionTokens = cfg.Inference.MaxCompletionTokens
	}
	if estimatedCost <= 0 {
		estimatedCost = EstimateGroqCost(cfg.Inference.InputTokenBudget, synthOpts.MaxCompletionTokens, synthOpts.AllowRepair)
	}

	return o.runGroqSynthesisWithBudget(ctx, MaxSynthesisDeadline, snapshot, sourcesByID, groqClient, cfg, estimatedCost, synthOpts)
}

func (o *Orchestrator) runGroqSynthesisWithBudget(
	ctx context.Context,
	deadline time.Duration,
	snapshot model.EvidenceSnapshot,
	sourcesByID map[string]model.Source,
	groqClient LLMClient,
	cfg config.Config,
	estimatedCost model.MicroUSD,
	synthOpts SynthesisOptions,
) (SynthesisResult, error) {
	softLimit, err := cfg.Budget.DailySoftLimit()
	if err != nil {
		return SynthesisResult{}, fmt.Errorf("invalid daily soft limit: %w", err)
	}

	day := o.opts.Now().UTC().Format("2006-01-02")
	var reservationID string
	if o.opts.Spend != nil {
		reservationID, err = o.opts.Spend.Reserve(ctx, day, "groq", estimatedCost, softLimit)
		if err != nil {
			return SynthesisResult{}, fmt.Errorf("groq budget reservation failed: %w", err)
		}
	}

	synthCtx := ctx
	var cancel context.CancelFunc
	if deadline > 0 {
		synthCtx, cancel = context.WithTimeout(ctx, deadline)
		defer cancel()
	}

	res, synthErr := Synthesize(synthCtx, snapshot, sourcesByID, groqClient, synthOpts)

	if o.opts.Spend != nil && reservationID != "" {
		if synthErr != nil {
			// Do not guess $0.00 on a failed cloud call whose billable state may be unknown.
			_ = o.opts.Spend.Reconcile(reservationID, nil, string(model.CostUnknown))
		} else if res.ActualCostUSD != nil {
			_ = o.opts.Spend.Reconcile(reservationID, res.ActualCostUSD, string(model.CostReconciled))
		} else {
			_ = o.opts.Spend.Reconcile(reservationID, nil, string(model.CostUnknown))
		}
	}

	return res, synthErr
}

func (o *Orchestrator) runAdapterWithRetry(
	ctx context.Context,
	ad model.Adapter,
	req model.SearchRequest,
	limits model.ModeLimits,
	emit func(model.AdapterEvent),
) model.ProviderStatus {
	meta := ad.Meta()
	start := o.opts.Now()

	var lastStatus model.ProviderStatus
	var lastErr error

	// Repeating a Browserless session could consume more units, even if
	// the error came from the secondary web search.
	retries := o.opts.MaxRetries
	if meta.Backend == model.GoogleAIModeBackend {
		retries = 0
	}
	for attempt := 0; attempt <= retries; attempt++ {
		if ctx.Err() != nil {
			state := model.ProviderCancelled
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state = model.ProviderTimeout
			}
			reason := ctx.Err().Error()
			return model.ProviderStatus{
				Provider:          meta.Provider,
				AdapterSlug:       meta.Slug,
				AdapterBackend:    meta.Backend,
				Stage:             "primary",
				State:             state,
				AvailabilityClass: meta.AvailabilityClass,
				DegradedReason:    &reason,
				CircuitState:      model.CircuitClosed,
				ElapsedMS:         o.opts.Now().Sub(start).Milliseconds(),
				CostState:         model.CostZeroLocal,
			}
		}

		// Track whether this attempt emitted any result before returning.
		attemptCount := 0
		wrappedEmit := func(ev model.AdapterEvent) {
			if ev.Source != nil {
				attemptCount++
			}
			emit(ev)
		}

		st, err := ad.Search(ctx, req, limits, wrappedEmit)
		if st.Provider == "" {
			st.Provider = meta.Provider
		}
		if st.AdapterSlug == "" {
			st.AdapterSlug = meta.Slug
		}
		if st.AdapterBackend == "" {
			st.AdapterBackend = meta.Backend
		}
		if st.Stage == "" {
			st.Stage = "primary"
		}
		if st.AvailabilityClass == "" {
			st.AvailabilityClass = meta.AvailabilityClass
		}
		if st.CostState == "" {
			st.CostState = model.CostZeroLocal
		}
		if st.CircuitState == "" {
			st.CircuitState = model.CircuitClosed
		}
		if st.ResultCount == 0 && attemptCount > 0 {
			st.ResultCount = attemptCount
		}

		lastStatus = st
		lastErr = err

		// Success or honest unsupported_by_config -> done without retrying.
		if err == nil && (st.State == model.ProviderOK || st.State == model.ProviderPartial) {
			if o.opts.Health != nil && st.State == model.ProviderOK {
				_ = o.opts.Health.RecordSuccess(meta.Slug, meta.Backend, o.opts.Now())
			}
			st.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
			return st
		}
		if st.State == model.ProviderUnsupportedByConfig || st.State == model.ProviderDisabled || st.State == model.ProviderCancelled {
			st.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
			return st
		}

		errCode := statusErrorCode(st, err)
		if isBlockOrNonRetryableError(st, err, errCode) {
			if o.opts.Health != nil {
				openNow := isCircuitOpenBlockError(errCode, err)
				h, hErr := o.opts.Health.RecordFailure(meta.Slug, meta.Backend, errCode, openNow, o.opts.Now())
				if hErr == nil {
					st.CircuitState = h.CircuitState
				}
			}
			if st.State == "" || st.State == model.ProviderOK {
				st.State = model.ProviderDegraded
			}
			if st.DegradedReason == nil || *st.DegradedReason == "" {
				r := errCode
				st.DegradedReason = &r
			}
			st.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
			return st
		}

		// Transient failure (timeout / 5xx / temporary network): retry with bounded exponential backoff + jitter.
		if attempt < retries && ctx.Err() == nil && isTransientError(st, err, errCode) {
			backoff := retryBackoff(o.opts.RetryBaseDelay, attempt)
			if sleepErr := o.opts.Sleep(ctx, backoff); sleepErr != nil {
				break
			}
			continue
		}

		// Retries exhausted.
		break
	}

	errCode := statusErrorCode(lastStatus, lastErr)
	if o.opts.Health != nil {
		h, hErr := o.opts.Health.RecordFailure(meta.Slug, meta.Backend, errCode, false, o.opts.Now())
		if hErr == nil {
			lastStatus.CircuitState = h.CircuitState
		}
	}
	if lastStatus.State == "" || lastStatus.State == model.ProviderOK {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			lastStatus.State = model.ProviderTimeout
		} else if ctx.Err() != nil {
			lastStatus.State = model.ProviderCancelled
		} else {
			lastStatus.State = model.ProviderFailed
		}
	}
	if lastStatus.DegradedReason == nil || *lastStatus.DegradedReason == "" {
		r := errCode
		lastStatus.DegradedReason = &r
	}
	lastStatus.ElapsedMS = o.opts.Now().Sub(start).Milliseconds()
	return lastStatus
}

func selectRedditPostsForEnrichment(query string, sources []model.Source, maxPosts int, now time.Time) []string {
	var posts []model.Source
	for _, s := range sources {
		if s.Provider == model.ProviderReddit && s.EvidenceKind == model.EvidenceKindRedditPost && s.CanonicalURL != "" {
			posts = append(posts, s)
		}
	}
	if len(posts) == 0 {
		return nil
	}
	ranked := RankWithinProviders(query, posts, now)
	seen := make(map[string]bool, maxPosts)
	urls := make([]string, 0, maxPosts)
	for _, p := range ranked {
		if seen[p.CanonicalURL] {
			continue
		}
		seen[p.CanonicalURL] = true
		urls = append(urls, p.CanonicalURL)
		if len(urls) >= maxPosts {
			break
		}
	}
	return urls
}

func statusErrorCode(st model.ProviderStatus, err error) string {
	if st.ErrorCode != nil && strings.TrimSpace(*st.ErrorCode) != "" {
		return strings.TrimSpace(*st.ErrorCode)
	}
	if err != nil {
		return err.Error()
	}
	return string(st.State)
}

func isBlockOrNonRetryableError(st model.ProviderStatus, err error, errCode string) bool {
	if st.State == model.ProviderSkippedCircuitOpen || st.State == model.ProviderUnsupportedByConfig {
		return true
	}
	combined := strings.ToLower(errCode)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	if st.DegradedReason != nil {
		combined += " " + strings.ToLower(*st.DegradedReason)
	}
	for _, marker := range []string{
		"403", "429", "401", "forbidden", "rate limit", "rate_limit",
		"cloudflare", "challenge", "captcha", "blocked", "init_fail", "init fail",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}

func isCircuitOpenBlockError(errCode string, err error) bool {
	combined := strings.ToLower(errCode)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	for _, marker := range []string{"403", "429", "cloudflare", "challenge", "blocked", "init_fail", "init fail"} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	return false
}

func isTransientError(st model.ProviderStatus, err error, errCode string) bool {
	if errors.Is(err, context.DeadlineExceeded) || st.State == model.ProviderTimeout {
		return true
	}
	combined := strings.ToLower(errCode)
	if err != nil {
		combined += " " + strings.ToLower(err.Error())
	}
	for _, marker := range []string{
		"timeout", "deadline", "500", "502", "503", "504",
		"bad gateway", "service unavailable", "gateway timeout",
		"connection reset", "temporary", "eof",
	} {
		if strings.Contains(combined, marker) {
			return true
		}
	}
	// Generic failed state with no explicit non-retryable marker gets bounded retry.
	return st.State == model.ProviderFailed && err != nil
}

func retryBackoff(base time.Duration, attempt int) time.Duration {
	d := base << attempt
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	// Add up to 25% deterministic-bounded jitter.
	jitter := time.Duration(rand.Int63n(int64(d/4) + 1))
	return d + jitter
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
