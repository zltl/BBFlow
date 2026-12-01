package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRegisterAPIRoutes_NoConflictAndNoRedirect(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerAPIRoutes(r)

	// Verify both without trailing slash and with trailing slash hit auth middleware (401)
	// directly instead of issuing a 301/307 redirect that could drop Authorization headers.
	paths := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/auth/preferences"},
		{http.MethodGet, "/api/profiles"},
		{http.MethodGet, "/api/profiles/"},
		{http.MethodPost, "/api/profiles"},
		{http.MethodPost, "/api/profiles/"},
		{http.MethodPut, "/api/profiles/1"},
		{http.MethodDelete, "/api/profiles/1"},
		{http.MethodPost, "/api/profiles/1/care-code"},
		{http.MethodGet, "/api/profiles/1/caregivers"},
		{http.MethodPost, "/api/care/bind"},
		{http.MethodPut, "/api/care/1/remark"},
		{http.MethodDelete, "/api/care/1"},
		{http.MethodPut, "/api/share/remark/abcdef1234567890"},
		{http.MethodPost, "/api/share/import"},
		{http.MethodGet, "/api/records"},
		{http.MethodGet, "/api/records/"},
		{http.MethodPost, "/api/records"},
		{http.MethodPost, "/api/records/"},
		{http.MethodGet, "/api/medications"},
		{http.MethodGet, "/api/medications/"},
		{http.MethodPost, "/api/medications"},
		{http.MethodPost, "/api/medications/"},
		{http.MethodDelete, "/api/medications/log/1"},
		{http.MethodPost, "/api/reminders/subscribe-grant"},
	}

	for _, tc := range paths {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s: expected 401 (direct hit to AuthMiddleware, no redirect), got %d (location=%q)",
				tc.method, tc.path, w.Code, w.Header().Get("Location"))
		}
	}

	// Verify public share preview route is registered cleanly
	foundPreview := false
	for _, rt := range r.Routes() {
		if rt.Method == http.MethodGet && rt.Path == "/api/share/preview/:token" {
			foundPreview = true
			break
		}
	}
	if !foundPreview {
		t.Errorf("expected GET /api/share/preview/:token route to be registered")
	}
}
