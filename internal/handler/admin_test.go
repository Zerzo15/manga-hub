package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"mangahub/internal/auth"

	"github.com/gin-gonic/gin"
)

func TestAdminRouteRequiresAdminUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("JWT_SECRET", "test-secret")
	jwtSvc, err := auth.NewJWTService()
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	g := r.Group("/api/admin")
	g.Use(AuthMiddleware(jwtSvc), AdminMiddleware(ParseAdminUsers(" Admin , teacher ")))
	g.POST("/ping", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })

	cases := []struct {
		name, user string
		noToken    bool
		want       int
	}{
		{"no token", "", true, http.StatusUnauthorized},
		{"normal user", "alice", false, http.StatusForbidden},
		{"admin user", "admin", false, http.StatusOK},
		{"case-insensitive allowlist", "Teacher", false, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/admin/ping", nil)
			if !tc.noToken {
				tok, err := jwtSvc.GenerateToken(1, tc.user)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("got %d want %d body=%s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestEmptyAdminAllowlistDeniesEveryone(t *testing.T) {
	if len(ParseAdminUsers("  , ")) != 0 {
		t.Fatal("expected empty allowlist")
	}
}
