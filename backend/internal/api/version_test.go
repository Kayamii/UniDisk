package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVersionIsForSignedInUsersOnly(t *testing.T) {
	e := newTestEnv(t)
	if rec := e.do(http.MethodGet, "/api/version", nil, nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "1.2.3-test") {
		t.Errorf("signed in: %d %s", rec.Code, rec.Body)
	}
	for path, want := range map[string]int{"/api/version": http.StatusUnauthorized, "/api/health": http.StatusOK} {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want || strings.Contains(rec.Body.String(), "1.2.3") {
			t.Errorf("signed out, %s: %d %s", path, rec.Code, rec.Body)
		}
	}
}
