package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLinkPageIsStaticAndLockedDown(t *testing.T) {
	a := &App{}
	req := httptest.NewRequest(http.MethodGet, "/link?code=<script>alert(1)</script>", nil)
	rec := httptest.NewRecorder()
	a.linkPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "alert(1)") {
		t.Fatal("query string reflected into the page")
	}
	if !strings.Contains(body, "/api/auth/qr/complete") || strings.Contains(body, "/api/auth/qr/poll?") {
		t.Fatal("page should approve with qr/complete and never call qr/poll")
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "connect-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("csp = %q", csp)
	}
}
