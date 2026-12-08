package api

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func shellReq(t *testing.T, method, target, body string) *http.Request {
	t.Helper()
	return httptest.NewRequest(method, target, strings.NewReader(body))
}

func TestShellStreamRejectsNonGet(t *testing.T) {
	h := NewShellHandler()
	rec := httptest.NewRecorder()
	h.HandleStream(rec, shellReq(t, http.MethodPost, "/api/v1/admin/shell/stream", ""))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestShellInputGuards(t *testing.T) {
	h := NewShellHandler()
	cases := []struct {
		name, method, body string
		want               int
	}{
		{"non-post", http.MethodGet, `{"id":"x","b64":"AA=="}`, http.StatusMethodNotAllowed},
		{"bad-json", http.MethodPost, `{`, http.StatusBadRequest},
		{"unknown-session", http.MethodPost, `{"id":"nope","b64":"AA=="}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.HandleInput(rec, shellReq(t, tc.method, "/api/v1/admin/shell/input", tc.body))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestShellResizeGuards(t *testing.T) {
	h := NewShellHandler()
	cases := []struct {
		name, method, body string
		want               int
	}{
		{"non-post", http.MethodGet, `{"id":"x","cols":80,"rows":24}`, http.StatusMethodNotAllowed},
		{"bad-json", http.MethodPost, `nope`, http.StatusBadRequest},
		{"zero-dims", http.MethodPost, `{"id":"x","cols":0,"rows":24}`, http.StatusBadRequest},
		{"unknown-session", http.MethodPost, `{"id":"nope","cols":80,"rows":24}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.HandleResize(rec, shellReq(t, tc.method, "/api/v1/admin/shell/resize", tc.body))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

// A live session: input to a real id writes (204), a bad base64 body is 400, and resize succeeds (204).
// Skipped where a PTY can't be allocated.
func TestShellInputAndResizeAgainstLiveSession(t *testing.T) {
	h := NewShellHandler()
	sess, err := h.mgr.Open()
	if err != nil {
		// A skip is right where a PTY genuinely cannot be allocated, but in CI it would turn the only
		// coverage of the live shell route into a silent pass. CI sets PATRONUS_REQUIRE_PTY=1.
		if os.Getenv("PATRONUS_REQUIRE_PTY") != "" {
			t.Fatalf("PATRONUS_REQUIRE_PTY is set but no PTY could be allocated: %v", err)
		}
		t.Skipf("PTY unavailable (set PATRONUS_REQUIRE_PTY=1 to make this a failure): %v", err)
	}
	defer sess.Close()
	id := sess.ID()

	rec := httptest.NewRecorder()
	body := `{"id":"` + id + `","b64":"` + base64.StdEncoding.EncodeToString([]byte("\n")) + `"}`
	h.HandleInput(rec, shellReq(t, http.MethodPost, "/api/v1/admin/shell/input", body))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid input status = %d, want 204", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.HandleInput(rec, shellReq(t, http.MethodPost, "/api/v1/admin/shell/input", `{"id":"`+id+`","b64":"!!not-base64!!"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad base64 status = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.HandleResize(rec, shellReq(t, http.MethodPost, "/api/v1/admin/shell/resize", `{"id":"`+id+`","cols":100,"rows":30}`))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("resize status = %d, want 204", rec.Code)
	}
}
