package main

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

type Config struct {
	Port                  string `toml:"port"`
	EnrollmentPassword    string `toml:"enrollment-password"`
	AdminUser             string `toml:"admin-user"`
	AdminPassword         string `toml:"admin-password"`
	SSHHostPrivateKeyPath string `toml:"ssh-host-private-key-path"`
	SSHHostPublicKeyPath  string `toml:"ssh-host-public-key-path"`
	BcryptCost            int    `toml:"bcrypt-cost"`
	JavaPath              string `toml:"java-path"`
	JavaArgs              string `toml:"java-args"`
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

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func (c *Config) Validate() error {
	if c.BcryptCost == 0 {
		c.BcryptCost = 10
	}
	if c.Port == "" {
		return fmt.Errorf("missing required property: port")
	}
	if c.EnrollmentPassword == "" {
		return fmt.Errorf("missing required property: enrollment-password")
	}
	if c.AdminUser == "" {
		return fmt.Errorf("missing required property: admin-user")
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
