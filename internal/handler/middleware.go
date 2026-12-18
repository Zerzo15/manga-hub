package handler

import (
	"net/http"
	"strings"

	"mangahub/internal/auth"

	"github.com/gin-gonic/gin"
)

// ParseAdminUsers turns "alice, bob" into a lowercase allowlist set.
func ParseAdminUsers(raw string) map[string]bool {
	admins := map[string]bool{}
	for _, name := range strings.Split(raw, ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			admins[name] = true
		}
	}
	return admins
}

// AdminMiddleware must run after AuthMiddleware. It answers 403 to users outside the allowlist.
func AdminMiddleware(admins map[string]bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !admins[strings.ToLower(c.GetString("username"))] {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "admin access required"})
			return
		}
		c.Next()
	}
}

// AdminGroup returns the /api/admin group guarded by JWT auth plus the admin allowlist.
// Production (main.go) and the end-to-end tests both use it, so they cannot drift apart.
func AdminGroup(r gin.IRouter, jwtService *auth.JWTService, admins map[string]bool) *gin.RouterGroup {
	g := r.Group("/api/admin")
	g.Use(AuthMiddleware(jwtService), AdminMiddleware(admins))
	return g
}

func AuthMiddleware(jwtService *auth.JWTService) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")

		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "missing Authorization header",
			})
			return
		}

		const prefix = "Bearer "
		if !strings.HasPrefix(authHeader, prefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "Authorization header must use Bearer token",
			})
			return
		}

		tokenString := strings.TrimSpace(strings.TrimPrefix(authHeader, prefix))
		if tokenString == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "empty bearer token",
			})
			return
		}

		claims, err := jwtService.ValidateToken(tokenString)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "invalid or expired token",
			})
			return
		}

		c.Set("user_id", claims.UserID)
		c.Set("username", claims.Username)
		c.Next()
	}
}
