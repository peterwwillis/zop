package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDebugUnmarshal(t *testing.T) {
	srv := newTestServer(t)
	cookie := login(t, srv)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/config/full", nil)
	req.AddCookie(cookie)
	srv.ServeHTTP(rec, req)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		ToolPolicy struct {
			AllowList []map[string]interface{} `json:"allow_list"`
		} `json:"tool_policy"`
	}
	if err := json.Unmarshal(raw["tool_policy"], &parsed); err != nil {
		t.Fatal(err)
	}
	t.Logf("nil=%v len=%d raw=%s", parsed.ToolPolicy.AllowList == nil, len(parsed.ToolPolicy.AllowList), raw["tool_policy"])
}
