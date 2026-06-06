package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadMissingRequiredEnvReturnsClearError(t *testing.T) {
	_, err := load(mapLookup(nil))
	if err == nil {
		t.Fatal("load missing env: expected error")
	}

	message := err.Error()
	for _, name := range []string{"DATABASE_URL", "APP_DATABASE_URL", "WORKER_DATABASE_URL", "MINIO_ENDPOINT", "MINIO_BUCKET", "MINIO_ACCESS_KEY", "MINIO_SECRET_KEY", "JWT_SECRET"} {
		if !strings.Contains(message, name) {
			t.Fatalf("error %q does not mention missing env %s", message, name)
		}
	}
}

func TestLoadValidEnvPopulatesConfig(t *testing.T) {
	cfg, err := load(mapLookup(map[string]string{
		"ENVIRONMENT":         "test",
		"HTTP_ADDR":           ":9090",
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"MINIO_REGION":        "ap-south-1",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
		"LOG_LEVEL":           "debug",
	}))
	if err != nil {
		t.Fatalf("load valid env: %v", err)
	}

	if cfg.Environment != "test" {
		t.Fatalf("Environment = %q, want test", cfg.Environment)
	}
	if cfg.HTTP.Addr != ":9090" {
		t.Fatalf("HTTP.Addr = %q, want :9090", cfg.HTTP.Addr)
	}
	if cfg.Database.URL == "" {
		t.Fatal("Database.URL is empty")
	}
	if cfg.Database.AppURL == "" {
		t.Fatal("Database.AppURL is empty")
	}
	if cfg.Database.WorkerURL == "" {
		t.Fatal("Database.WorkerURL is empty")
	}
	if cfg.MinIO.Endpoint != "http://localhost:9000" {
		t.Fatalf("MinIO.Endpoint = %q, want http://localhost:9000", cfg.MinIO.Endpoint)
	}
	if cfg.MinIO.Bucket != "novotron-test" {
		t.Fatalf("MinIO.Bucket = %q, want novotron-test", cfg.MinIO.Bucket)
	}
	if cfg.MinIO.AccessKey != "novotron" {
		t.Fatalf("MinIO.AccessKey = %q, want novotron", cfg.MinIO.AccessKey)
	}
	if cfg.MinIO.SecretKey != "change-me-dev-minio" {
		t.Fatal("MinIO.SecretKey was not populated")
	}
	if cfg.MinIO.Region != "ap-south-1" {
		t.Fatalf("MinIO.Region = %q, want ap-south-1", cfg.MinIO.Region)
	}
	if cfg.Auth.JWTSecret != "test-secret-with-enough-entropy-for-local-use" {
		t.Fatal("Auth.JWTSecret was not populated")
	}
	if cfg.AI.Provider != defaultAIProvider {
		t.Fatalf("AI.Provider = %q, want %q", cfg.AI.Provider, defaultAIProvider)
	}
	if cfg.AI.Model != defaultAIModel {
		t.Fatalf("AI.Model = %q, want %q", cfg.AI.Model, defaultAIModel)
	}
	if cfg.Notify.NtfyBaseURL != defaultNtfyBaseURL {
		t.Fatalf("Notify.NtfyBaseURL = %q, want %q", cfg.Notify.NtfyBaseURL, defaultNtfyBaseURL)
	}
	if cfg.Notify.NtfyTopic != defaultNtfyTopic {
		t.Fatalf("Notify.NtfyTopic = %q, want %q", cfg.Notify.NtfyTopic, defaultNtfyTopic)
	}
	if cfg.Notify.SMTPHost != defaultSMTPHost {
		t.Fatalf("Notify.SMTPHost = %q, want %q", cfg.Notify.SMTPHost, defaultSMTPHost)
	}
	if cfg.Notify.SMTPPort != defaultSMTPPort {
		t.Fatalf("Notify.SMTPPort = %q, want %q", cfg.Notify.SMTPPort, defaultSMTPPort)
	}
	if cfg.Notify.SMTPFrom != defaultSMTPFrom {
		t.Fatalf("Notify.SMTPFrom = %q, want %q", cfg.Notify.SMTPFrom, defaultSMTPFrom)
	}
	if cfg.Log.Level != "debug" {
		t.Fatalf("Log.Level = %q, want debug", cfg.Log.Level)
	}
}

