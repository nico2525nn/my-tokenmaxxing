package sources

import (
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/nico2525nn/my-tokenmaxxing/internal/cache"
)

// ZCode keeps aggregated per-model usage in SQLite.

func homeDir() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return dir
}

// providerPrefix matches the vendor paths sources use in front of a model id.
var providerPrefix = regexp.MustCompile(`^(openrouter|opencode-zen|opencode|anthropic|google|openai|deepseek|moonshotai|xiaomi|tencent|nemotron|minimax|gemma|nvidia|xai)/+`)

// routerPrefix names aggregators that are never part of a model family name.
var routerPrefix = regexp.MustCompile(`^(openrouter|opencode-zen|opencode)/+`)

// normalizeModel collapses provider/path prefixes so one model stays one row.
func normalizeModel(model string) string {
	if model == "" {
		return "unknown"
	}
	clean := strings.TrimSpace(model)
	// Strip a leading "[provider] " tag.
	if strings.HasPrefix(clean, "[") {
		if end := strings.Index(clean, "]"); end != -1 {
			clean = strings.TrimSpace(clean[end+1:])
		}
	}
	// "deepseek/v4/flash" (path-like, no dashes) becomes "deepseek-v4-flash"
	// so it merges with the dash form other sources report. This runs before
	// the provider strip, which would otherwise eat the family name and
	// leave "v4-flash" as a separate row. Router prefixes are not family
	// names, so they still come off first.
	if strings.Contains(clean, "/") && !strings.Contains(clean, "-") {
		clean = routerPrefix.ReplaceAllString(clean, "")
		parts := strings.Split(clean, "/")
		kept := parts[:0]
		for _, part := range parts {
			if part != "" {
				kept = append(kept, part)
			}
		}
		clean = strings.Join(kept, "-")
	}
	clean = providerPrefix.ReplaceAllString(clean, "")
	return clean
}

const zCodeQuery = `
  SELECT date(started_at/1000,'unixepoch','localtime') AS day, model_id,
         SUM(input_tokens) AS input, SUM(output_tokens) AS output,
         SUM(cache_read_input_tokens) AS cache_read,
         SUM(cache_creation_input_tokens) AS cache_creation,
         SUM(computed_total_tokens) AS total
  FROM model_usage
  GROUP BY day, model_id
  ORDER BY day`

// ReadZCode reads ZCode's aggregated model_usage table.
func ReadZCode() []cache.Tuple {
	path := filepath.Join(homeDir(), ".zcode", "cli", "db", "db.sqlite")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		log.Printf("open zcode db %s: %v", path, err)
		return nil
	}
	defer db.Close()

	rows, err := db.Query(zCodeQuery)
	if err != nil {
		// The file exists but the query failed: schema drift or corruption,
		// not "ZCode is not installed". Say so instead of dropping the source.
		log.Printf("query zcode db %s: %v", path, err)
		return nil
	}
	defer rows.Close()

	acc := newAccumulator()
	for rows.Next() {
		var (
			day, model                            sql.NullString
			input, output, cacheRead, cacheCreate sql.NullInt64
			total                                 sql.NullInt64
		)
		if err := rows.Scan(&day, &model, &input, &output, &cacheRead, &cacheCreate, &total); err != nil {
			log.Printf("scan zcode row: %v", err)
			continue
		}
		name := model.String
		if name == "" {
			name = "unknown"
		}
		acc.add(day.String, normalizeModel(name), input.Int64, output.Int64, cacheRead.Int64, cacheCreate.Int64)
	}
	if err := rows.Err(); err != nil {
		log.Printf("read zcode rows: %v", err)
	}
	return acc.tuples()
}
