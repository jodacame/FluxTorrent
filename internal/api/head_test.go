package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// HEAD describes a file from its metadata alone: with nobody sharing the data
// it answers at once with the headers GET would send, instead of waiting for
// the first byte (up to the source timeout) and failing.
func TestHeadAnswersFromMetadataWithoutPeers(t *testing.T) {
	s := newEngineServer(t)
	res, err := s.eng.Add(context.Background(), serveTestTorrent(t))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stream/{hash}/{index}", s.stream)

	head := func(rng string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodHead, "/stream/"+res.Hash+"/0", nil)
		if rng != "" {
			r.Header.Set("Range", rng)
		}
		w := httptest.NewRecorder()
		start := time.Now()
		mux.ServeHTTP(w, r)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("HEAD took %v: it must not wait for data", d)
		}
		return w
	}

	w := head("")
	if w.Code != http.StatusOK || w.Header().Get("Content-Length") != "524288" ||
		w.Header().Get("Content-Type") != "video/x-matroska" || w.Header().Get("ETag") == "" ||
		w.Header().Get("Accept-Ranges") != "bytes" || w.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %v body=%d", w.Code, w.Header(), w.Body.Len())
	}
	w = head("bytes=100-199")
	if w.Code != http.StatusPartialContent || w.Header().Get("Content-Range") != "bytes 100-199/524288" ||
		w.Header().Get("Content-Length") != "100" {
		t.Fatalf("HEAD range: %d %v", w.Code, w.Header())
	}
	if info, ok := s.eng.Get(res.Hash); ok && len(info.Clients) != 0 {
		t.Errorf("a HEAD probe must not register a player: %+v", info.Clients)
	}
}
