package sources

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func buildOpenCodeDatabase(t *testing.T, home string) {
	t.Helper()
	path := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	statements := []string{
		`CREATE TABLE session_message (data TEXT)`,
		// 2026-11-18T12:00:00Z in milliseconds.
		`INSERT INTO session_message VALUES ('{"time":{"created":1763467200000},"model":{"id":"gpt-6-sol"},"tokens":{"input":100,"output":20,"reasoning":7,"cache":{"read":30,"write":5}}}')`,
		`INSERT INTO session_message VALUES ('{"time":{"created":1763470800000},"model":{"id":"gpt-6-sol"},"tokens":{"input":10,"output":1,"reasoning":0,"cache":{"read":2,"write":0}}}')`,
		// No tokens object: not a usage row.
		`INSERT INTO session_message VALUES ('{"time":{"created":1763467200000},"model":{"id":"gpt-6-sol"}}')`,
		// No model id: buckets under "unknown" instead of vanishing.
		`INSERT INTO session_message VALUES ('{"time":{"created":1763467200000},"tokens":{"input":7,"output":3}}')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
}

// Reasoning folds into output to match the dashboard token contract.
func TestReadOpenCode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	buildOpenCodeDatabase(t, home)

	if _, present := OpenCodeSignature(); !present {
		t.Fatal("OpenCodeSignature reports the database missing")
	}
	tuples, ok := ReadOpenCode()
	if !ok {
		t.Fatal("ReadOpenCode reported failure")
	}
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	byModel := map[string]int64{}
	for _, tuple := range tuples {
		byModel[tuple.Model] = tuple.Total
		if tuple.Model == "gpt-6-sol" && tuple.Output != 28 {
			t.Fatalf("reasoning not folded into output: %+v", tuple)
		}
	}
	if byModel["gpt-6-sol"] != 175 || byModel["unknown"] != 10 {
		t.Fatalf("totals by model = %v", byModel)
	}
}

func TestReadOpenCodeMissingDatabase(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, present := OpenCodeSignature(); present {
		t.Fatal("OpenCodeSignature reports a database that does not exist")
	}
	if tuples, ok := ReadOpenCode(); ok || tuples != nil {
		t.Fatalf("tuples = %+v ok = %v, want nil/false", tuples, ok)
	}
}
