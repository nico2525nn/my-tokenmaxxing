// Command tokenmaxxing serves the token usage dashboard and keeps its snapshot
// fresh in the background.
//
// The aggregation runs in a goroutine rather than a child process: Go's readers
// finish in about a second, so the extra process no longer buys isolation.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nico2525nn/my-tokenmaxxing/internal/aggregate"
	"github.com/nico2525nn/my-tokenmaxxing/internal/cache"
	"github.com/nico2525nn/my-tokenmaxxing/internal/model"
	"github.com/nico2525nn/my-tokenmaxxing/internal/sources"
)

type store struct {
	mu        sync.RWMutex
	payload   *model.Payload
	servedAt  time.Time
	building  bool
	cacheFile string
}

func main() {
	var (
		port       = flag.String("port", envOr("PORT", "3642"), "listen port")
		host       = flag.String("host", envOr("HOST", "0.0.0.0"), "listen address")
		publicDir  = flag.String("public", "public", "static files directory")
		interval   = flag.Duration("interval", durationOr("REFRESH_INTERVAL_MS", 60*time.Second), "refresh interval")
		maxCacheMB = flag.Int("cache-max-mb", intOr("TOKENMAXXING_CACHE_MAX_MB", 8), "maximum reader cache size in MB")
	)
	flag.Parse()

	// The scan is short-lived and allocation heavy; a tighter GC target keeps the
	// peak resident set down without meaningfully slowing the build.
	// The scan is a short batch job: let the heap run up to a soft limit instead
	// of collecting constantly. That trades a bounded amount of memory for far
	// less GC work, which is why GOGC defaults to off here.
	if raw := os.Getenv("TOKENMAXXING_GOGC"); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil {
			debug.SetGCPercent(value)
		} else {
			log.Printf("ignoring invalid TOKENMAXXING_GOGC=%q: %v", raw, err)
		}
	} else {
		debug.SetGCPercent(-1)
	}
	memLimit := int64(96)
	if raw := os.Getenv("TOKENMAXXING_MEMLIMIT_MB"); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			memLimit = int64(value)
		} else {
			log.Printf("ignoring invalid TOKENMAXXING_MEMLIMIT_MB=%q", raw)
		}
	}
	debug.SetMemoryLimit(memLimit << 20)

	readerCache, err := cache.Path()
	if err != nil {
		log.Fatalf("cache path: %v", err)
	}
	// The reader cache and the rendered snapshot are separate files; sharing one
	// path meant each write clobbered the other.
	cacheFile := filepath.Join(filepath.Dir(readerCache), "dashboard.json")

	s := &store{cacheFile: cacheFile}
	if payload := readCached(cacheFile); payload != nil {
		s.payload = payload
		s.servedAt = time.Now()
		log.Printf("serving cached snapshot from %s", payload.GeneratedAt)
	}

	// Build immediately so the first page view is already warm.
	go s.rebuild(int64(*maxCacheMB) << 20)
	go s.refreshLoop(*interval, int64(*maxCacheMB)<<20)

	mux := http.NewServeMux()
	mux.HandleFunc("/api/dashboard", func(w http.ResponseWriter, r *http.Request) {
		payload, ok := s.snapshot(*interval, int64(*maxCacheMB)<<20)
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "dashboard is still building"})
			return
		}
		writeJSON(w, http.StatusOK, payload)
	})
	mux.HandleFunc("/api/refresh", func(w http.ResponseWriter, r *http.Request) {
		payload, ok := s.rebuild(int64(*maxCacheMB) << 20)
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "refresh failed"})
			return
		}
		writeJSON(w, http.StatusOK, payload)
	})

	// Precompress the files on the critical path so a page load costs one
	// compressed response instead of a full read plus a compression pass.
	assets := &assetCache{}
	for _, name := range []string{"index.html", "style.css", "engine.js", "app.js"} {
		raw, readErr := os.ReadFile(filepath.Join(*publicDir, name))
		if readErr != nil {
			// Not fatal: the file server below still serves it uncompressed,
			// but a missing asset means the page will not render as intended.
			log.Printf("precompress %s: %v", name, readErr)
			continue
		}
		assets.put("/"+name, raw)
	}

	files := http.FileServer(http.Dir(*publicDir))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" {
			path = "/index.html"
		}
		if path == "/favicon.ico" {
			// Browsers ask for this unprompted; answer instead of falling through
			// to the HTML fallback.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if asset, ok := assets.get(path); ok {
			assets.serveAsset(w, r, asset)
			return
		}
		if strings.HasPrefix(path, "/fonts/") {
			// Font files are content-addressed by name and never change.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}
		noStore(files).ServeHTTP(w, r)
	}))

	addr := *host + ":" + *port
	log.Printf("TokenMaxxing Dashboard running at http://localhost:%s", *port)
	if err := http.ListenAndServe(addr, gzipHandler(mux)); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

