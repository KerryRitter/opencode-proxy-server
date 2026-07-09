package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Port                    int    `json:"PORT"`
	APIKey                  string `json:"API_KEY"`
	BindHost                string `json:"BIND_HOST"`
	OpencodeServerURL       string `json:"OPENCODE_SERVER_URL"`
	WorkspaceDirectory      string `json:"WORKSPACE_DIRECTORY"`
	OpencodeAgent           string `json:"OPENCODE_AGENT"`
	AnthropicModel          string `json:"ANTHROPIC_MODEL"`
	ManageOpencode          bool   `json:"MANAGE_OPENCODE"`
	OpencodeBinary          string `json:"OPENCODE_BINARY"`
	OpencodeStartupTimeout  int    `json:"OPENCODE_STARTUP_TIMEOUT_SECS"`
	OpencodeLogChild        bool   `json:"OPENCODE_LOG_CHILD"`
	DisableTools            bool   `json:"DISABLE_TOOLS"`
	RequestTimeoutSecs   int    `json:"REQUEST_TIMEOUT_SECS"`
	ShutdownTimeoutSecs  int    `json:"SHUTDOWN_TIMEOUT_SECS"`
	MaxConcurrent        int    `json:"MAX_CONCURRENT"`
	MaxBodyBytes         int    `json:"MAX_BODY_BYTES"`
	CorsOrigins          string `json:"CORS_ORIGINS"`
	EnableMetrics        bool   `json:"ENABLE_METRICS"`
	Debug                bool   `json:"DEBUG"`
}

func Load(path string) (Config, error) {
	cfg := defaults()
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return cfg, err
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return cfg, err
		}
	}
	applyEnv(&cfg)
	if err := cfg.validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func defaults() Config {
	return Config{
		Port:                8083,
		BindHost:            "127.0.0.1",
		OpencodeServerURL:      "http://127.0.0.1:4096",
		WorkspaceDirectory:     "",
		OpencodeAgent:          "build",
		AnthropicModel:         "zai-coding-plan/glm-5.2",
		ManageOpencode:         true,
		OpencodeBinary:         "opencode",
		OpencodeStartupTimeout: 60,
		OpencodeLogChild:       false,
		DisableTools:           true,
		RequestTimeoutSecs:  600,
		ShutdownTimeoutSecs: 30,
		MaxConcurrent:       1,
		MaxBodyBytes:        10 * 1024 * 1024,
		CorsOrigins:         "*",
		EnableMetrics:       true,
		Debug:               false,
	}
}

func applyEnv(cfg *Config) {
	setInt := func(key string, dst *int) {
		if v := os.Getenv(key); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				*dst = n
			}
		}
	}
	setInt("PORT", &cfg.Port)
	setInt("REQUEST_TIMEOUT_SECS", &cfg.RequestTimeoutSecs)
	setInt("SHUTDOWN_TIMEOUT_SECS", &cfg.ShutdownTimeoutSecs)
	setInt("MAX_CONCURRENT", &cfg.MaxConcurrent)
	setInt("MAX_BODY_BYTES", &cfg.MaxBodyBytes)
	setInt("OPENCODE_STARTUP_TIMEOUT_SECS", &cfg.OpencodeStartupTimeout)

	if v := os.Getenv("API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if v := os.Getenv("BIND_HOST"); v != "" {
		cfg.BindHost = v
	}
	if v := os.Getenv("OPENCODE_SERVER_URL"); v != "" {
		cfg.OpencodeServerURL = strings.TrimRight(v, "/")
	}
	if v := os.Getenv("WORKSPACE_DIRECTORY"); v != "" {
		cfg.WorkspaceDirectory = v
	}
	if v := os.Getenv("OPENCODE_AGENT"); v != "" {
		cfg.OpencodeAgent = v
	}
	if v := os.Getenv("ANTHROPIC_MODEL"); v != "" {
		cfg.AnthropicModel = v
	}
	if v := os.Getenv("OPENCODE_BINARY"); v != "" {
		cfg.OpencodeBinary = v
	}
	if v := os.Getenv("CORS_ORIGINS"); v != "" {
		cfg.CorsOrigins = v
	}
	if v := os.Getenv("DISABLE_TOOLS"); v != "" {
		cfg.DisableTools = parseBool(v, cfg.DisableTools)
	}
	if v := os.Getenv("MANAGE_OPENCODE"); v != "" {
		cfg.ManageOpencode = parseBool(v, cfg.ManageOpencode)
	}
	if v := os.Getenv("OPENCODE_LOG_CHILD"); v != "" {
		cfg.OpencodeLogChild = parseBool(v, cfg.OpencodeLogChild)
	}
	if v := os.Getenv("ENABLE_METRICS"); v != "" {
		cfg.EnableMetrics = parseBool(v, cfg.EnableMetrics)
	}
	if v := os.Getenv("DEBUG"); v != "" {
		cfg.Debug = parseBool(v, cfg.Debug)
	}
}

func (c Config) validate() error {
	if c.WorkspaceDirectory == "" {
		return fmt.Errorf("WORKSPACE_DIRECTORY is required")
	}
	if st, err := os.Stat(c.WorkspaceDirectory); err != nil {
		return fmt.Errorf("WORKSPACE_DIRECTORY: %w", err)
	} else if !st.IsDir() {
		return fmt.Errorf("WORKSPACE_DIRECTORY is not a directory")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("PORT must be 1-65535")
	}
	if c.RequestTimeoutSecs < 1 {
		return fmt.Errorf("REQUEST_TIMEOUT_SECS must be >= 1")
	}
	if c.ShutdownTimeoutSecs < 1 {
		return fmt.Errorf("SHUTDOWN_TIMEOUT_SECS must be >= 1")
	}
	if c.MaxConcurrent < 1 {
		return fmt.Errorf("MAX_CONCURRENT must be >= 1")
	}
	if c.MaxBodyBytes < 1024 {
		return fmt.Errorf("MAX_BODY_BYTES must be >= 1024")
	}
	if c.OpencodeStartupTimeout < 1 {
		return fmt.Errorf("OPENCODE_STARTUP_TIMEOUT_SECS must be >= 1")
	}
	if c.ManageOpencode && strings.TrimSpace(c.OpencodeBinary) == "" {
		return fmt.Errorf("OPENCODE_BINARY is required when MANAGE_OPENCODE=true")
	}
	return nil
}

func parseBool(v string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "y", "on":
		return true
	case "0", "false", "no", "n", "off":
		return false
	default:
		return fallback
	}
}
