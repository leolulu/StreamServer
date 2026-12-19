package main

import (
	"net/http"
	"sync"
	"time"
)

// Count successful media response writes, including byte ranges, cached
// responses and multiple viewers. No lock is held while writing to a socket.
type transferStats struct {
	mu      sync.Mutex
	bytes   int64
	buckets [6]struct{ second, bytes int64 }
}

func (s *transferStats) add(now time.Time, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := now.Unix()
	b := &s.buckets[t%6]
	if b.second != t {
		b.second, b.bytes = t, 0
	}
	b.bytes += int64(n)
	s.bytes += int64(n)
}

func (s *transferStats) snapshot(now time.Time) (total, bps int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var bytes int64
	for _, b := range s.buckets {
		// Five completed seconds to keep partial buckets from skewing the rate.
		if age := now.Unix() - b.second; age >= 1 && age <= 5 {
			bytes += b.bytes
		}
	}
	return s.bytes, bytes * 8 / 5
}

type mediaWriter struct {
	http.ResponseWriter
	stats  *transferStats
	status int
}

func (w *mediaWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *mediaWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if n > 0 && (w.status == 0 || w.status == http.StatusOK || w.status == http.StatusPartialContent) {
		w.stats.add(time.Now(), n)
	}
	return n, err
}