func TestLoadObservabilityConfig(t *testing.T) {
	env := requiredConfigEnv()
	env["GLITCHTIP_DSN"] = "https://public@example.test/1"
	env["OBSERVABILITY_RELEASE"] = "git-sha"
	cfg, err := load(mapLookup(env))
	if err != nil {
		t.Fatalf("load observability env: %v", err)
	}

	if cfg.Observability.GlitchTipDSN != "https://public@example.test/1" {
		t.Fatalf("Observability.GlitchTipDSN = %q, want DSN", cfg.Observability.GlitchTipDSN)
	}
	if cfg.Observability.Release != "git-sha" {
		t.Fatalf("Observability.Release = %q, want git-sha", cfg.Observability.Release)
	}
}

func TestLoadOptionalEnvUsesDefaults(t *testing.T) {
	cfg, err := load(mapLookup(map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
	}))
	if err != nil {
		t.Fatalf("load env with defaults: %v", err)
	}

	if cfg.Environment != defaultEnvironment {
		t.Fatalf("Environment = %q, want %q", cfg.Environment, defaultEnvironment)
	}
	if cfg.HTTP.Addr != defaultHTTPAddr {
		t.Fatalf("HTTP.Addr = %q, want %q", cfg.HTTP.Addr, defaultHTTPAddr)
	}
	if cfg.Log.Level != defaultLogLevel {
		t.Fatalf("Log.Level = %q, want %q", cfg.Log.Level, defaultLogLevel)
	}
	if cfg.AI.Provider != defaultAIProvider {
		t.Fatalf("AI.Provider = %q, want %q", cfg.AI.Provider, defaultAIProvider)
	}
	if cfg.AI.Model != defaultAIModel {
		t.Fatalf("AI.Model = %q, want %q", cfg.AI.Model, defaultAIModel)
	}
	if cfg.MinIO.Region != defaultMinIORegion {
		t.Fatalf("MinIO.Region = %q, want %q", cfg.MinIO.Region, defaultMinIORegion)
	}
	if cfg.Notify.DigestEmailTo != defaultDigestEmailTo {
		t.Fatalf("Notify.DigestEmailTo = %q, want %q", cfg.Notify.DigestEmailTo, defaultDigestEmailTo)
	}
	if cfg.Notify.WhatsAppEnabled {
		t.Fatal("Notify.WhatsAppEnabled defaulted to true")
	}
	if cfg.Notify.WhatsAppDailyCap != defaultWhatsAppDailyCap {
		t.Fatalf("Notify.WhatsAppDailyCap = %d, want %d", cfg.Notify.WhatsAppDailyCap, defaultWhatsAppDailyCap)
	}
	if cfg.Notify.WhatsAppWindowCap != defaultWhatsAppWindowCap {
		t.Fatalf("Notify.WhatsAppWindowCap = %d, want %d", cfg.Notify.WhatsAppWindowCap, defaultWhatsAppWindowCap)
	}
	if cfg.Notify.WhatsAppWindowSeconds != defaultWhatsAppWindowSeconds {
		t.Fatalf("Notify.WhatsAppWindowSeconds = %d, want %d", cfg.Notify.WhatsAppWindowSeconds, defaultWhatsAppWindowSeconds)
	}
	if cfg.GST.GSPProvider != defaultGSTGSPProvider {
		t.Fatalf("GST.GSPProvider = %q, want %q", cfg.GST.GSPProvider, defaultGSTGSPProvider)
	}
	if cfg.GST.IRNMaxAttempts != defaultGSTIRNMaxAttempts {
		t.Fatalf("GST.IRNMaxAttempts = %d, want %d", cfg.GST.IRNMaxAttempts, defaultGSTIRNMaxAttempts)
	}
	if cfg.Subscription.Provider != defaultSubscriptionProvider {
		t.Fatalf("Subscription.Provider = %q, want %q", cfg.Subscription.Provider, defaultSubscriptionProvider)
	}
	if cfg.Subscription.GraceDays != defaultSubscriptionGraceDays {
		t.Fatalf("Subscription.GraceDays = %d, want %d", cfg.Subscription.GraceDays, defaultSubscriptionGraceDays)
	}
	if cfg.SyncHealth.StaleAfterMinutes != defaultSyncStaleMinutes {
		t.Fatalf("SyncHealth.StaleAfterMinutes = %d, want %d", cfg.SyncHealth.StaleAfterMinutes, defaultSyncStaleMinutes)
	}
	if cfg.Backup.MaxAgeHours != defaultBackupMaxAgeHours {
		t.Fatalf("Backup.MaxAgeHours = %d, want %d", cfg.Backup.MaxAgeHours, defaultBackupMaxAgeHours)
	}
	if !cfg.Backup.DryRun {
		t.Fatal("Backup.DryRun defaulted to false")
	}
	if cfg.DPDP.PIIRetentionDays != defaultDPPDRetentionDays {
		t.Fatalf("DPDP.PIIRetentionDays = %d, want %d", cfg.DPDP.PIIRetentionDays, defaultDPPDRetentionDays)
	}
	if cfg.Observability.GlitchTipDSN != "" {
		t.Fatalf("Observability.GlitchTipDSN = %q, want empty", cfg.Observability.GlitchTipDSN)
	}
	if cfg.Observability.Release != defaultObservabilityRelease {
		t.Fatalf("Observability.Release = %q, want %q", cfg.Observability.Release, defaultObservabilityRelease)
	}
}

