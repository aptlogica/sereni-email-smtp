// Copyright 2026-2030 Aptlogica Technologies Pvt Ltd
// Licensed under the Apache License, Version 2.0
// Websites: https://www.aptlogica.com | https://www.serenibase.com
// Support: support@aptlogica.com | support@serenibase.com

package config

import (
	"log"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// Supported SMTP_TLS_MODE values.
const (
	// TLSModeStartTLS connects in plain text and upgrades with STARTTLS (usually port 587).
	TLSModeStartTLS = "starttls"
	// TLSModeImplicit encrypts from the first byte (usually port 465).
	TLSModeImplicit = "implicit"
)

type Config struct {
	Host          string
	Port          string
	AllowedOrigin string
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	FromEmail     string
	RedisURL      string
	BulkBatchSize int
	// FromName is the default sender name; empty means none.
	FromName string
	// SMTPTLSMode is TLSModeStartTLS or TLSModeImplicit.
	SMTPTLSMode string
	// APIKey protects the email endpoints; empty leaves them open.
	APIKey string
}

func LoadConfig() *Config {
	// Load .env file if it exists (optional for Docker deployments)
	_ = godotenv.Load()

	cfg := &Config{
		Host:          GetEnv("HOST", "0.0.0.0"),
		Port:          GetEnv("PORT", "8082"),
		AllowedOrigin: GetEnv("ALLOWED_ORIGIN", "*"),
		SMTPHost:      GetEnv("SMTP_HOST", "smtp.gmail.com"),
		SMTPPort:      GetEnvAsInt("SMTP_PORT", 587),
		SMTPUsername:  GetEnv("SMTP_USERNAME", ""),
		SMTPPassword:  GetEnv("SMTP_PASSWORD", ""),
		FromEmail:     GetEnv("FROM_EMAIL", ""),
		RedisURL:      GetEnv("REDIS_URL", ""),
		BulkBatchSize: GetEnvAsInt("BULK_BATCH_SIZE", 10),
		FromName:      GetEnv("FROM_NAME", ""),
		SMTPTLSMode:   strings.ToLower(strings.TrimSpace(GetEnv("SMTP_TLS_MODE", TLSModeStartTLS))),
		APIKey:        strings.TrimSpace(GetEnv("EMAIL_API_KEY", "")),
	}
	validateSecrets(cfg)
	validateTLSMode(cfg)
	return cfg
}

// validateSecrets checks for required secrets and logs a fatal error if missing
func validateSecrets(cfg *Config) {
	missing := []string{}
	if cfg.SMTPUsername == "" {
		missing = append(missing, "SMTP_USERNAME")
	}
	if cfg.SMTPPassword == "" {
		missing = append(missing, "SMTP_PASSWORD")
	}
	if cfg.FromEmail == "" {
		missing = append(missing, "FROM_EMAIL")
	}
	if len(missing) > 0 {
		panic("Missing required secrets: " + joinStrings(missing, ", "))
	}
}

// validateTLSMode stops startup on an unknown mode rather than guessing one.
func validateTLSMode(cfg *Config) {
	switch cfg.SMTPTLSMode {
	case TLSModeImplicit:
	case TLSModeStartTLS:
		if cfg.SMTPPort == 465 {
			log.Printf("WARNING: SMTP_PORT is 465 but SMTP_TLS_MODE is %q. Port 465 usually needs SMTP_TLS_MODE=%s", TLSModeStartTLS, TLSModeImplicit)
		}
	default:
		panic("Invalid SMTP_TLS_MODE " + strconv.Quote(cfg.SMTPTLSMode) + ": use " + TLSModeStartTLS + " or " + TLSModeImplicit)
	}
}

func joinStrings(arr []string, sep string) string {
	if len(arr) == 0 {
		return ""
	}
	result := arr[0]
	for i := 1; i < len(arr); i++ {
		result += sep + arr[i]
	}
	return result
}
func GetEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func GetEnvAsInt(key string, defaultValue int) int {
	if value := os.Getenv(key); value != "" {
		if intValue, err := strconv.Atoi(value); err == nil {
			return intValue
		}
	}
	return defaultValue
}
