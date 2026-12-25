package storage

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/mayankdev-oss/fusion/internal/model"
)

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func sampleReport(text string) model.Report {
	return model.Report{
		ShortAnswer: model.CitedStatement{
			Text:        text,
			CitationIDs: []string{"W1"},
		},
		Findings: []model.CitedStatement{
			{Text: "Finding 1", CitationIDs: []string{"R1"}},
		},
		Disagreements: []model.CitedStatement{},
		TrendContext: model.TrendContext{
			Text:        "Trends not requested.",
			CitationIDs: []string{},
			Status:      model.TrendContextNotRequested,
		},
		Limitations: []string{"Reddit: best_effort"},
		Conclusion: model.CitedStatement{
			Text:        "Conclusion.",
			CitationIDs: []string{"W1"},
		},
		Coverage:             model.CoverageLimited,
		InsufficientEvidence: false,
	}
}

func sampleSource(id string, cacheAllowed bool, isDemo bool) model.Source {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	return model.Source{
		ID:                id,
		Provider:          model.ProviderReddit,
		AdapterSlug:       "reddit_local",
		AdapterBackend:    "reddrix:adaptive",
		AdapterVersion:    strPtr("0.4.1"),
		AvailabilityClass: model.AvailabilityBestEffort,
		ProviderItemID:    strPtr("t3_abc"),
		CanonicalURL:      "https://www.reddit.com/r/golang/comments/abc/test/",
		LinkKind:          model.LinkOriginal,
		Title:             strPtr("Test post"),
		BodyExcerpt:       "Sample excerpt content for " + id,
		PublishedAt:       &now,
		RetrievedAt:       now,
		EvidenceKind:      model.EvidenceKindRedditPost,
		ReplyDepth:        intPtr(0),
		Community:         strPtr("golang"),
		Engagement:        map[string]int{"score": 42},
		ProviderRank:      intPtr(1),
		EvidenceLabel:     model.EvidenceCommunityAnecdote,
		PermissionScope: model.PermissionScope{
			Collect:        true,
			Display:        true,
			Cache:          cacheAllowed,
			InferenceLocal: true,
			Export:         true,
		},
		IsDemo: isDemo,
	}
}

func TestOpenCreatesAllNineTablesAndPersistsAcrossRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "fusion.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q) failed: %v", dbPath, err)
	}

	expectedTables := []string{
		"searches",
		"sources",
		"reports",
		"trend_cache",
		"source_edges",
		"spend_ledger",
		"adapter_health",
		"adapter_manifest",
		"smoke_test_runs",
	}
	for _, tbl := range expectedTables {
		var name string
		err := db.sql.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name)
		if err != nil {
			t.Fatalf("expected table %q to exist: %v", tbl, err)
		}
	}

	// Verify WAL mode on file DB and foreign_keys=ON.
	var journalMode string
	if err := db.sql.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected WAL mode on file DB, got %q", journalMode)
	}
	var fk int
	if err := db.sql.QueryRow(`PRAGMA foreign_keys;`).Scan(&fk); err != nil {
		t.Fatalf("query foreign_keys: %v", err)
	}
	if fk != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", fk)
	}

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	searchID := uuid.New()
	if err := db.SaveSearch(model.SearchRecord{
		ID:          searchID,
		Query:       "Go TUI frameworks",
		FiltersJSON: `{"mode":"quick"}`,
		CreatedAt:   now,
		Status:      "completed",
	}); err != nil {
		t.Fatalf("SaveSearch: %v", err)
	}

	// Mix cache-allowed, cache-denied, and demo sources.
	saved, err := db.SaveSources(searchID, []model.Source{
		sampleSource("R1", true, false),
		sampleSource("R2", false, false), // must be skipped
		sampleSource("D1", false, true),  // demo always allowed
	}, 30*time.Minute, now)
	if err != nil {
		t.Fatalf("SaveSources: %v", err)
	}
	if saved != 2 {
		t.Fatalf("expected 2 saved sources (R1 and demo D1), got %d", saved)
	}

	edges := []model.SourceEdge{
		{
			SearchID:       searchID,
			ChildSourceID:  "C1",
			ParentSourceID: strPtr("R1"),
			RootSourceID:   strPtr("R1"),
			Relation:       "reply_to",
		},
	}
	if err := db.SaveSourceEdges(searchID, edges); err != nil {
		t.Fatalf("SaveSourceEdges: %v", err)
	}

	scope := model.PermissionScope{Cache: true, Display: true, Export: true}
	if err := db.SaveReport(searchID, "hash-1", sampleReport("Persisted answer"), scope, 30*time.Minute, now); err != nil {
		t.Fatalf("SaveReport: %v", err)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen DB from disk and verify restart persistence.
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen DB: %v", err)
	}
	defer reopened.Close()

	gotSearch, err := reopened.GetSearch(searchID)
	if err != nil {
		t.Fatalf("GetSearch after reopen: %v", err)
	}
	if gotSearch.Query != "Go TUI frameworks" || gotSearch.Status != "completed" {
		t.Fatalf("unexpected search after reopen: %+v", gotSearch)
	}

	listed, err := reopened.ListSearches(10)
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListSearches after reopen: len=%d err=%v", len(listed), err)
	}

	gotSources, err := reopened.GetSources(searchID, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("GetSources after reopen: %v", err)
	}
	if len(gotSources) != 2 {
		t.Fatalf("expected 2 sources after reopen, got %d", len(gotSources))
	}
	if gotSources[0].ID != "D1" || gotSources[1].ID != "R1" {
		t.Fatalf("unexpected source IDs: %s, %s", gotSources[0].ID, gotSources[1].ID)
	}
	if gotSources[1].BodyExcerpt != "Sample excerpt content for R1" {
		t.Fatalf("unexpected excerpt: %q", gotSources[1].BodyExcerpt)
	}

	gotEdges, err := reopened.GetSourceEdges(searchID)
	if err != nil || len(gotEdges) != 1 || *gotEdges[0].ParentSourceID != "R1" {
		t.Fatalf("unexpected edges after reopen: %+v err=%v", gotEdges, err)
	}

	gotReport, gotHash, err := reopened.GetReport(searchID, now.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("GetReport after reopen: %v", err)
	}
	if gotHash != "hash-1" || gotReport.ShortAnswer.Text != "Persisted answer" {
		t.Fatalf("unexpected report after reopen: hash=%q report=%+v", gotHash, gotReport)
	}
}

