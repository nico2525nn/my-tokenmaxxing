package sources

import (
	"path/filepath"
	"testing"
)

// OpenGrok: per-turn modelUsage rows win, a turn without them falls back to
// the session model, cached reads are subtracted from input, and reasoning
// folds into output.
func TestReadOpenGrok(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENGROK_HOME", home)
	writeFile(t, filepath.Join(home, "sessions", "s1", "usage.json"), `{
		"updatedAt": "2026-11-18T12:00:00Z",
		"session": {"primaryModelId": "grok-5"},
		"turns": [
			{"endedAt": "2026-11-18T12:00:00Z", "modelUsage": {
				"xai/grok-5": {"inputTokens": 1000, "cachedReadTokens": 800, "outputTokens": 50, "reasoningTokens": 20, "cacheCreationTokens": 10}
			}},
			{"endedAt": "2026-11-18T13:00:00Z", "inputTokens": 10, "cachedReadTokens": 40, "outputTokens": 5}
		]
	}`)
	// A corrupt sibling must not take the good session down with it.
	writeFile(t, filepath.Join(home, "sessions", "s2", "usage.json"), `{not json`)

	tuples := ReadOpenGrok()
	if len(tuples) != 1 {
		t.Fatalf("tuples = %+v, want 1 merged row", tuples)
	}
	row := tuples[0]
	if row.Model != "grok-5" || row.Input != 200 || row.CacheRead != 840 || row.Output != 75 || row.CacheCreation != 10 {
		t.Fatalf("row = %+v", row)
	}
}

func TestReadOpenGrokMissingDir(t *testing.T) {
	t.Setenv("OPENGROK_HOME", t.TempDir())
	if tuples := ReadOpenGrok(); tuples != nil {
		t.Fatalf("tuples = %+v, want nil", tuples)
	}
}

// DSH: session totals bucket on the last prompt; a projection without a
// modelSelection row and without a log falls back to "unknown" rather than
// dropping the tokens.
func TestReadDsh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DSH_HOME", home)
	dir := filepath.Join(home, "storages", "session_projcache", "sessions")
	writeFile(t, filepath.Join(dir, "session-a.json"), `{"record":{
		"identity": {"id": "a", "createdAt": 1763467200000},
		"rows": {
			"tokenUsage": {"val": {"totals": {"uncachedInputTokens": 100, "outputTokens": 20, "cacheReadTokens": 30, "cacheWriteTokens": 5}}},
			"sessionListMetadata": {"val": {"lastPromptAt": 1763467200000}},
			"modelSelection": {"val": {"lastUsed": {"model": "deepseek/v4/flash"}}}
		}}}`)
	writeFile(t, filepath.Join(dir, "session-b.json"), `{"record":{
		"identity": {"id": "b", "createdAt": 1763467200000},
		"rows": {
			"tokenUsage": {"val": {"totals": {"uncachedInputTokens": 10, "outputTokens": 1, "cacheReadTokens": 0, "cacheWriteTokens": 0}}}
		}}}`)
	writeFile(t, filepath.Join(dir, "session-corrupt.json"), `{not json`)

	tuples := ReadDsh()
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	byModel := map[string]int64{}
	for _, tuple := range tuples {
		byModel[tuple.Model] = tuple.Total
		if tuple.Date != localDateMillis(1763467200000) {
			t.Fatalf("date = %q", tuple.Date)
		}
	}
	if byModel["deepseek-v4-flash"] != 155 || byModel["unknown"] != 11 {
		t.Fatalf("totals by model = %v", byModel)
	}
}

// Reasonix: event streams and single-document telemetry both count, and
// cacheMissTokens never becomes a cache-creation bucket.
func TestReadReasonix(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sessions := filepath.Join(home, ".reasonix", "sessions")
	writeFile(t, filepath.Join(sessions, "a.events.jsonl"),
		`{"ts":"2026-11-18T12:00:00Z","model":"deepseek-v4-flash","usage":{"promptTokens":100,"completionTokens":20,"cacheHitTokens":30,"cacheMissTokens":70}}`+"\n"+
			`{"ts":"2026-11-18T12:01:00Z","message":{"model":"deepseek-v4-flash","usage":{"input":10,"output":1,"cacheRead":2}}}`+"\n")
	writeFile(t, filepath.Join(sessions, "session-20261118-deepseek-v4-flash.jsonl.telemetry.json"),
		`{"usage":{"promptTokens":1000,"completionTokens":50,"cacheHitTokens":800}}`)

	tuples := ReadReasonix()
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	byModel := map[string]int64{}
	for _, tuple := range tuples {
		byModel[tuple.Model] = tuple.Total
		if tuple.CacheCreation != 0 {
			t.Fatalf("cache creation must stay zero: %+v", tuple)
		}
	}
	// Events keep the full model name; the telemetry filename loses its
	// vendor tag, which is the existing normalization.
	if byModel["deepseek-v4-flash"] != 163 || byModel["v4-flash"] != 1850 {
		t.Fatalf("totals by model = %v", byModel)
	}
}

func TestFirstNonZero(t *testing.T) {
	if got := firstNonZero(0, 0, 7, 9); got != 7 {
		t.Fatalf("firstNonZero = %d", got)
	}
	if got := firstNonZero(); got != 0 {
		t.Fatalf("firstNonZero() = %d", got)
	}
}
