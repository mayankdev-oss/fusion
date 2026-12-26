package research

// reportSchema constrains local generation to the report contract and the
// authorized IDs for this request. The independent validator still runs.
func reportSchema(ids []string, trendID *string) map[string]any {
	type schema = map[string]any
	object := func(keys []string, properties schema) schema {
		return schema{"type": "object", "required": keys, "properties": properties, "additionalProperties": false}
	}
	array := func(items schema, max int) schema { return schema{"type": "array", "items": items, "maxItems": max} }
	text := schema{"type": "string"}
	// In a mixed search, reserve trend citations for the trend field.
	var factual []string
	for _, id := range ids {
		if trendID == nil || id != *trendID {
			factual = append(factual, id)
		}
	}
	if len(factual) == 0 {
		factual = ids
	}
	citations := array(schema{"type": "string", "enum": factual}, 3)
	statement := object([]string{"text", "citation_ids"}, schema{"text": text, "citation_ids": citations})
	shortAnswer := object([]string{"text", "citation_ids"}, schema{
		"text": text, "citation_ids": array(schema{"type": "string", "enum": factual}, 1),
	})
	trendCitations := array(text, 0)
	statuses := []string{"insufficient", "not_requested", "failed", "not_relevant"}
	if trendID != nil && *trendID != "" {
		trendCitations = array(schema{"type": "string", "enum": []string{*trendID}}, 1)
		statuses = append(statuses, "available")
	}
	trend := object([]string{"text", "citation_ids", "status"}, schema{
		"text": text, "citation_ids": trendCitations, "status": schema{"type": "string", "enum": statuses},
	})
	return object([]string{"short_answer", "findings", "disagreements", "trend_context", "limitations", "conclusion", "coverage", "insufficient_evidence"}, schema{
		"short_answer": shortAnswer, "findings": array(statement, 3), "disagreements": array(statement, 2),
		"trend_context": trend, "limitations": array(text, 6), "conclusion": statement,
		"coverage":              schema{"type": "string", "enum": []string{"good", "limited", "minimal", "insufficient"}},
		"insufficient_evidence": schema{"type": "boolean"},
	})
}
