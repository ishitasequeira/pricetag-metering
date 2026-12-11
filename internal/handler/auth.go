package handler

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/opendatahub-io/ai-metering-service/internal/api"
)

// RequireAuth returns a middleware that validates the Authorization header
// against a pre-loaded bearer token. The comparison is constant-time to
// avoid timing side-channels on the secret.
func RequireAuth(expectedToken string) gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := extractBearer(c)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, api.NewError(api.ErrUnauthorized, "missing or malformed Authorization header"))
			return
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, api.NewError(api.ErrUnauthorized, "invalid bearer token"))
			return
		}
		c.Next()
	}
}

// RequireIngestTenantMatch is a middleware for the ingest endpoint that
// rejects events whose payload tenant does not match the authenticated
// caller's tenant (from X-Tenant). It runs AFTER RequireAuth and
// RequireTenant, and AFTER the JSON body is bound — so the ingest
// handler itself must call ValidateIngestTenant after binding the event.
// This function is a post-bind check, not a middleware.
func ValidateIngestTenant(tenantID, eventTenant string) bool {
	return tenantID != "" && tenantID == eventTenant
}

func extractBearer(c *gin.Context) (string, bool) {
	auth := c.GetHeader("Authorization")
	if auth == "" {
		return "", false
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return "", false
	}
	token := strings.TrimSpace(auth[len(prefix):])
	if token == "" {
		return "", false
	}
	return token, true
}
