package sources

import (
	"path/filepath"
	"testing"
)

func TestLocalDateFallbacks(t *testing.T) {
	if got := localDate(""); got != "" {
		t.Fatalf("localDate(empty) = %q", got)
	}
	// Unparseable stamps still bucket by their leading calendar day.
	if got := localDate("2026-11-18 not-a-time"); got != "2026-11-18" {
		t.Fatalf("localDate(garbage) = %q", got)
	}
	if got := localDate("2026"); got != "" {
		t.Fatalf("localDate(short) = %q", got)
	}
	if got := localDateMillis(0); got != "" {
		t.Fatalf("localDateMillis(0) = %q", got)
	}
	if got := localDateMillis(-5); got != "" {
		t.Fatalf("localDateMillis(-5) = %q", got)
	}
}

func TestAccumulatorMergesAndSkipsEmpty(t *testing.T) {
	acc := newAccumulator()
	acc.add("2026-11-18", "m", 0, 0, 0, 0)
	acc.add("2026-11-18", "m", 10, 5, 3, 2)
	acc.add("2026-11-18", "m", 1, 1, 1, 1)
	// A reported total can exceed the bucket sum (reasoning tokens).
	acc.addTotal("2026-11-18", "n", 10, 5, 0, 0, 99)
	// A missing total falls back to the bucket sum.
	acc.addTotal("2026-11-18", "n", 1, 2, 0, 0, 0)
	tuples := acc.tuples()
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	if tuples[0].Total != 24 || tuples[0].Input != 11 {
		t.Fatalf("merged row = %+v", tuples[0])
	}
	if tuples[1].Total != 102 {
		t.Fatalf("addTotal row = %+v, want total 102", tuples[1])
	}
}

// input_tokens already contains cached_input_tokens; the cached part must land
// in its own bucket, clamped at zero. A usage record before the first
// turn_context belongs to that first model, not "unknown".
func TestParseCodexSubtractsCachedAndAttributesModel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	writeFile(t, path, `{"type":"token_usage_record","timestamp":"2026-11-18T12:00:00Z","usage":{"input_tokens":1000,"cached_input_tokens":800,"output_tokens":50,"cache_write_input_tokens":10}}
{"type":"turn_context","model":"gpt-6-luna"}
{"type":"token_usage_record","timestamp":"2026-11-18T13:00:00Z","usage":{"input_tokens":10,"cached_input_tokens":40,"output_tokens":5}}
{"type":"turn_context","model":"gpt-6-sol"}
{"type":"token_usage_record","timestamp":"2026-11-18T14:00:00Z","usage":{"input_tokens":100,"output_tokens":20}}
`)
	tuples, err := parseCodex(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	luna, sol := tuples[0], tuples[1]
	if luna.Model != "gpt-6-luna" || luna.Input != 200 || luna.CacheRead != 840 || luna.Output != 55 || luna.CacheCreation != 10 || luna.Total != 1105 {
		t.Fatalf("luna row = %+v", luna)
	}
	if sol.Model != "gpt-6-sol" || sol.Total != 120 {
		t.Fatalf("sol row = %+v", sol)
	}
	if luna.Date != localDate("2026-11-18T12:00:00Z") {
		t.Fatalf("date = %q", luna.Date)
	}
}

func TestParseCodexMissingFileErrors(t *testing.T) {
	if _, err := parseCodex(filepath.Join(t.TempDir(), "absent.jsonl")); err == nil {
		t.Fatal("parseCodex on a missing file returned no error")
	}
}

// OMP/pi session logs: model_change sets the model, per-message models win,
// non-assistant usage is ignored, and a reported totalTokens is kept as-is.
func TestParseSessionLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeFile(t, path, `{"type":"model_change","modelId":"claude-opus-5-6"}
{"type":"message","timestamp":"2026-11-18T12:00:00Z","message":{"role":"assistant","usage":{"input":100,"output":20,"cacheRead":30,"cacheWrite":5,"totalTokens":200}}}
{"type":"message","timestamp":"2026-11-18T12:01:00Z","message":{"role":"user","usage":{"input":9999,"output":9999,"totalTokens":19998}}}
{"type":"message","timestamp":"2026-11-18T12:02:00Z","message":{"role":"assistant","model":"openai/gpt-6-sol","usage":{"input":10,"output":1}}}
`)
	tuples, err := parseSessionLogs(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	opus, sol := tuples[0], tuples[1]
	if opus.Model != "claude-opus-5-6" || opus.Input != 100 || opus.Output != 20 || opus.CacheRead != 30 || opus.CacheCreation != 5 || opus.Total != 200 {
		t.Fatalf("opus row = %+v", opus)
	}
	if sol.Model != "gpt-6-sol" || sol.Total != 11 {
		t.Fatalf("sol row = %+v", sol)
	}
}

func TestFormatAndSignatureID(t *testing.T) {
	if got := formatInt(0); got != "0" {
		t.Fatalf("formatInt(0) = %q", got)
	}
	if got := formatInt(123456789); got != "123456789" {
		t.Fatalf("formatInt = %q", got)
	}
	if got := signatureID("12345"); got != 12345 {
		t.Fatalf("signatureID = %d", got)
	}
	if !isCodexLog("rollout.jsonl") || !isCodexLog("rollout.jsonl.zst") || isCodexLog("notes.txt") {
		t.Fatal("isCodexLog misclassified a path")
	}
}
