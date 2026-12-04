package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Duration wraps time.Duration with JSON string/number unmarshaling.
type Duration struct {
	time.Duration
}

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(d.Duration.String())
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		parsed, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", s, err)
		}
		d.Duration = parsed
		return nil
	}
	var secs float64
	if err := json.Unmarshal(b, &secs); err == nil {
		d.Duration = time.Duration(secs * float64(time.Second))
		return nil
	}
	return fmt.Errorf("duration must be a string or number of seconds, got %s", string(b))
}

// Config holds runtime settings for minitoo daemon and CLI commands.
type Config struct {
	Address       string   `json:"address"`
	Channel       int      `json:"channel"`
	SocketPath    string   `json:"socket_path"`
	TransportPath string   `json:"transport_path"`
	DoneTimeout     Duration `json:"done_timeout"`
	StaleTTL        Duration `json:"stale_ttl"`
	ApproveDelay    Duration `json:"approve_delay"`
	Debounce        Duration `json:"debounce"`
	FrameCount    int      `json:"frame_count"`
	SpeedMs       int      `json:"speed_ms"`
	UseZstdCLI      bool     `json:"use_zstd_cli"`
	ZstdCLIPath     string   `json:"zstd_cli_path"`
	DryRun          bool     `json:"dry_run"`
	CalendarEnabled bool     `json:"calendar_enabled"`
	CalendarPath    string   `json:"calendar_path"`
	CalendarLead    Duration `json:"calendar_lead"`
	CalendarPoll    Duration `json:"calendar_poll"`
}

// DefaultConfigPath returns ~/.config/cursor-minitoo/config.json.
func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "config.json"
	}
	return filepath.Join(home, ".config", "cursor-minitoo", "config.json")
}

// DefaultSocketPath returns ~/.minitoo/sock.
func DefaultSocketPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "minitoo.sock")
	}
	return filepath.Join(home, ".minitoo", "sock")
}

// Default returns the default configuration.
func Default() Config {
	return Config{
		Channel:     1,
		SocketPath:  DefaultSocketPath(),
		DoneTimeout:     Duration{Duration: 60 * time.Second},
		StaleTTL:        Duration{Duration: 5 * time.Minute},
		ApproveDelay:    Duration{Duration: 3 * time.Second},
		Debounce:        Duration{Duration: 250 * time.Millisecond},
		FrameCount:  8,
		SpeedMs:     125,
		UseZstdCLI:      false,
		ZstdCLIPath:     "zstd",
		DryRun:          false,
		CalendarEnabled: true,
		CalendarLead:    Duration{Duration: 1 * time.Minute},
		CalendarPoll:    Duration{Duration: 15 * time.Second},
	}
}

// ExpandHome replaces a leading ~/ with the user's home directory.
func ExpandHome(p string) string {
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return p
		}
		if p == "~" {
			return home
		}
		return filepath.Join(home, p[2:])
	}
	return p
}

// Load reads defaults, overlays the JSON config file (if present), and overlays MINITOO_* env vars.
func Load(configPath string) (Config, error) {
	cfg := Default()

	if configPath == "" {
		if envPath := os.Getenv("MINITOO_CONFIG"); envPath != "" {
			configPath = envPath
		} else {
			configPath = DefaultConfigPath()
		}
	}
	configPath = ExpandHome(configPath)

	if data, err := os.ReadFile(configPath); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", configPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return cfg, fmt.Errorf("read config %s: %w", configPath, err)
	}

	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}

	cfg.SocketPath = ExpandHome(cfg.SocketPath)
	cfg.TransportPath = ExpandHome(cfg.TransportPath)
	cfg.CalendarPath = ExpandHome(cfg.CalendarPath)

	return cfg, nil
}

func applyEnv(cfg *Config) error {
	if v := strings.TrimSpace(os.Getenv("MINITOO_ADDRESS")); v != "" {
		cfg.Address = v
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_CHANNEL")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_CHANNEL %q: %w", v, err)
		}
		cfg.Channel = n
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_SOCKET")); v != "" {
		cfg.SocketPath = v
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_TRANSPORT")); v != "" {
		cfg.TransportPath = v
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_DONE_TIMEOUT")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_DONE_TIMEOUT %q: %w", v, err)
		}
		cfg.DoneTimeout = Duration{Duration: d}
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_STALE_TTL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_STALE_TTL %q: %w", v, err)
		}
		cfg.StaleTTL = Duration{Duration: d}
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_APPROVE_DELAY")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_APPROVE_DELAY %q: %w", v, err)
		}
		cfg.ApproveDelay = Duration{Duration: d}
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_DEBOUNCE")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_DEBOUNCE %q: %w", v, err)
		}
		cfg.Debounce = Duration{Duration: d}
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_FRAME_COUNT")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_FRAME_COUNT %q: %w", v, err)
		}
		cfg.FrameCount = n
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_SPEED_MS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_SPEED_MS %q: %w", v, err)
		}
		cfg.SpeedMs = n
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_ZSTD_CLI")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_ZSTD_CLI %q: %w", v, err)
		}
		cfg.UseZstdCLI = b
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_ZSTD_CLI_PATH")); v != "" {
		cfg.ZstdCLIPath = v
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_DRY_RUN")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_DRY_RUN %q: %w", v, err)
		}
		cfg.DryRun = b
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_CALENDAR")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_CALENDAR %q: %w", v, err)
		}
		cfg.CalendarEnabled = b
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_CALENDAR_PATH")); v != "" {
		cfg.CalendarPath = v
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_CALENDAR_LEAD")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_CALENDAR_LEAD %q: %w", v, err)
		}
		cfg.CalendarLead = Duration{Duration: d}
	}
	if v := strings.TrimSpace(os.Getenv("MINITOO_CALENDAR_POLL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid MINITOO_CALENDAR_POLL %q: %w", v, err)
		}
		cfg.CalendarPoll = Duration{Duration: d}
	}
	return nil
}

// Validate checks that configuration values are within protocol and runtime bounds.
func (c Config) Validate() error {
	if c.Channel < 1 || c.Channel > 30 {
		return fmt.Errorf("channel must be 1..30, got %d", c.Channel)
	}
	if c.SocketPath == "" {
		return errors.New("socket_path must not be empty")
	}
	if c.FrameCount < 1 || c.FrameCount > 32 {
		return fmt.Errorf("frame_count must be 1..32, got %d", c.FrameCount)
	}
	if c.SpeedMs < 40 || c.SpeedMs > 5000 {
		return fmt.Errorf("speed_ms must be 40..5000, got %d", c.SpeedMs)
	}
	if c.DoneTimeout.Duration < 0 {
		return fmt.Errorf("done_timeout must be >= 0, got %s", c.DoneTimeout.Duration)
	}
	if c.StaleTTL.Duration <= 0 {
		return fmt.Errorf("stale_ttl must be > 0, got %s", c.StaleTTL.Duration)
	}
	if c.Debounce.Duration < 0 {
		return fmt.Errorf("debounce must be >= 0, got %s", c.Debounce.Duration)
	}
	if c.CalendarLead.Duration <= 0 {
		return fmt.Errorf("calendar_lead must be > 0, got %s", c.CalendarLead.Duration)
	}
	if c.CalendarPoll.Duration <= 0 {
		return fmt.Errorf("calendar_poll must be > 0, got %s", c.CalendarPoll.Duration)
	}
	return nil
}
