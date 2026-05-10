package main

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Port                  string `toml:"port"`
	PlayerPassword        string `toml:"player-password"`
	AdminPassword         string `toml:"admin-password"`
	SSHHostPrivateKeyPath string `toml:"ssh-host-private-key-path"`
	SSHHostPublicKeyPath  string `toml:"ssh-host-public-key-path"`
	JavaPath              string `toml:"java-path"`
	JavaArgs              string `toml:"java-args"`
	ServerPUID            *int   `toml:"server-puid"`
	ServerPGID            *int   `toml:"server-pgid"`
}

func LoadConfig(path string) (*Config, error) {
	var cfg Config
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	if cfg.ServerPUID == nil {
		uid := os.Getuid()
		cfg.ServerPUID = &uid
	}
	if cfg.ServerPGID == nil {
		gid := os.Getgid()
		cfg.ServerPGID = &gid
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func (c *Config) Validate() error {
	if c.Port == "" {
		return fmt.Errorf("missing required property: port")
	}
	if c.PlayerPassword == "" {
		return fmt.Errorf("missing required property: player-password")
	}
	if c.AdminPassword == "" {
		return fmt.Errorf("missing required property: admin-password")
	}
	if c.SSHHostPrivateKeyPath == "" {
		return fmt.Errorf("missing required property: ssh-host-private-key-path")
	}
	if c.SSHHostPublicKeyPath == "" {
		return fmt.Errorf("missing required property: ssh-host-public-key-path")
	}
	return nil
}
