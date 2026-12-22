package sources

import (
	"path/filepath"
	"testing"
)

// Chunks arrive out of order; attribution follows the closest preceding
// turn_context by offset, and records before the first mark take that model.
func TestMergeCodexChunks(t *testing.T) {
	parts := []codexPart{
		{
			usages: []codexUsage{
				{offset: 30, date: "2026-11-18", input: 100, output: 10},
				{offset: 40, date: "", input: 500, output: 500},
			},
			marks: []codexModelMark{{offset: 25, model: "gpt-6-sol"}},
		},
		{
			usages: []codexUsage{
				{offset: 5, date: "2026-11-18", input: 1000, cached: 800, output: 50},
				{offset: 15, date: "2026-11-18", input: 10, cached: 40, output: 5},
			},
			marks: []codexModelMark{{offset: 10, model: "gpt-6-luna"}},
		},
	}
	tuples := mergeCodexChunks(parts)
	if len(tuples) != 2 {
		t.Fatalf("tuples = %+v, want 2 rows", tuples)
	}
	// Offset 5 precedes every mark, so it takes the first mark (luna).
	luna, sol := tuples[0], tuples[1]
	if luna.Model != "gpt-6-luna" || luna.Input != 200 || luna.CacheRead != 840 || luna.Output != 55 {
		t.Fatalf("luna row = %+v", luna)
	}
	if sol.Model != "gpt-6-sol" || sol.Total != 110 {
		t.Fatalf("sol row = %+v", sol)
	}
}

func TestChunkRangesCoverTheFile(t *testing.T) {
	for _, size := range []int64{1, 10, chunkBytes, chunkBytes*3 + 1} {
		ranges := chunkRanges(size)
		if len(ranges) == 0 {
			t.Fatalf("chunkRanges(%d) is empty", size)
		}
		var covered int64
		for i, span := range ranges {
			if span[0] != covered {
				t.Fatalf("chunkRanges(%d)[%d] starts at %d, want %d", size, i, span[0], covered)
			}
			if span[1] <= span[0] {
				t.Fatalf("chunkRanges(%d)[%d] is empty: %v", size, i, span)
			}
			covered = span[1]
		}
		if covered != size {
			t.Fatalf("chunkRanges(%d) covers %d bytes", size, covered)
		}
	}
}

func TestCodexChunkReadsRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	body := `{"type":"turn_context","model":"gpt-6-luna"}
{"type":"token_usage_record","timestamp":"2026-11-18T12:00:00Z","usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":5}}
`
	writeFile(t, path, body)
	usages, marks, err := codexChunk(path, 0, int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	if len(usages) != 1 || usages[0].input != 100 || usages[0].cached != 40 {
		t.Fatalf("usages = %+v", usages)
	}
	if len(marks) != 1 || marks[0].model != "gpt-6-luna" {
		t.Fatalf("marks = %+v", marks)
	}
	if _, _, err := codexChunk(filepath.Join(t.TempDir(), "absent.jsonl"), 0, 10); err == nil {
		t.Fatal("codexChunk on a missing file returned no error")
	}
}
