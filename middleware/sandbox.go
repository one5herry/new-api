package middleware

import (
	"crypto/subtle"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

// SandboxSecretAuth guards sandbox control-plane endpoints with the dedicated
// shared secret. The response never distinguishes a missing secret from a
// wrong one and never echoes the received value.
func SandboxSecretAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		secret := c.GetHeader("X-Sandbox-Secret")
		if secret == "" || common.SandboxSecret == "" ||
			subtle.ConstantTimeCompare([]byte(secret), []byte(common.SandboxSecret)) != 1 {
			c.JSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"message": "invalid sandbox secret",
			})
			c.Abort()
			return
		}
		c.Next()
	}
}
