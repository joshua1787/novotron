// Package config loads and validates Novotron service configuration from env.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

const (
	defaultEnvironment           = "development"
	defaultHTTPAddr              = ":8090"
	defaultLogLevel              = "info"
	defaultAIProvider            = "fake"
	defaultAIModel               = "claude-3-5-haiku-latest"
	defaultMinIORegion           = "us-east-1"
	defaultNtfyBaseURL           = "http://localhost:8092"
	defaultNtfyTopic             = "novotron-dev-alerts"
	defaultSMTPHost              = "localhost"
	defaultSMTPPort              = "1025"
	defaultSMTPFrom              = "alerts@novotron.local"
	defaultDigestEmailTo         = "owner@novotron.local"
	defaultWhatsAppEnabled       = "false"
	defaultWhatsAppDailyCap      = 20
	defaultWhatsAppWindowCap     = 5
	defaultWhatsAppWindowSeconds = 3600
)

// Config is the typed runtime configuration shared by backend processes.
type Config struct {
	Environment string
	HTTP        HTTPConfig
	Database    DatabaseConfig
	MinIO       MinIOConfig
	Auth        AuthConfig
	AI          AIConfig
	Notify      NotifyConfig
	Log         LogConfig
}

// HTTPConfig contains HTTP listener settings.
type HTTPConfig struct {
	Addr string
}

// DatabaseConfig contains administrative and application database URLs.
type DatabaseConfig struct {
	URL       string
	AppURL    string
	WorkerURL string
}

// MinIOConfig contains object-storage settings.
type MinIOConfig struct {
	Endpoint  string
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
}

// AuthConfig contains authentication and token settings.
type AuthConfig struct {
	JWTSecret string
}

// AIConfig contains alert narration provider settings.
type AIConfig struct {
	Provider        string
	Model           string
	AnthropicAPIKey string
}

// NotifyConfig contains free-first notification channel settings.
type NotifyConfig struct {
	NtfyBaseURL           string
	NtfyTopic             string
	SMTPHost              string
	SMTPPort              string
	SMTPFrom              string
	DigestEmailTo         string
	WhatsAppEnabled       bool
	WhatsAppEndpoint      string
	WhatsAppToken         string
	WhatsAppDailyCap      int
	WhatsAppWindowCap     int
	WhatsAppWindowSeconds int
}

// LogConfig contains structured logging settings.
type LogConfig struct {
	Level string
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return load(os.LookupEnv)
}

type lookupFunc func(string) (string, bool)

