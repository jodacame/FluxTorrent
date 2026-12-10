package api

import (
	"net/http"
	"testing"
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
