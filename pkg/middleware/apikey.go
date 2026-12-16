// Copyright 2026-2030 Aptlogica Technologies Pvt Ltd
// Licensed under the Apache License, Version 2.0
// Websites: https://www.aptlogica.com | https://www.serenibase.com
// Support: support@aptlogica.com | support@serenibase.com

package middleware

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"

	"github.com/gin-gonic/gin"
)

// APIKeyHeader is the request header that carries the API key.
const APIKeyHeader = "X-API-Key"

// APIKeyMiddleware rejects requests whose X-API-Key header does not match
// apiKey. An empty apiKey disables the check, so deployments that have not
// configured a key yet keep working.
func APIKeyMiddleware(apiKey string) gin.HandlerFunc {
	if apiKey == "" {
		return func(c *gin.Context) { c.Next() }
	}

	// Comparing fixed-size hashes keeps the key's length from leaking through
	// timing: ConstantTimeCompare returns early when lengths differ.
	want := sha256.Sum256([]byte(apiKey))
	return func(c *gin.Context) {
		got := sha256.Sum256([]byte(c.GetHeader(APIKeyHeader)))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			// The code tells this apart from the 401 /otp/verify returns for a wrong OTP.
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"success": false,
				"code":    "invalid_api_key",
				"message": "Invalid or missing API key",
			})
			return
		}
		c.Next()
	}
}
