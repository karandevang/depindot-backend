// Package auth issues and checks the two kinds of credentials:
//
//   - worker tokens ("dpw_…"): one per phone, sent as "Authorization: Bearer"
//     on every worker call; proves which worker is calling.
//   - customer API keys ("dpk_…"): one per customer, required to create and
//     read tasks; scopes every task query to that customer.
//
// Only a SHA-256 hash of each secret is stored, so a database leak doesn't
// leak usable credentials. Secrets are 32 random bytes, so a fast hash is
// enough (no password-style stretching needed).
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/karanhassan/depindot-mvp/models"
)

const (
	WorkerTokenPrefix  = "dpw_"
	CustomerKeyPrefix  = "dpk_"
	workerContextKey   = "auth.worker"
	customerContextKey = "auth.customer"
)

// NewSecret returns a new random secret with the given prefix and its hash.
func NewSecret(prefix string) (secret, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	secret = prefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, Hash(secret), nil
}

// Hash is the stored form of a secret: hex SHA-256.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// BearerToken extracts the token from "Authorization: Bearer <token>" ("" if absent).
func BearerToken(c *gin.Context) string {
	h := c.GetHeader("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

// RequireWorker rejects requests without a valid worker token (401) and
// makes the authenticated worker available via Worker(c).
func RequireWorker(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := BearerToken(c)
		if !strings.HasPrefix(token, WorkerTokenPrefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "Missing or invalid worker token",
				"hint":  "Send Authorization: Bearer <worker_token> from /api/worker/register",
			})
			return
		}
		var worker models.Worker
		if err := db.Where("token_hash = ?", Hash(token)).First(&worker).Error; err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unknown worker token"})
			return
		}
		c.Set(workerContextKey, &worker)
		c.Next()
	}
}

// RequireCustomer rejects requests without a valid customer API key (401)
// and makes the authenticated customer available via Customer(c).
func RequireCustomer(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := BearerToken(c)
		if !strings.HasPrefix(key, CustomerKeyPrefix) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "Missing or invalid API key",
				"hint":  "Send Authorization: Bearer <api_key>",
			})
			return
		}
		var customer models.Customer
		if err := db.Where("api_key_hash = ?", Hash(key)).First(&customer).Error; err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Unknown API key"})
			return
		}
		c.Set(customerContextKey, &customer)
		c.Next()
	}
}

// Worker returns the worker authenticated by RequireWorker.
func Worker(c *gin.Context) *models.Worker {
	w, _ := c.MustGet(workerContextKey).(*models.Worker)
	return w
}

// Customer returns the customer authenticated by RequireCustomer.
func Customer(c *gin.Context) *models.Customer {
	cu, _ := c.MustGet(customerContextKey).(*models.Customer)
	return cu
}
