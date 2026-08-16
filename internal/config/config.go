// Package config loads runtime configuration from a JSON file with safe defaults.
package config

import (
	"encoding/json"
	"os"
)

// Config holds tunable runtime parameters.
type Config struct {
	HTTPAddr            string  `json:"http_addr"`
	RotationInterval    string  `json:"rotation_interval"`
	PromoteInterval     string  `json:"promote_interval"`
	LowValleyThreshold  float64 `json:"low_valley_threshold"`
	MaintenanceDuration string  `json:"maintenance_duration"`
	DataPath            string  `json:"data_path"`
}

// Defaults returns the production defaults: the service listens on port 51914,
// inspections rotate every four hours, and maintenance windows default to two.
func Defaults() Config {
	return Config{
		HTTPAddr:            ":51914",
		RotationInterval:    "4h",
		PromoteInterval:     "1m",
		LowValleyThreshold:  0.3,
		MaintenanceDuration: "2h",
		DataPath:            "",
	}
}

// Load reads a JSON config file, applying it over the defaults. A missing file
// yields the defaults; an unreadable or malformed file returns an error but
// still returns the defaults so the service can start.
func Load(path string) (Config, error) {
	cfg := Defaults()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Defaults(), err
	}
	cfg = applyDefaults(cfg)
	return cfg, nil
}

// applyDefaults fills any zero-valued field back to its default so a partial
// config file cannot silently disable a subsystem.
func applyDefaults(cfg Config) Config {
	d := Defaults()
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = d.HTTPAddr
	}
	if cfg.RotationInterval == "" {
		cfg.RotationInterval = d.RotationInterval
	}
	if cfg.PromoteInterval == "" {
		cfg.PromoteInterval = d.PromoteInterval
	}
	if cfg.MaintenanceDuration == "" {
		cfg.MaintenanceDuration = d.MaintenanceDuration
	}
	if cfg.LowValleyThreshold <= 0 {
		cfg.LowValleyThreshold = d.LowValleyThreshold
	}
	return cfg
}
