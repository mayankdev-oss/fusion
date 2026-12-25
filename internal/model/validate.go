package model

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MinQueryRunes is the minimum trimmed query length in Unicode runes.
	MinQueryRunes = 1
	// MaxQueryRunes is the maximum allowed query length in Unicode runes (PRD P-01, TRD §5).
	MaxQueryRunes = 500
)

var (
	// ErrQueryEmpty indicates a blank or whitespace-only query.
	ErrQueryEmpty = errors.New("query must not be empty")
	// ErrQueryTooLong indicates a query exceeding MaxQueryRunes.
	ErrQueryTooLong = fmt.Errorf("query must be at most %d characters", MaxQueryRunes)
	// ErrQueryControlChar indicates a query containing disallowed control characters.
	ErrQueryControlChar = errors.New("query must not contain control characters")
)

// ValidateQuery verifies that q is non-empty after trimming, 1..500 runes long,
// and free of ASCII/Unicode control characters.
func ValidateQuery(q string) error {
	trimmed := strings.TrimSpace(q)
	if trimmed == "" {
		return ErrQueryEmpty
	}
	for _, r := range q {
		if unicode.IsControl(r) {
			return ErrQueryControlChar
		}
	}
	if n := utf8.RuneCountInString(trimmed); n < MinQueryRunes {
		return ErrQueryEmpty
	} else if n > MaxQueryRunes {
		return ErrQueryTooLong
	}
	return nil
}

// ValidateReportStructure performs structural checks on a Report independent of snapshot IDs.
// Full citation membership checking against EvidenceSnapshot belongs in the research package.
func ValidateReportStructure(r Report) error {
	if !r.Coverage.Valid() {
		return fmt.Errorf("invalid coverage level: %q", r.Coverage)
	}
	if !r.TrendContext.Status.Valid() {
		return fmt.Errorf("invalid trend_context.status: %q", r.TrendContext.Status)
	}
	if strings.TrimSpace(r.ShortAnswer.Text) == "" {
		return errors.New("short_answer.text must not be empty")
	}
	if strings.TrimSpace(r.Conclusion.Text) == "" {
		return errors.New("conclusion.text must not be empty")
	}
	if r.Findings == nil {
		return errors.New("findings must not be nil")
	}
	if r.Disagreements == nil {
		return errors.New("disagreements must not be nil")
	}
	if r.Limitations == nil {
		return errors.New("limitations must not be nil")
	}
	if r.TrendContext.Status == TrendContextAvailable && len(r.TrendContext.CitationIDs) == 0 {
		return errors.New("trend_context with status \"available\" must cite at least one T source")
	}
	return nil
}