func TestLoadAnthropicProviderRequiresAPIKey(t *testing.T) {
	_, err := load(mapLookup(map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
		"AI_PROVIDER":         "anthropic",
	}))
	if err == nil {
		t.Fatal("load accepted anthropic provider without API key")
	}
	if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") {
		t.Fatalf("error = %q, want ANTHROPIC_API_KEY", err)
	}
}

func TestLoadAnthropicProviderPopulatesConfig(t *testing.T) {
	cfg, err := load(mapLookup(map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
		"AI_PROVIDER":         "anthropic",
		"AI_MODEL":            "claude-test",
		"ANTHROPIC_API_KEY":   "test-key",
	}))
	if err != nil {
		t.Fatalf("load anthropic env: %v", err)
	}

	if cfg.AI.Provider != "anthropic" {
		t.Fatalf("AI.Provider = %q, want anthropic", cfg.AI.Provider)
	}
	if cfg.AI.Model != "claude-test" {
		t.Fatalf("AI.Model = %q, want claude-test", cfg.AI.Model)
	}
	if cfg.AI.AnthropicAPIKey != "test-key" {
		t.Fatal("AI.AnthropicAPIKey was not populated")
	}
}

func TestDefaultHTTPAddrAvoidsReservedLocalPorts(t *testing.T) {
	for _, reserved := range []string{":8080", ":8081"} {
		if defaultHTTPAddr == reserved {
			t.Fatalf("defaultHTTPAddr = %q, must not use reserved local port", defaultHTTPAddr)
		}
	}
}

func TestLoadWhatsAppProviderRequiresPaidChannelConfigWhenEnabled(t *testing.T) {
	_, err := load(mapLookup(map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
		"WHATSAPP_ENABLED":    "true",
	}))
	if err == nil {
		t.Fatal("load accepted enabled WhatsApp without provider config")
	}
	if !strings.Contains(err.Error(), "WHATSAPP_ENDPOINT") {
		t.Fatalf("error = %q, want WHATSAPP_ENDPOINT", err)
	}
}

func TestLoadWhatsAppProviderPopulatesCapConfig(t *testing.T) {
	cfg, err := load(mapLookup(map[string]string{
		"DATABASE_URL":            "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":        "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL":     "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":          "http://localhost:9000",
		"MINIO_BUCKET":            "novotron-test",
		"MINIO_ACCESS_KEY":        "novotron",
		"MINIO_SECRET_KEY":        "change-me-dev-minio",
		"JWT_SECRET":              "test-secret-with-enough-entropy-for-local-use",
		"WHATSAPP_ENABLED":        "true",
		"WHATSAPP_ENDPOINT":       "https://whatsapp.example.test/send",
		"WHATSAPP_TOKEN":          "test-token",
		"WHATSAPP_DAILY_CAP":      "9",
		"WHATSAPP_WINDOW_CAP":     "3",
		"WHATSAPP_WINDOW_SECONDS": "600",
	}))
	if err != nil {
		t.Fatalf("load whatsapp env: %v", err)
	}

	if !cfg.Notify.WhatsAppEnabled {
		t.Fatal("Notify.WhatsAppEnabled = false, want true")
	}
	if cfg.Notify.WhatsAppEndpoint != "https://whatsapp.example.test/send" {
		t.Fatalf("Notify.WhatsAppEndpoint = %q, want provider endpoint", cfg.Notify.WhatsAppEndpoint)
	}
	if cfg.Notify.WhatsAppToken != "test-token" {
		t.Fatal("Notify.WhatsAppToken was not populated")
	}
	if cfg.Notify.WhatsAppDailyCap != 9 {
		t.Fatalf("Notify.WhatsAppDailyCap = %d, want 9", cfg.Notify.WhatsAppDailyCap)
	}
	if cfg.Notify.WhatsAppWindowCap != 3 {
		t.Fatalf("Notify.WhatsAppWindowCap = %d, want 3", cfg.Notify.WhatsAppWindowCap)
	}
	if cfg.Notify.WhatsAppWindowSeconds != 600 {
		t.Fatalf("Notify.WhatsAppWindowSeconds = %d, want 600", cfg.Notify.WhatsAppWindowSeconds)
	}
}

