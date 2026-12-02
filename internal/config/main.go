package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/tubblelive/star/internal/keyring"
)

type Config struct {
	Keys           *keyring.Keyring `env:"-"`
	KeyCompromised bool             `env:"APP_TOKEN_COMPROMISED,false"`
	AllowResigning bool             `env:"ALLOW_RESIGNING,false"`
	ServerURL      string           `env:"SERVER_URL"`
	Port           int              `env:"PORT,8080"`
	DatabaseURL    string           `env:"-"`
	Origins        []string         `env:"ORIGIN,"`
	Proxy          ProxyConfig
	Geolocation    GeoserviceConfig
}

func readSecret(name string) (string, error) {
	path := os.Getenv(name + "_FILE")
	if path == "" {
		return os.Getenv(name), nil
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("failed to read %s_FILE: %w", name, err)
	}

	return strings.TrimSpace(string(contents)), nil
}

func loadKeys(compromised bool) (*keyring.Keyring, error) {
	appToken, err := readSecret("APP_TOKEN")
	if err != nil {
		return nil, err
	}

	if appToken == "" {
		return nil, errors.New("APP_TOKEN or APP_TOKEN_FILE is required")
	}

	if len(appToken) < 32 {
		slog.Warn("APP_TOKEN is low entropy, please use a stronger token in production")
	}

	previous, err := readSecret("APP_TOKEN_PREVIOUS")
	if err != nil {
		return nil, err
	}

	previousTokens := []string{}
	for token := range strings.SplitSeq(previous, ",") {
		if trimmed := strings.TrimSpace(token); trimmed != "" {
			previousTokens = append(previousTokens, trimmed)
		}
	}

	if compromised && len(previousTokens) == 0 {
		return nil, errors.New("APP_TOKEN_COMPROMISED requires APP_TOKEN_PREVIOUS to be set to the compromised token")
	}

	return keyring.New(appToken, previousTokens, compromised)
}

func LoadConfig() (*Config, error) {
	config := &Config{}
	if err := loadConfig(config); err != nil {
		return nil, err
	}

	if err := config.Proxy.parse(); err != nil {
		return nil, err
	}

	keys, err := loadKeys(config.KeyCompromised)
	if err != nil {
		return nil, err
	}

	databaseURL, err := readSecret("DATABASE_URL")
	if err != nil {
		return nil, err
	} else if databaseURL == "" {
		return nil, errors.New("DATABASE_URL or DATABASE_URL_FILE is required")
	}

	config.Keys = keys
	config.DatabaseURL = databaseURL

	return config, nil
}
