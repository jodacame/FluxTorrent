package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jodacame/fluxtorrent/internal/engine"
)

// resolveTimeout caps how long a stream request may wait for its torrent to be
// added or woken: 90 s for GET (the player is about to play), the source
// timeout for HEAD (a probe needs an answer, not a long wait).
func (s *Server) resolveTimeout(r *http.Request) time.Duration {
	if r.Method == http.MethodHead {
		return headWait(s.store.Get())
	}
	return 90 * time.Second
}

// ensureActive makes a bare infohash streamable, the same way for every compat
// layer (TorrServer /stream and /play, Stremio), and returns it lowercased:
//
//  1. already active → nothing to do;
//  2. known from a persisted record → wake it from the stored link (Ensure), so
//     trackers, rules and seeding obligations are kept;
//  3. unknown, or the stored link no longer works (an expired .torrent URL) →
//     add it by the bare hash over DHT. The engine never lets a bare hash
//     overwrite a stored link, so a later wake still has it.
func (s *Server) ensureActive(ctx context.Context, hash string) (string, error) {
	hash = strings.ToLower(hash)
	if _, ok := s.eng.Get(hash); ok {
		return hash, nil
	}
	_, err := s.eng.Ensure(ctx, hash)
	if err == nil {
		return hash, nil
	}
	if ctx.Err() != nil {
		return "", err // out of time: a second attempt cannot succeed
	}
	var rej *engine.ErrRejected
	if errors.As(err, &rej) {
		return "", err // a rule refused it: adding by hash must not sidestep that
	}
	res, err := s.eng.Add(ctx, hash)
	if err != nil {
		return "", err
	}
	return res.Hash, nil
}