func TestSaveReportPermissionDeniedWhenCacheFalse(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	now := time.Now().UTC()
	searchID := uuid.New()
	if err := db.SaveSearch(model.SearchRecord{ID: searchID, Query: "q", CreatedAt: now, Status: "ok"}); err != nil {
		t.Fatalf("SaveSearch: %v", err)
	}

	err = db.SaveReport(searchID, "h1", sampleReport("denied"), model.PermissionScope{Cache: false}, 30*time.Minute, now)
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
}

func TestPurgeExpiredAndClearHistoryAndCache(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	oldID := uuid.New()
	freshID := uuid.New()
	for _, item := range []struct {
		id    uuid.UUID
		query string
	}{
		{oldID, "old query"},
		{freshID, "fresh query"},
	} {
		if err := db.SaveSearch(model.SearchRecord{ID: item.id, Query: item.query, CreatedAt: now, Status: "ok"}); err != nil {
			t.Fatalf("SaveSearch: %v", err)
		}
	}

	scope := model.PermissionScope{Cache: true}
	if _, err := db.SaveSources(oldID, []model.Source{sampleSource("R1", true, false)}, 10*time.Minute, now); err != nil {
		t.Fatalf("SaveSources old: %v", err)
	}
	if _, err := db.SaveSources(freshID, []model.Source{sampleSource("R2", true, false)}, 60*time.Minute, now); err != nil {
		t.Fatalf("SaveSources fresh: %v", err)
	}
	if err := db.SaveReport(oldID, "h-old", sampleReport("old"), scope, 10*time.Minute, now); err != nil {
		t.Fatalf("SaveReport old: %v", err)
	}
	if err := db.SaveReport(freshID, "h-fresh", sampleReport("fresh"), scope, 60*time.Minute, now); err != nil {
		t.Fatalf("SaveReport fresh: %v", err)
	}
	if err := db.PutTrendCache(CacheKindTrendingNow, "old", "IN", "en-in", "24h", []byte(`[]`), scope, 10*time.Minute, now); err != nil {
		t.Fatalf("PutTrendCache old: %v", err)
	}
	if err := db.PutTrendCache(CacheKindTrendingNow, "fresh", "IN", "en-in", "24h", []byte(`[]`), scope, 60*time.Minute, now); err != nil {
		t.Fatalf("PutTrendCache fresh: %v", err)
	}

	// Verify expired report returns ErrExpired before purge.
	checkAt := now.Add(15 * time.Minute)
	if _, _, err := db.GetReport(oldID, checkAt); !errors.Is(err, ErrExpired) {
		t.Fatalf("expected ErrExpired for old report, got %v", err)
	}
	if srcs, err := db.GetSources(oldID, checkAt); err != nil || len(srcs) != 0 {
		t.Fatalf("expected 0 unexpired sources for oldID, got %d (err=%v)", len(srcs), err)
	}

	res, err := db.PurgeExpired(checkAt)
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if res.SourcesDeleted != 1 || res.ReportsDeleted != 1 || res.TrendCacheDeleted != 1 {
		t.Fatalf("unexpected purge result: %+v", res)
	}

	// Fresh data remains after purge.
	if _, _, err := db.GetReport(freshID, checkAt); err != nil {
		t.Fatalf("expected fresh report to survive purge, got %v", err)
	}

	// Keep one health entry and ledger entry to verify ClearHistory preserves them.
	if err := db.RecordLocalZero("2026-12-25", "llama_cpp"); err != nil {
		t.Fatalf("RecordLocalZero: %v", err)
	}
	cb := NewCircuitBreaker(db, 30*time.Minute, 3)
	if err := cb.RecordSuccess("searxng", "http", now); err != nil {
		t.Fatalf("RecordSuccess: %v", err)
	}

	// ClearCache removes only trend_cache.
	if err := db.ClearCache(); err != nil {
		t.Fatalf("ClearCache: %v", err)
	}
	if _, _, _, err := db.GetTrendCache(CacheKindTrendingNow, "fresh", "IN", "en-in", "24h", checkAt, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after ClearCache, got %v", err)
	}
	if _, err := db.GetSearch(freshID); err != nil {
		t.Fatalf("expected searches to survive ClearCache, got %v", err)
	}

	// ClearHistory removes searches/sources/reports/edges while preserving health & ledger.
	if err := db.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory: %v", err)
	}
	searches, err := db.ListSearches(10)
	if err != nil || len(searches) != 0 {
		t.Fatalf("expected 0 searches after ClearHistory, got %d (err=%v)", len(searches), err)
	}
	if ledger, err := db.ListLedger("2026-12-25"); err != nil || len(ledger) != 1 {
		t.Fatalf("expected spend_ledger preserved after ClearHistory, got %d (err=%v)", len(ledger), err)
	}
	if _, err := db.GetHealth("searxng", "http"); err != nil {
		t.Fatalf("expected adapter_health preserved after ClearHistory, got %v", err)
	}
}
