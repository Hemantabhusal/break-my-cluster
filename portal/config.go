package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Build-time overrides injected via -ldflags.
var (
	buildVersion   = "dev"
	buildErrorRate = "0"
)

// Config holds all runtime settings for the result portal.
type Config struct {
	PublicAddr           string
	FaultAddr            string
	Version              string
	ErrorRate            float64
	DatasetSize          int
	DefaultDelay         time.Duration
	MaxDelay             time.Duration
	DefaultFaultDuration time.Duration
	MaxFaultDuration     time.Duration
	ReadHeaderTimeout    time.Duration
	ShutdownTimeout      time.Duration
}

// DefaultConfig returns safe defaults combined with build-time values and environment overrides.
func DefaultConfig() (Config, error) {
	errRate, err := strconv.ParseFloat(buildErrorRate, 64)
	if err != nil || errRate < 0 || errRate > 1 {
		return Config{}, fmt.Errorf("invalid buildErrorRate %q: must be between 0 and 1", buildErrorRate)
	}

	cfg := Config{
		PublicAddr:           envString("PORTAL_PUBLIC_ADDR", ":8080"),
		FaultAddr:            envString("PORTAL_FAULT_ADDR", ":9000"),
		Version:              envString("PORTAL_VERSION", buildVersion),
		ErrorRate:            errRate,
		DatasetSize:          1000,
		DefaultDelay:         3 * time.Second,
		MaxDelay:             30 * time.Second,
		DefaultFaultDuration: 30 * time.Second,
		MaxFaultDuration:     120 * time.Second,
		ReadHeaderTimeout:    5 * time.Second,
		ShutdownTimeout:      10 * time.Second,
	}

	if v := os.Getenv("PORTAL_ERROR_RATE"); v != "" {
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil || parsed < 0 || parsed > 1 {
			return Config{}, fmt.Errorf("invalid PORTAL_ERROR_RATE %q: must be between 0 and 1", v)
		}
		cfg.ErrorRate = parsed
	}

	return cfg, nil
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
