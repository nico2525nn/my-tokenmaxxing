package sources

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestNormalizeModel(t *testing.T) {
	cases := map[string]string{
		"":                          "unknown",
		"  gpt-6-sol  ":             "gpt-6-sol",
		"[anthropic] claude-opus":   "claude-opus",
		"anthropic/claude-opus-5-6": "claude-opus-5-6",
		"openrouter/gpt-6-sol":      "gpt-6-sol",
		"deepseek/v4/flash":         "deepseek-v4-flash",
		"deepseek-v4-flash":         "deepseek-v4-flash",
	}
	for in, want := range cases {
		if got := normalizeModel(in); got != want {
			t.Fatalf("normalizeModel(%q) = %q, want %q", in, got, want)
		}
	}
}

func buildZCodeDatabase(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, ".zcode", "cli", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := []string{
		`CREATE TABLE model_usage (started_at INTEGER, model_id TEXT, input_tokens INTEGER, output_tokens INTEGER, cache_read_input_tokens INTEGER, cache_creation_input_tokens INTEGER, computed_total_tokens INTEGER)`,
		// 2026-11-18T12:00:00Z in milliseconds; both rows land on one local day.
		`INSERT INTO model_usage VALUES (1763467200000, 'glm-5', 100, 20, 30, 5, 155)`,
		`INSERT INTO model_usage VALUES (1763470800000, 'glm-5', 10, 1, 2, 0, 13)`,
		`INSERT INTO model_usage VALUES (1763467200000, NULL, 7, 3, 0, 0, 10)`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadZCodeMergesRows(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	buildZCodeDatabase(t, home)

	tuples := ReadZCode()
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	byModel := map[string]int64{}
	for _, tuple := range tuples {
		byModel[tuple.Model] = tuple.Total
	}
	if byModel["glm-5"] != 168 || byModel["unknown"] != 10 {
		t.Fatalf("totals by model = %v", byModel)
	}
}

func TestReadZCodeMissingOrBrokenDatabase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if tuples := ReadZCode(); tuples != nil {
		t.Fatalf("missing db: tuples = %+v, want nil", tuples)
	}
	// A file that exists but has no model_usage table is schema drift; it
	// must return nothing (and log) rather than panic or invent rows.
	path := filepath.Join(home, ".zcode", "cli", "db", "db.sqlite")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tuples := ReadZCode(); tuples != nil {
		t.Fatalf("broken db: tuples = %+v, want nil", tuples)
	}
}
