package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Modem    ModemConfig    `yaml:"modem"`
	WhatsApp WhatsAppConfig `yaml:"whatsapp"`
	Gateway  GatewayConfig  `yaml:"gateway"`
}

type ModemConfig struct {
	Type string `yaml:"type"` // "at" or "zte"

	// AT serial modem settings
	Port     string `yaml:"port"`
	BaudRate int    `yaml:"baud_rate"`

	// ZTE MF937 HTTP settings
	Host         string `yaml:"host"`
	Password     string `yaml:"password"`
	PollInterval int    `yaml:"poll_interval"` // seconds
}

type WhatsAppConfig struct {
	DBPath string `yaml:"db_path"`
}

type GatewayConfig struct {
	MyNumber string `yaml:"my_number"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return &cfg, nil
}
