package storage

import (
	"errors"
	"testing"
	"time"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func TestTrendCachePermissionAndTTLAndStaleFlag(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	denied := model.PermissionScope{Collect: true, Display: true, Cache: false}
	allowed := model.PermissionScope{Collect: true, Display: true, Cache: true}

	items := []model.TrendingNowItem{
		{Keyword: "golang 1.26", Geo: "IN", ObservedAt: now},
	}

	// Permission denied must not write to trend_cache.
	if err := db.PutTrendingNow("IN", "en-IN", 24, items, denied, now); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	if _, _, _, err := db.GetTrendingNow("IN", "en-IN", 24, now, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after denied write, got %v", err)
	}

	// Permitted write succeeds with 60m TTL.
	if err := db.PutTrendingNow("IN", "en-IN", 24, items, allowed, now); err != nil {
		t.Fatalf("PutTrendingNow: %v", err)
	}

	// Fresh read at +59m.
	got, fetchedAt, isStale, err := db.GetTrendingNow("in", "EN-IN", 24, now.Add(59*time.Minute), false)
	if err != nil {
		t.Fatalf("GetTrendingNow fresh: %v", err)
	}
	if isStale {
		t.Fatalf("expected fresh entry at +59m")
	}
	if !fetchedAt.Equal(now) {
		t.Fatalf("expected fetchedAt=%v, got %v", now, fetchedAt)
	}
	if len(got) != 1 || got[0].Keyword != "golang 1.26" {
		t.Fatalf("unexpected items: %+v", got)
	}

	// Expired read at +60m with allowStale=false is rejected.
	if _, _, stale, err := db.GetTrendingNow("IN", "en-IN", 24, now.Add(60*time.Minute), false); !errors.Is(err, ErrExpired) || !stale {
		t.Fatalf("expected ErrExpired and isStale=true, got err=%v isStale=%v", err, stale)
	}

	// Expired read with allowStale=true returns payload + fetchedAt + isStale=true explicitly.
	gotStale, fetchedStale, isStale, err := db.GetTrendingNow("IN", "en-IN", 24, now.Add(90*time.Minute), true)
	if err != nil {
		t.Fatalf("GetTrendingNow stale allowed: %v", err)
	}
	if !isStale || !fetchedStale.Equal(now) || len(gotStale) != 1 {
		t.Fatalf("expected explicit stale payload with fetchedAt=%v, got isStale=%v fetchedAt=%v len=%d", now, isStale, fetchedStale, len(gotStale))
	}
}

func TestKeywordTrendCacheNormalization(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	allowed := model.PermissionScope{Cache: true}
	interest := 75
	report := model.TopicTrendReport{
		SourceID:      "T1",
		Keyword:       "Local LLM Tooling",
		Geo:           "IN",
		RangeStart:    now.Add(-30 * 24 * time.Hour),
		RangeEnd:      now,
		SearchType:    "web",
		RetrievedAt:   now,
		Normalization: "relative_0_100",
		Timeline: []model.TopicTrendPoint{
			{Timestamp: now, Interest: &interest},
		},
		DataStatus: model.TrendDataAvailable,
	}

	if err := db.PutKeywordTrend("  Local   LLM\tTooling ", "in", "en-IN", "today 1-m", "WEB", report, allowed, now); err != nil {
		t.Fatalf("PutKeywordTrend: %v", err)
	}

	// Normalized lookup hits the same cache row.
	got, fetchedAt, isStale, err := db.GetKeywordTrend("local llm tooling", "IN", "en-in", "today 1-m", "web", now.Add(10*time.Minute), false)
	if err != nil {
		t.Fatalf("GetKeywordTrend: %v", err)
	}
	if isStale || !fetchedAt.Equal(now) || got.SourceID != "T1" || *got.Timeline[0].Interest != 75 {
		t.Fatalf("unexpected keyword trend result: isStale=%v fetchedAt=%v report=%+v", isStale, fetchedAt, got)
	}

	// Different search type misses cache.
	if _, _, _, err := db.GetKeywordTrend("local llm tooling", "IN", "en-in", "today 1-m", "news", now.Add(10*time.Minute), true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected cache miss for different search_type, got %v", err)
	}
}
