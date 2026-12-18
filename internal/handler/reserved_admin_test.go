package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"database/sql"

	"mangahub/internal/auth"
	"mangahub/internal/repo"

	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

func TestReservedAdminNameCannotBeRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("JWT_SECRET", "test-secret")
	jwtSvc, _ := auth.NewJWTService()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := repo.InitBackendSchema(db); err != nil {
		t.Fatal(err)
	}
	users := repo.NewUserRepo(db)
	admins := ParseAdminUsers("admin")

	h := NewAuthHandler(users, jwtSvc)
	h.SetReservedUsernames(admins)
	if created, err := SeedAdmins(users, admins, "adminpass123"); err != nil || len(created) != 1 {
		t.Fatalf("seed failed: %v %v", created, err)
	}
	if created, _ := SeedAdmins(users, admins, "adminpass123"); len(created) != 0 {
		t.Fatal("seeding must be idempotent")
	}

	r := gin.New()
	r.POST("/register", h.Register)
	r.POST("/login", h.Login)
	post := func(path, body string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w.Code
	}

	if code := post("/register", `{"username":"ADMIN","password":"hacker123"}`); code != http.StatusConflict {
		t.Fatalf("reserved name expected 409, got %d", code)
	}
	if code := post("/login", `{"username":"admin","password":"hacker123"}`); code != http.StatusUnauthorized {
		t.Fatalf("attacker password must not work, got %d", code)
	}
	if code := post("/login", `{"username":"admin","password":"adminpass123"}`); code != http.StatusOK {
		t.Fatalf("seeded admin login expected 200, got %d", code)
	}
	if code := post("/register", `{"username":"alice","password":"secret123"}`); code != http.StatusCreated {
		t.Fatalf("normal registration expected 201, got %d", code)
	}
}
