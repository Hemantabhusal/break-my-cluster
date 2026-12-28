package game

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"strconv"
	"time"
)

// Config centralizes all round durations, cooldowns, limits and targets.
// Identical limits apply to both the fragile and resilient rounds.
type Config struct {
	ListenAddr            string
	Version               string
	FakeMode              bool
	HostToken             string
	FragilePortalURL      string
	ResilientPortalURL    string
	PublicJoinURL         string
	ConfigRepoOwner       string
	ConfigRepoName        string
	ConfigRepoBranch      string
	GitToken              string
	FaultyImageTag        string
	RoundDuration         time.Duration
	PlayerCooldown        time.Duration
	KillPodGlobalCooldown time.Duration
	TrafficRushDuration   time.Duration
	SlowPodDelay          time.Duration
	SlowPodDuration       time.Duration
	ProbeInterval         time.Duration
	ProbeTimeout          time.Duration
	RecoveryWindow        time.Duration
	OutageBonusWindow     time.Duration
	MaxRecentEvents       int
	ReadHeaderTimeout     time.Duration
	ShutdownTimeout       time.Duration
}

// DefaultConfig loads defaults from docs/ARCHITECTURE.md with environment overrides.
func DefaultConfig(buildVersion string) Config {
	hostToken := os.Getenv("GAME_HOST_TOKEN")
	if hostToken == "" {
		hostToken = randomHex(16)
	}
	return Config{
		ListenAddr:            envString("GAME_LISTEN_ADDR", ":8080"),
		Version:               envString("GAME_VERSION", buildVersion),
		FakeMode:              envBool("GAME_FAKE_MODE", false),
		HostToken:             hostToken,
		FragilePortalURL:      envString("FRAGILE_PORTAL_URL", "http://portal.portal-fragile.svc.cluster.local"),
		ResilientPortalURL:    envString("RESILIENT_PORTAL_URL", "http://portal.portal-resilient.svc.cluster.local"),
		PublicJoinURL:         envString("GAME_PUBLIC_URL", ""),
		ConfigRepoOwner:       envString("GAME_CONFIG_REPO_OWNER", "Hemantabhusal"),
		ConfigRepoName:        envString("GAME_CONFIG_REPO_NAME", "break-my-cluster-deploy"),
		ConfigRepoBranch:      envString("GAME_CONFIG_REPO_BRANCH", "main"),
		GitToken:              os.Getenv("GAME_GIT_TOKEN"),
		FaultyImageTag:        os.Getenv("GAME_FAULTY_IMAGE_TAG"),
		RoundDuration:         envDuration("GAME_ROUND_DURATION", 5*time.Minute),
		PlayerCooldown:        envDuration("GAME_PLAYER_COOLDOWN", 5*time.Second),
		KillPodGlobalCooldown: envDuration("GAME_KILL_GLOBAL_COOLDOWN", 3*time.Second),
		TrafficRushDuration:   envDuration("GAME_RUSH_DURATION", 45*time.Second),
		SlowPodDelay:          envDuration("GAME_SLOW_POD_DELAY", 3*time.Second),
		SlowPodDuration:       envDuration("GAME_SLOW_POD_DURATION", 30*time.Second),
		ProbeInterval:         envDuration("GAME_PROBE_INTERVAL", 200*time.Millisecond),
		ProbeTimeout:          envDuration("GAME_PROBE_TIMEOUT", time.Second),
		RecoveryWindow:        envDuration("GAME_RECOVERY_WINDOW", 10*time.Second),
		OutageBonusWindow:     5 * time.Second,
		MaxRecentEvents:       25,
		ReadHeaderTimeout:     5 * time.Second,
		ShutdownTimeout:       10 * time.Second,
	}
}

func envString(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return parsed
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(v)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "dev-fallback-token"
	}
	return hex.EncodeToString(b)
}
