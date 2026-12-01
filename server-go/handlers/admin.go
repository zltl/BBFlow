package handlers

import (
	"context"
	"net/http"

	"bbflow-server/db"

	"github.com/gin-gonic/gin"
)

// AdminAuthMiddleware checks if the logged-in user is an admin
func AdminAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		openid := c.GetString("openid")
		if openid == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Login required"})
			c.Abort()
			return
		}

		var isAdmin bool
		err := db.Pool.QueryRow(context.Background(), `SELECT COALESCE(is_admin, false) FROM users WHERE openid = $1`, openid).Scan(&isAdmin)
		if err != nil || !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "Admin access denied"})
			c.Abort()
			return
		}
		c.Next()
	}
}
