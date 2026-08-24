package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDebugAllowList(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	t.Log(rec.Body.String()[:2000])
}
