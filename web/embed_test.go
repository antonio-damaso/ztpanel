package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCacheHeaders pins down the one rule that decides whether an
// upgrade is visible: hashed assets may be cached forever, index.html
// never may. Without this, a browser holds on to an index.html naming
// the previous build's assets and keeps showing the old app.
func TestCacheHeaders(t *testing.T) {
	h := Handler()

	for _, tc := range []struct {
		name, path, want string
	}{
		{"index", "/", "no-cache"},
		{"client-side route", "/networks/abc123", "no-cache"},
		{"hashed asset", anyAsset(t), "public, max-age=31536000, immutable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if got := rec.Header().Get("Cache-Control"); got != tc.want {
				t.Errorf("Cache-Control for %s = %q, want %q", tc.path, got, tc.want)
			}
		})
	}
}

// anyAsset picks a content-hashed file out of the embedded build.
// Naming one would make the test fail on the next `npm run build`,
// since Vite rehashes every filename.
func anyAsset(t *testing.T) string {
	t.Helper()

	entries, err := fs.ReadDir(distFS, "dist/assets")
	if err != nil {
		t.Fatalf("reading embedded assets: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("embedded build has no assets -- run npm run build")
	}
	return "/assets/" + entries[0].Name()
}

// TestUnknownPathsServeTheApp covers vue-router's client-side routes:
// they are not files, and must still return index.html rather than 404.
func TestUnknownPathsServeTheApp(t *testing.T) {
	rec := httptest.NewRecorder()
	Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/networks/abc123", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<div id="app">`) {
		t.Errorf("body is not the SPA shell: %q", rec.Body.String())
	}
}