func TestLoadWhatsAppProviderRejectsInvalidCaps(t *testing.T) {
	_, err := load(mapLookup(map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
		"WHATSAPP_DAILY_CAP":  "0",
	}))
	if err == nil {
		t.Fatal("load accepted invalid WhatsApp cap")
	}
	if !strings.Contains(err.Error(), "WHATSAPP_DAILY_CAP") {
		t.Fatalf("error = %q, want WHATSAPP_DAILY_CAP", err)
	}
}

func TestLoadGSTConfigRejectsInvalidProviderAndAttempts(t *testing.T) {
	base := requiredConfigEnv()
	base["GST_GSP_PROVIDER"] = "unknown"
	_, err := load(mapLookup(base))
	if err == nil || !strings.Contains(err.Error(), "GST_GSP_PROVIDER") {
		t.Fatalf("error = %v, want GST_GSP_PROVIDER", err)
	}

	base = requiredConfigEnv()
	base["GST_IRN_MAX_ATTEMPTS"] = "0"
	_, err = load(mapLookup(base))
	if err == nil || !strings.Contains(err.Error(), "GST_IRN_MAX_ATTEMPTS") {
		t.Fatalf("error = %v, want GST_IRN_MAX_ATTEMPTS", err)
	}
}

func TestLoadOperationalConfigRejectsInvalidValues(t *testing.T) {
	for name, value := range map[string]string{
		"SUBSCRIPTION_GRACE_DAYS":         "-1",
		"SYNC_HEALTH_STALE_AFTER_MINUTES": "0",
		"SYNC_HEALTH_OPEN_START_HOUR":     "24",
		"BACKUP_MAX_AGE_HOURS":            "0",
		"DPDP_PII_RETENTION_DAYS":         "0",
	} {
		env := requiredConfigEnv()
		env[name] = value
		_, err := load(mapLookup(env))
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Fatalf("%s error = %v, want env name", name, err)
		}
	}
}

func TestDeployRuntimeConfigAvoidsReservedLocalPorts(t *testing.T) {
	root := filepath.Join("..", "..", "..", "deploy")
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if !isDeployRuntimeConfig(path) {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, reserved := range []string{"8080", "8081"} {
			if strings.Contains(string(body), reserved) {
				t.Fatalf("%s contains reserved local port %s", path, reserved)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk deploy files: %v", err)
	}
}

func isDeployRuntimeConfig(path string) bool {
	name := filepath.Base(path)
	switch filepath.Ext(path) {
	case ".yml", ".yaml":
		return true
	}
	return strings.HasSuffix(name, ".env.example") || name == "Caddyfile"
}

func requiredConfigEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":        "postgres://novotron_admin:secret@localhost:5432/novotron?sslmode=disable",
		"APP_DATABASE_URL":    "postgres://novotron_app:secret@localhost:5432/novotron?sslmode=disable",
		"WORKER_DATABASE_URL": "postgres://novotron_worker:secret@localhost:5432/novotron?sslmode=disable",
		"MINIO_ENDPOINT":      "http://localhost:9000",
		"MINIO_BUCKET":        "novotron-test",
		"MINIO_ACCESS_KEY":    "novotron",
		"MINIO_SECRET_KEY":    "change-me-dev-minio",
		"JWT_SECRET":          "test-secret-with-enough-entropy-for-local-use",
	}
}

func mapLookup(values map[string]string) lookupFunc {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}
