// Command fluxtorrent is the single-binary torrent→HTTP streaming bridge
// (SPEC §10 entrypoint, wiring, graceful shutdown).
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	fluxtorrent "github.com/jodacame/fluxtorrent"
	"github.com/jodacame/fluxtorrent/internal/api"
	"github.com/jodacame/fluxtorrent/internal/config"
	"github.com/jodacame/fluxtorrent/internal/engine"
)

func main() {
	configDir := getenv("FT_CONFIG_DIR", "/config")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		log.Fatalf("config dir: %v", err)
	}

	store, err := config.Open(filepath.Join(configDir, "fluxtorrent.db"))
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	// Bound the heap before the engine allocates anything: the RAM cache is the
	// dominant consumer and must not grow into a container OOM kill (memlimit.go).
	applyMemoryLimit(store.Get())

	eng, err := engine.New(store)
	if err != nil {
		log.Fatalf("engine: %v", err)
	}

	srv := api.New(eng, store, fluxtorrent.DistFS())
	restart := make(chan struct{}, 1)
	srv.EnableRestart(func() {
		select {
		case restart <- struct{}{}:
		default: // one already pending
		}
	})

	// Resume keepSeed torrents so sharing survives restarts (SPEC §6.4).
	go eng.ResumeKeepSeed(context.Background())

	cfg := store.Get()
	addr := net.JoinHostPort(cfg.Net.ListenHost, strconv.Itoa(cfg.Net.ListenPort))
	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("FluxTorrent %s listening on http://%s (cache=%s)", api.Version, addr, cfg.Cache.Mode)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	}()

	// Graceful shutdown (SPEC §9): SIGTERM drops torrents cleanly, flushes bbolt.
	// A restart from the UI runs the same shutdown, then replaces the process.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	restarting := false
	select {
	case <-stop:
		fmt.Println()
		log.Println("shutting down…")
	case <-restart:
		restarting = true
		log.Println("restarting…")
	}

	shutdown(httpSrv, eng, store)
	if restarting {
		if err := reExec(); err != nil {
			log.Fatalf("restart: %v", err) // exit non-zero: a supervisor restarts us
		}
	}
	log.Println("bye")
}

// shutdown releases everything a new process would need: open streams get a
// short drain, then the listener, the BitTorrent client (and its port) and the
// bbolt file lock are closed.
func shutdown(httpSrv *http.Server, eng *engine.Engine, store *config.Store) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		_ = httpSrv.Close() // long-lived streams: cut them so the port is free
	}
	eng.Close()
	if err := store.Close(); err != nil {
		log.Printf("close store: %v", err)
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