func load(lookup lookupFunc) (Config, error) {
	cfg := Config{
		Environment: optionalString(lookup, "ENVIRONMENT", defaultEnvironment),
		HTTP: HTTPConfig{
			Addr: optionalString(lookup, "HTTP_ADDR", defaultHTTPAddr),
		},
		Database: DatabaseConfig{
			URL:       requiredString(lookup, "DATABASE_URL"),
			AppURL:    requiredString(lookup, "APP_DATABASE_URL"),
			WorkerURL: requiredString(lookup, "WORKER_DATABASE_URL"),
		},
		MinIO: MinIOConfig{
			Endpoint:  requiredString(lookup, "MINIO_ENDPOINT"),
			Bucket:    requiredString(lookup, "MINIO_BUCKET"),
			AccessKey: requiredString(lookup, "MINIO_ACCESS_KEY"),
			SecretKey: requiredString(lookup, "MINIO_SECRET_KEY"),
			Region:    optionalString(lookup, "MINIO_REGION", defaultMinIORegion),
		},
		Auth: AuthConfig{
			JWTSecret: requiredString(lookup, "JWT_SECRET"),
		},
		AI: AIConfig{
			Provider:        strings.ToLower(optionalString(lookup, "AI_PROVIDER", defaultAIProvider)),
			Model:           optionalString(lookup, "AI_MODEL", defaultAIModel),
			AnthropicAPIKey: requiredString(lookup, "ANTHROPIC_API_KEY"),
		},
		Notify: NotifyConfig{
			NtfyBaseURL:           optionalString(lookup, "NTFY_BASE_URL", defaultNtfyBaseURL),
			NtfyTopic:             optionalString(lookup, "NTFY_TOPIC", defaultNtfyTopic),
			SMTPHost:              optionalString(lookup, "SMTP_HOST", defaultSMTPHost),
			SMTPPort:              optionalString(lookup, "SMTP_PORT", defaultSMTPPort),
			SMTPFrom:              optionalString(lookup, "SMTP_FROM", defaultSMTPFrom),
			DigestEmailTo:         optionalString(lookup, "DIGEST_EMAIL_TO", defaultDigestEmailTo),
			WhatsAppEnabled:       optionalBool(lookup, "WHATSAPP_ENABLED", defaultWhatsAppEnabled),
			WhatsAppEndpoint:      optionalString(lookup, "WHATSAPP_ENDPOINT", ""),
			WhatsAppToken:         requiredString(lookup, "WHATSAPP_TOKEN"),
			WhatsAppDailyCap:      optionalInt(lookup, "WHATSAPP_DAILY_CAP", defaultWhatsAppDailyCap),
			WhatsAppWindowCap:     optionalInt(lookup, "WHATSAPP_WINDOW_CAP", defaultWhatsAppWindowCap),
			WhatsAppWindowSeconds: optionalInt(lookup, "WHATSAPP_WINDOW_SECONDS", defaultWhatsAppWindowSeconds),
		},
		Log: LogConfig{
			Level: optionalString(lookup, "LOG_LEVEL", defaultLogLevel),
		},
	}

	if err := validate(cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func validate(cfg Config) error {
	var missing []string
	required := map[string]string{
		"DATABASE_URL":        cfg.Database.URL,
		"APP_DATABASE_URL":    cfg.Database.AppURL,
		"WORKER_DATABASE_URL": cfg.Database.WorkerURL,
		"MINIO_ENDPOINT":      cfg.MinIO.Endpoint,
		"MINIO_BUCKET":        cfg.MinIO.Bucket,
		"MINIO_ACCESS_KEY":    cfg.MinIO.AccessKey,
		"MINIO_SECRET_KEY":    cfg.MinIO.SecretKey,
		"JWT_SECRET":          cfg.Auth.JWTSecret,
	}

	for _, envName := range []string{"DATABASE_URL", "APP_DATABASE_URL", "WORKER_DATABASE_URL", "MINIO_ENDPOINT", "MINIO_BUCKET", "MINIO_ACCESS_KEY", "MINIO_SECRET_KEY", "JWT_SECRET"} {
		if required[envName] == "" {
			missing = append(missing, envName)
		}
	}

	if len(missing) > 0 {
		return fmt.Errorf("config validation failed: required env missing: %s", strings.Join(missing, ", "))
	}

	if cfg.HTTP.Addr == "" {
		return fmt.Errorf("config validation failed: HTTP_ADDR must not be empty")
	}
	if cfg.Environment == "" {
		return fmt.Errorf("config validation failed: ENVIRONMENT must not be empty")
	}
	if cfg.Log.Level == "" {
		return fmt.Errorf("config validation failed: LOG_LEVEL must not be empty")
	}
	if cfg.MinIO.Region == "" {
		return fmt.Errorf("config validation failed: MINIO_REGION must not be empty")
	}
	if cfg.AI.Provider == "" {
		return fmt.Errorf("config validation failed: AI_PROVIDER must not be empty")
	}
	if cfg.AI.Model == "" {
		return fmt.Errorf("config validation failed: AI_MODEL must not be empty")
	}
	if cfg.Notify.NtfyBaseURL == "" {
		return fmt.Errorf("config validation failed: NTFY_BASE_URL must not be empty")
	}
	if cfg.Notify.NtfyTopic == "" {
		return fmt.Errorf("config validation failed: NTFY_TOPIC must not be empty")
	}
	if cfg.Notify.SMTPHost == "" {
		return fmt.Errorf("config validation failed: SMTP_HOST must not be empty")
	}
	if cfg.Notify.SMTPPort == "" {
		return fmt.Errorf("config validation failed: SMTP_PORT must not be empty")
	}
	if cfg.Notify.SMTPFrom == "" {
		return fmt.Errorf("config validation failed: SMTP_FROM must not be empty")
	}
	if cfg.Notify.DigestEmailTo == "" {
		return fmt.Errorf("config validation failed: DIGEST_EMAIL_TO must not be empty")
	}
	if cfg.Notify.WhatsAppEnabled {
		if cfg.Notify.WhatsAppEndpoint == "" {
			return fmt.Errorf("config validation failed: WHATSAPP_ENDPOINT is required when WHATSAPP_ENABLED=true")
		}
		if cfg.Notify.WhatsAppToken == "" {
			return fmt.Errorf("config validation failed: WHATSAPP_TOKEN is required when WHATSAPP_ENABLED=true")
		}
	}
	if cfg.Notify.WhatsAppDailyCap <= 0 {
		return fmt.Errorf("config validation failed: WHATSAPP_DAILY_CAP must be greater than zero")
	}
	if cfg.Notify.WhatsAppWindowCap <= 0 {
		return fmt.Errorf("config validation failed: WHATSAPP_WINDOW_CAP must be greater than zero")
	}
	if cfg.Notify.WhatsAppWindowSeconds <= 0 {
		return fmt.Errorf("config validation failed: WHATSAPP_WINDOW_SECONDS must be greater than zero")
	}
	switch cfg.AI.Provider {
	case "fake":
	case "anthropic":
		if cfg.AI.AnthropicAPIKey == "" {
			return fmt.Errorf("config validation failed: ANTHROPIC_API_KEY is required when AI_PROVIDER=anthropic")
		}
	default:
		return fmt.Errorf("config validation failed: AI_PROVIDER must be fake or anthropic")
	}

	return nil
}

func requiredString(lookup lookupFunc, name string) string {
	value, ok := lookup(name)
	if !ok {
		return ""
	}

	return strings.TrimSpace(value)
}

func optionalString(lookup lookupFunc, name, fallback string) string {
	value, ok := lookup(name)
	if !ok {
		return fallback
	}

	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}

	return value
}

func optionalBool(lookup lookupFunc, name, fallback string) bool {
	value := strings.ToLower(optionalString(lookup, name, fallback))
	switch value {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func optionalInt(lookup lookupFunc, name string, fallback int) int {
	value, ok := lookup(name)
	if !ok {
		return fallback
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0
	}
	return parsed
}
