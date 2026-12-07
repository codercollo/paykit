package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	Environment           string        `mapstructure:"ENVIRONMENT"`
	HTTPAddress           string        `mapstructure:"HTTP_ADDRESS"`
	GRPCAddress           string        `mapstructure:"GRPC_ADDRESS"`
	DBSource              string        `mapstructure:"DB_SOURCE"`
	DBAutoMigrate         bool          `mapstructure:"DB_AUTO_MIGRATE"`
	KafkaBrokers          []string      `mapstructure:"KAFKA_BROKERS"`
	TokenSymmetricKey     string        `mapstructure:"TOKEN_SYMMETRIC_KEY"`
	AccessTokenDuration   time.Duration `mapstructure:"ACCESS_TOKEN_DURATION"`
	DefaultCurrency       string        `mapstructure:"DEFAULT_CURRENCY"`
	IdempotencyTTL        time.Duration `mapstructure:"IDEMPOTENCY_TTL"`
	PSPName               string        `mapstructure:"PSP_NAME"`
	PSPAPIKey             string        `mapstructure:"PSP_API_KEY"`
	PSPWebhookSecret      string        `mapstructure:"PSP_WEBHOOK_SECRET"`
	PSPPollAfter          time.Duration `mapstructure:"PSP_POLL_AFTER"`
	PaymentStuckThreshold time.Duration `mapstructure:"PAYMENT_STUCK_THRESHOLD"`
	MaxRetry              int           `mapstructure:"MAX_RETRY"`
	RetryBaseDelay        time.Duration `mapstructure:"RETRY_BASE_DELAY"`
	RetryMaxDelay         time.Duration `mapstructure:"RETRY_MAX_DELAY"`
	RateLimitRPS          float64       `mapstructure:"RATE_LIMIT_RPS"`
	CORSAllowedOrigins    []string      `mapstructure:"CORS_ALLOWED_ORIGINS"`
	ReconcileCron         string        `mapstructure:"RECONCILE_CRON"`
}

func Load(path string) (Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("env")
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	setDefaults(v)

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return Config{}, fmt.Errorf("unmarshal config: %w", err)
	}

	if len(cfg.TokenSymmetricKey) != 32 {
		return Config{}, fmt.Errorf("TOKEN_SYMMETRIC_KEY must be 32 bytes, got %d", len(cfg.TokenSymmetricKey))
	}
	if cfg.DBSource == "" {
		return Config{}, fmt.Errorf("DB_SOURCE is required")
	}

	return cfg, nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("ENVIRONMENT", "development")
	v.SetDefault("HTTP_ADDRESS", ":8080")
	v.SetDefault("GRPC_ADDRESS", ":9090")
	v.SetDefault("DB_AUTO_MIGRATE", true)
	v.SetDefault("KAFKA_BROKERS", []string{"localhost:9092"})
	v.SetDefault("ACCESS_TOKEN_DURATION", 15*time.Minute)
	v.SetDefault("DEFAULT_CURRENCY", "USD")
	v.SetDefault("IDEMPOTENCY_TTL", 24*time.Hour)
	v.SetDefault("PSP_NAME", "mock")
	v.SetDefault("PSP_POLL_AFTER", 2*time.Minute)
	v.SetDefault("PAYMENT_STUCK_THRESHOLD", 15*time.Minute)
	v.SetDefault("MAX_RETRY", 8)
	v.SetDefault("RETRY_BASE_DELAY", time.Second)
	v.SetDefault("RETRY_MAX_DELAY", 10*time.Minute)
	v.SetDefault("RATE_LIMIT_RPS", 50.0)
	v.SetDefault("CORS_ALLOWED_ORIGINS", []string{})
	v.SetDefault("RECONCILE_CRON", "0 3 * * *")
}
