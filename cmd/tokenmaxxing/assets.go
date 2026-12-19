package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Compression matters most for remote clients: the page is ~75KB of inline
// HTML/CSS/JS and the dashboard payload another ~35KB, both highly repetitive.
// Gzipped they land around 20KB, which is the difference between a second and a
// few hundred milliseconds on a phone over a tailnet.
//
// Static assets are compressed once at startup; the API response is compressed
// per request with a pooled writer.

const compressMinBytes = 512

var gzipPool = sync.Pool{New: func() any {
	writer, _ := gzip.NewWriterLevel(io.Discard, gzip.BestCompression)
	return writer
}}

type compressedAsset struct {
	path  string
	gzip  []byte
	plain []byte
}

// assetCache precompresses the files served on the critical path.
type assetCache struct {
	mu     sync.RWMutex
	byPath map[string]*compressedAsset
}

func (a *assetCache) put(path string, plain []byte) {
	var buffer bytes.Buffer
	writer := gzipPool.Get().(*gzip.Writer)
	writer.Reset(&buffer)
	_, _ = writer.Write(plain)
	_ = writer.Close()
	gzipPool.Put(writer)

	a.mu.Lock()
	if a.byPath == nil {
		a.byPath = map[string]*compressedAsset{}
	}
	a.byPath[path] = &compressedAsset{path: path, gzip: buffer.Bytes(), plain: plain}
	a.mu.Unlock()
}

func (a *assetCache) get(path string) (*compressedAsset, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	asset, ok := a.byPath[path]
	return asset, ok
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		if strings.EqualFold(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]), "gzip") {
			return true
		}
	}
	return false
}

// serveAsset writes a precompressed file with a strong ETag so repeat visits and
// the 60s refresh loop cost nothing.
func (a *assetCache) serveAsset(w http.ResponseWriter, r *http.Request, asset *compressedAsset) {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("ETag", `"`+etagFor(asset.plain)+`"`)

	if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, etagFor(asset.plain)) {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	body := asset.plain
	if acceptsGzip(r) {
		body = asset.gzip
		w.Header().Set("Content-Encoding", "gzip")
	}
	w.Header().Set("Content-Type", contentTypeFor(asset.path))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	_, _ = w.Write(body)
}

// gzipHandler compresses dynamic responses (the dashboard payload).
func gzipHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !acceptsGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		buffered := &bufferedResponse{header: http.Header{}, status: http.StatusOK}
		next.ServeHTTP(buffered, r)

		body := buffered.body.Bytes()
		// Static assets arrive already compressed and carry their own
		// Content-Encoding; compressing again would hand the client gzip-of-gzip.
		if buffered.header.Get("Content-Encoding") != "" {
			for key, values := range buffered.header {
				for _, value := range values {
					w.Header().Add(key, value)
				}
			}
			w.WriteHeader(buffered.status)
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Vary", "Accept-Encoding")
		for key, values := range buffered.header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		if len(body) < compressMinBytes {
			w.WriteHeader(buffered.status)
			_, _ = w.Write(body)
			return
		}

		var compressed bytes.Buffer
		writer := gzipPool.Get().(*gzip.Writer)
		writer.Reset(&compressed)
		_, _ = writer.Write(body)
		_ = writer.Close()
		gzipPool.Put(writer)

		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Length", strconv.Itoa(compressed.Len()))
		w.WriteHeader(buffered.status)
		_, _ = w.Write(compressed.Bytes())
	})
}

// bufferedResponse lets a handler produce a body before we decide to compress it.
type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(status int) { b.status = status }

func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

func contentTypeFor(path string) string {
	switch filepath.Ext(path) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".webp":
		return "image/webp"
	case ".woff2":
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}

// etagFor derives a short stable tag from content, so edits bust the cache but
// repeat loads revalidate cheaply.
func etagFor(body []byte) string {
	hash := fnv1a(body)
	return strconv.FormatUint(hash, 36) + "-" + strconv.Itoa(len(body))
}

func fnv1a(data []byte) uint64 {
	const (
		offset = 14695981039346656037
		prime  = 1099511628211
	)
	hash := uint64(offset)
	for _, b := range data {
		hash ^= uint64(b)
		hash *= prime
	}
	return hash
}
