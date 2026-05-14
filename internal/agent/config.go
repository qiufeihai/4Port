package agent

import (
	"encoding/json"
	"os"
	"strings"

	"fourport/internal/protocol"
)

func DefaultConfig() Config {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "agent"
	}
	return Config{
		AgentID:          host,
		HeartbeatSeconds: 15,
		Services:         []ServiceConfig{},
	}
}

func SaveConfig(path string, cfg Config) error {
	normalizeConfig(&cfg)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func normalizeConfig(cfg *Config) {
	if cfg.HeartbeatSeconds <= 0 {
		cfg.HeartbeatSeconds = 15
	}
	if strings.TrimSpace(cfg.AgentID) == "" {
		cfg.AgentID = DefaultConfig().AgentID
	}
}

type ServiceConfig = protocol.Service
