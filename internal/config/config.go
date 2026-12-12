package config

import (
	"log"
	"os"

	"github.com/joho/godotenv"
)

// defaultJWTSecret is the placeholder JWT secret used when none is configured.
// It must never be allowed to reach a production deployment — see Load().
const defaultJWTSecret = "default-secret-change-me"

// defaultCronSecret is the development placeholder for CRON_SECRET. It is public (it lives in this
// file), so production refuses it — see the guard in Load().
const defaultCronSecret = "smartwealth-cron-secret-2026"

// Config holds all configuration for the application.
type Config struct {
	MongoDBURI         string
	DBName             string
	Port               string
	Env                string
	JWTSecret          string
	JWTExpiryHours     string
	CloudinaryURL      string
	MailAddress        string
	ResendAPIKey       string
	SuperAdminID       string
	SuperAdminEmail    string
	SuperAdminPassword string
	CronSecret         string
}

// Load reads configuration from environment variables.
// It attempts to load a .env file but does not fail if one is not found,
// allowing environment variables to be set by the deployment environment.
func Load() *Config {
	// Load .env file if it exists (non-fatal if missing)
	if err := godotenv.Load(); err != nil {
		log.Println("No .env file found, reading configuration from environment")
	}

	cfg := &Config{
		MongoDBURI:     getEnv("MONGODB_URI", "mongodb://localhost:27017"),
		DBName:         getEnv("DB_NAME", "smart_invest_solutions"),
		Port:           getEnv("PORT", "8080"),
		Env:            getEnv("ENV", "development"),
		JWTSecret:      getEnv("JWT_SECRET", defaultJWTSecret),
		JWTExpiryHours: getEnv("JWT_EXPIRY_HOURS", "24"),
		CloudinaryURL:  getEnv("CLOUDINARY_URL", ""),
		MailAddress:    getEnv("MAIL_ADDRESS", "noreply@samiransamanta.in"),
		ResendAPIKey:   getEnv("RESEND_API_KEY", ""),
		// Never defaulted. A built-in super admin password is a password every reader of this
		// repository knows, and the super admin is the one account that can reach every client's
		// money. The account lives in the database; these values only ever seed a new deployment.
		SuperAdminID:       getEnv("SUPER_ADMIN_ID", ""),
		SuperAdminEmail:    getEnv("SUPER_ADMIN_EMAIL", ""),
		SuperAdminPassword: getEnv("SUPER_ADMIN_PASSWORD", ""),
		CronSecret:         getEnv("CRON_SECRET", defaultCronSecret),
	}

	if cfg.IsProduction() {
		// Nothing configured means nothing to seed, and the seed migration skips. That is the normal
		// state once the account exists, so it is worth stating rather than warning about.
		if cfg.SuperAdminEmail == "" || cfg.SuperAdminPassword == "" {
			log.Println("INFO: SUPER_ADMIN_EMAIL/SUPER_ADMIN_PASSWORD not set — super_admin seeding is skipped (expected once the account exists).")
		}
		// The placeholder is in the public source, and /cron/run sends client email and mutates
		// account state — so accepting it in production would let anyone trigger both. The secret is
		// cleared instead of fatal: the server still boots and serves the app, and the cron endpoint
		// denies every caller until a real CRON_SECRET is set (see CronHandler.isAuthorized).
		if _, ok := os.LookupEnv("CRON_SECRET"); !ok {
			cfg.CronSecret = ""
			log.Println("WARNING: CRON_SECRET not set in production — the cron endpoint is DISABLED until one is configured.")
		} else if cfg.CronSecret == defaultCronSecret {
			cfg.CronSecret = ""
			log.Println("WARNING: CRON_SECRET is still the public default — the cron endpoint is DISABLED. Set a strong, unique CRON_SECRET.")
		}
		if cfg.JWTSecret == "" || cfg.JWTSecret == defaultJWTSecret {
			log.Fatal("FATAL: JWT_SECRET must be set to a strong, unique value in production (refusing to start with the default placeholder)")
		}
	}

	return cfg
}

// IsDevelopment returns true if the application is running in development mode.
func (c *Config) IsDevelopment() bool {
	return c.Env == "development"
}

// IsProduction returns true if the application is running in production mode.
func (c *Config) IsProduction() bool {
	return c.Env == "production"
}

// getEnv retrieves an environment variable or returns a default value.
func getEnv(key, defaultValue string) string {
	if value, exists := os.LookupEnv(key); exists {
		return value
	}
	return defaultValue
}
