package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAttachmentRangeCors(t *testing.T) {
	r := gin.New()
	r.Use(Cors(nil, ""))
	r.GET("/api/file", func(c *gin.Context) { c.Status(http.StatusPartialContent) })
	for _, tc := range []struct {
		method, origin, path string
		allow                bool
	}{
		{"OPTIONS", "app://obsidian.md", "/api/file", true},
		{"GET", "capacitor://localhost", "/api/file?rangeRevision=a", true},
		{"OPTIONS", "https://example.invalid", "/api/file", false},
		{"OPTIONS", "app://obsidian.md", "/api/note", false},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Access-Control-Request-Headers", "authorization,range,if-range")
		r.ServeHTTP(w, req)
		if strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "If-Range") != tc.allow || (w.Header().Get("Access-Control-Expose-Headers") == "Content-Range, ETag") != tc.allow {
			t.Fatalf("%+v: %v", tc, w.Header())
		}
	}
}
