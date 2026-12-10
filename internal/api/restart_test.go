package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/jodacame/fluxtorrent/internal/config"
)

func TestRestartRefusedWithoutAuth(t *testing.T) {
	h := newAccessHarness(t, "", "")
	called := 0
	h.s.EnableRestart(func() { called++ })
	// No auth configured: a cross-site POST must not be able to restart it.
	expectStatus(t, "open install", h.do("POST", "/api/restart", ""), http.StatusForbidden)
	if called != 0 {
		t.Fatal("restart ran on an install without auth")
	}
}

func TestRestartNeedsAdminAndRuns(t *testing.T) {
	h := newAccessHarness(t, "", "admintok")
	called := 0
	h.s.EnableRestart(func() { called++ })

	expectStatus(t, "no credential", h.do("POST", "/api/restart", ""), http.StatusUnauthorized)
	expectStatus(t, "admin", h.do("POST", "/api/restart", "", bearer("admintok")), http.StatusAccepted)
	if called != 1 {
		t.Fatalf("restart called %d times, want 1", called)
	}
}

func TestRestartUnavailableWithoutReExec(t *testing.T) {
	h := newAccessHarness(t, "", "admintok")
	expectStatus(t, "not enabled", h.do("POST", "/api/restart", "", bearer("admintok")), http.StatusNotImplemented)
}

func TestRestartPendingListsChangedClientSettings(t *testing.T) {
	boot := config.Defaults().Net
	if got := restartPending(boot, boot); len(got) != 0 {
		t.Fatalf("nothing changed, got %v", got)
	}
	now := boot
	now.BTPort, now.DHT = 51413, !boot.DHT
	now.DownKbps = 500 // hot-applied: never pending
	want := []string{"net.btPort", "net.dht"}
	if got := restartPending(boot, now); !reflect.DeepEqual(got, want) {
		t.Fatalf("pending = %v, want %v", got, want)
	}
}

func TestGetRestartReportsAvailability(t *testing.T) {
	h := newAccessHarness(t, "", "admintok")
	var body struct {
		Available bool     `json:"available"`
		Pending   []string `json:"pending"`
	}
	w := h.do("GET", "/api/restart", "", bearer("admintok"))
	expectStatus(t, "get", w, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Available || body.Pending == nil {
		t.Errorf("without re-exec it must not be available, and pending must be a list: %+v", body)
	}
	h.s.EnableRestart(func() {})
	w = h.do("GET", "/api/restart", "", bearer("admintok"))
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if !body.Available {
		t.Error("with auth and re-exec it must be available")
	}
}
