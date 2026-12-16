// Copyright 2026-2030 Aptlogica Technologies Pvt Ltd
// Licensed under the Apache License, Version 2.0
// Websites: https://www.aptlogica.com | https://www.serenibase.com
// Support: support@aptlogica.com | support@serenibase.com

package test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aptlogica/sereni-email-smtp/internal/config"
	"github.com/aptlogica/sereni-email-smtp/pkg/middleware"

	"github.com/gin-gonic/gin"
)

func TestAPIKeyMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tests := []struct {
		label, configured, sent string
		want                    int
	}{
		{"correct key", "secret", "secret", http.StatusOK},
		{"wrong key, same length", "secret", "sEcret", http.StatusUnauthorized},
		{"wrong key, other length", "secret", "secret2", http.StatusUnauthorized},
		{"missing key", "secret", "", http.StatusUnauthorized},
		{"not configured", "", "", http.StatusOK},
		{"not configured, key sent", "", "anything", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			r := gin.New()
			called := false
			r.POST("/x", middleware.APIKeyMiddleware(tt.configured), func(c *gin.Context) {
				called = true
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequest(http.MethodPost, "/x", nil)
			if tt.sent != "" {
				req.Header.Set(middleware.APIKeyHeader, tt.sent)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tt.want || called != (tt.want == http.StatusOK) {
				t.Errorf("status = %d, handler called = %v, want status %d", w.Code, called, tt.want)
			}
			if tt.want == http.StatusUnauthorized && !strings.Contains(w.Body.String(), `"invalid_api_key"`) {
				t.Errorf("body = %s", w.Body.String())
			}
		})
	}
}

func setRequiredConfig(t *testing.T) {
	t.Helper()
	t.Setenv("SMTP_USERNAME", "u")
	t.Setenv("SMTP_PASSWORD", "p")
	t.Setenv("FROM_EMAIL", "a@b.com")
}

func TestLoadConfig_TLSModeAndAPIKey(t *testing.T) {
	setRequiredConfig(t)
	t.Setenv("EMAIL_API_KEY", " secret ")
	t.Setenv("FROM_NAME", "Sereni")
	for value, want := range map[string]string{
		"":           config.TLSModeStartTLS,
		"starttls":   config.TLSModeStartTLS,
		" Implicit ": config.TLSModeImplicit,
	} {
		t.Setenv("SMTP_TLS_MODE", value)
		cfg := config.LoadConfig()
		if cfg.SMTPTLSMode != want || cfg.APIKey != "secret" || cfg.FromName != "Sereni" {
			t.Errorf("SMTP_TLS_MODE=%q: got mode=%q key=%q name=%q", value, cfg.SMTPTLSMode, cfg.APIKey, cfg.FromName)
		}
	}
}

func TestLoadConfig_InvalidTLSModePanics(t *testing.T) {
	setRequiredConfig(t)
	t.Setenv("SMTP_TLS_MODE", "ssl")
	defer func() {
		if recover() == nil {
			t.Error("expected a panic for an unknown SMTP_TLS_MODE")
		}
	}()
	config.LoadConfig()
}
