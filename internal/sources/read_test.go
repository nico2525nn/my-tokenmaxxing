package sources

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/nico2525nn/my-tokenmaxxing/internal/cache"
	"github.com/nico2525nn/my-tokenmaxxing/internal/model"
)

// One unreadable plain file must not block the early snapshot: the partial
// callback fires once every plain file has been attempted, failed or not.
func TestParseJobsFiresPartialDespiteFailure(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.jsonl")
	bad := filepath.Join(dir, "bad.jsonl")
	writeFile(t, good, "{}\n")
	writeFile(t, bad, "{}\n")

	jobs := []job{
		{path: good, source: "codex", size: 3, parse: func(string) ([]cache.Tuple, error) {
			return []cache.Tuple{{Date: "2026-11-18", Model: "m", Input: 10, Total: 10}}, nil
		}},
		{path: bad, source: "codex", size: 3, parse: func(string) ([]cache.Tuple, error) {
			return nil, errors.New("unreadable")
		}},
	}
	fileCache := &cache.File{Files: map[string]*cache.Entry{}, Aggs: map[string][]cache.Tuple{}}
	result := Result{Produced: map[string]int{}}
	var mu sync.Mutex
	collect := func(source string, tuples []cache.Tuple) {
		mu.Lock()
		defer mu.Unlock()
		for _, tuple := range tuples {
			result.Records = append(result.Records, model.Record{Date: tuple.Date, Source: source, Model: tuple.Model, Total: tuple.Total})
		}
	}
	plainRemaining := 2
	fired := 0
	var snapshot []model.Record
	changed := parseJobs(jobs, map[string]*pendingFile{}, fileCache, collect, func(records []model.Record) {
		fired++
		snapshot = records
	}, &plainRemaining, &mu, &result)

	if fired != 1 {
		t.Fatalf("partial callback fired %d times, want 1", fired)
	}
	if len(snapshot) != 1 || snapshot[0].Total != 10 {
		t.Fatalf("snapshot = %+v, want the one good record", snapshot)
	}
	if changed != 1 {
		t.Fatalf("changed = %d, want 1 (only the good file)", changed)
	}
	if plainRemaining != 0 {
		t.Fatalf("plainRemaining = %d, want 0", plainRemaining)
	}
}
