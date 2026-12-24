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
	rec := e.do(http.MethodPost, "/api/keys", []byte(`{"name":"k","privileges":["files.view"],"expires_in_days":1}`), nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create key: %d %s", rec.Code, rec.Body)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/version", nil)
	req.Header.Set("Authorization", "Bearer "+decode[map[string]any](t, rec)["key"].(string))
	rec = httptest.NewRecorder()
	if e.handler.ServeHTTP(rec, req); rec.Code != http.StatusOK {
		t.Errorf("API key: %d %s", rec.Code, rec.Body)
	}
	for path, want := range map[string]int{"/api/version": http.StatusUnauthorized, "/api/health": http.StatusOK} {
		rec := httptest.NewRecorder()
		e.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want || strings.Contains(rec.Body.String(), "1.2.3") {
			t.Errorf("signed out, %s: %d %s", path, rec.Code, rec.Body)
		}
	}
}
