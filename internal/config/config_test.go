package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFileAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
		"address": "11:22:33:44:55:66",
		"channel": 2,
		"done_timeout": "90s",
		"stale_ttl": "10m",
		"frame_count": 12,
		"speed_ms": 100
	}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	t.Setenv("MINITOO_ADDRESS", "AA:BB:CC:DD:EE:FF")
	t.Setenv("MINITOO_ZSTD_CLI", "true")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Address != "AA:BB:CC:DD:EE:FF" {
		t.Fatalf("expected env override address, got %q", cfg.Address)
	}
	if cfg.Channel != 2 {
		t.Fatalf("expected channel 2, got %d", cfg.Channel)
	}
	if cfg.DoneTimeout.Duration != 90*time.Second {
		t.Fatalf("expected done_timeout 90s, got %s", cfg.DoneTimeout.Duration)
	}
	if cfg.StaleTTL.Duration != 10*time.Minute {
		t.Fatalf("expected stale_ttl 10m, got %s", cfg.StaleTTL.Duration)
	}
	if cfg.FrameCount != 12 || cfg.SpeedMs != 100 {
		t.Fatalf("unexpected render timing: frames=%d speed=%d", cfg.FrameCount, cfg.SpeedMs)
	}
	if !cfg.UseZstdCLI {
		t.Fatalf("expected UseZstdCLI true")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate failed: %v", err)
	}
}

func TestValidateRejectsOutOfBounds(t *testing.T) {
	cfg := Default()
	cfg.Channel = 0
	if err := cfg.Validate(); err == nil {
		t.Fatalf("expected channel validation error")
	}

	cfg = Default()
	cfg.FrameCount = 99
	if err := cfg.Validate(); err == nil {
		t.Fatalf("expected frame_count validation error")
	}
}