// publish swaps the served payload.
func (s *store) publish(payload *model.Payload) {
	s.mu.Lock()
	s.payload = payload
	s.servedAt = time.Now()
	s.mu.Unlock()
}

// snapshot serves the in-memory payload, kicking off a refresh when it is stale.
func (s *store) snapshot(interval time.Duration, maxCacheBytes int64) (*model.Payload, bool) {
	s.mu.RLock()
	payload, servedAt := s.payload, s.servedAt
	s.mu.RUnlock()

	if payload == nil {
		return s.rebuild(maxCacheBytes)
	}
	if time.Since(servedAt) >= interval {
		go s.rebuild(maxCacheBytes)
	}
	return payload, true
}

// rebuild produces a fresh payload, reusing the previous one when every input
// is unchanged so a quiet minute costs a stat pass instead of a full read.
func (s *store) rebuild(maxCacheBytes int64) (*model.Payload, bool) {
	s.mu.Lock()
	if s.building {
		payload := s.payload
		s.mu.Unlock()
		return payload, payload != nil
	}
	s.building = true
	previous := s.payload
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.building = false
		s.mu.Unlock()
	}()

	started := time.Now()
	// A single pass over every source, publishing the first snapshot as soon as
	// the uncompressed history is in hand: archives are immutable and roughly
	// double a cold build, so there is no reason to make the page wait for them.
	result, err := sources.ReadAll(maxCacheBytes, sources.Options{
		Zstd:  true,
		Plain: true,
		Partial: func(records []model.Record) {
			pending := aggregate.Build(records)
			// Nothing changed in the uncompressed pass: skip the extra publish and
			// the client re-render it would trigger.
			if previous != nil && pending.Totals == previous.Totals && len(pending.Daily) == len(previous.Daily) {
				return
			}
			pending.Partial = true
			s.publish(&pending)
			log.Printf("early snapshot: %d days, %.2fB tokens in %.1fs", len(pending.Daily),
				float64(pending.Totals.Tokens)/1e9, time.Since(started).Seconds())
		},
	})
	if err != nil {
		log.Printf("read failed: %v", err)
		if previous != nil {
			return previous, true
		}
		return nil, false
	}
	if result.Changed == 0 && previous != nil {
		s.mu.Lock()
		s.servedAt = time.Now()
		s.mu.Unlock()
		log.Printf("no source changes, keeping snapshot")
		return previous, true
	}

	payload := aggregate.Build(result.Records)
	payload.Changed = result.Changed
	writeCached(s.cacheFile, &payload)

	s.publish(&payload)

	log.Printf("%d days, %d model rows, %.2fB tokens in %.1fs (%d changed)",
		len(payload.Daily), len(payload.Models), float64(payload.Totals.Tokens)/1e9,
		time.Since(started).Seconds(), result.Changed)
	return &payload, true
}

func (s *store) refreshLoop(interval time.Duration, maxCacheBytes int64) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for range ticker.C {
		// Rebuild unconditionally: the read pass is a stat sweep plus cached
		// parsing, and it is the only thing that can notice a new session log.
		s.rebuild(maxCacheBytes)
	}
}

func readCached(path string) *model.Payload {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("read cached snapshot %s: %v", path, err)
		}
		return nil
	}
	var payload model.Payload
	if err := json.Unmarshal(raw, &payload); err != nil {
		log.Printf("cached snapshot %s is corrupt, ignoring it: %v", path, err)
		return nil
	}
	if payload.Daily == nil {
		log.Printf("cached snapshot %s has no daily rows, ignoring it", path)
		return nil
	}
	return &payload
}

func writeCached(path string, payload *model.Payload) {
	raw, err := json.Marshal(payload)
	if err != nil {
		log.Printf("marshal cached snapshot: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("create cache dir for %s: %v", path, err)
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		log.Printf("write cached snapshot %s: %v", tmp, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("publish cached snapshot %s: %v", path, err)
	}
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func intOr(key string, fallback int) int {
	if value := os.Getenv(key); value != "" {
		var parsed int
		if _, err := fmt.Sscanf(value, "%d", &parsed); err == nil && parsed > 0 {
			return parsed
		}
		log.Printf("ignoring invalid %s=%q, using %d", key, value, fallback)
	}
	return fallback
}

func durationOr(key string, fallback time.Duration) time.Duration {
	if value := os.Getenv(key); value != "" {
		var ms int
		if _, err := fmt.Sscanf(value, "%d", &ms); err == nil && ms > 0 {
			return time.Duration(ms) * time.Millisecond
		}
		log.Printf("ignoring invalid %s=%q, using %s", key, value, fallback)
	}
	return fallback
}
