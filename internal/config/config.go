// Package config loads mcplens configuration with the precedence
// defaults < config file < MCPLENS_* environment < command-line flags.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/knadh/koanf/parsers/yaml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/providers/posflag"
	"github.com/knadh/koanf/v2"
	"github.com/spf13/pflag"
)

// LogConfig holds logging settings.
type LogConfig struct {
	Level  string
	Format string
}

// Config is the resolved mcplens configuration.
type Config struct {
	Log        LogConfig
	DataDir    string
	ConfigDir  string
	CacheDir   string
	ConfigFile string
	// RetentionDays deletes captured events older than this many days on
	// wrap startup; 0 keeps history forever.
	RetentionDays int
	// BudgetMonthlyUSD is the optional monthly spend budget shown in
	// the dashboard; 0 disables the budget view.
	BudgetMonthlyUSD float64
	// DetectMode: log-only (default), redact-in-logs, or block
	// (block enforcement wired in MVP 7; until then it redacts).
	DetectMode string
}

// flatConfig mirrors Config with flat koanf keys for unmarshalling.
type flatConfig struct {
	LogLevel         string  `koanf:"log.level"`
	LogFormat        string  `koanf:"log.format"`
	DataDir          string  `koanf:"data_dir"`
	ConfigDir        string  `koanf:"config_dir"`
	CacheDir         string  `koanf:"cache_dir"`
	ConfigFile       string  `koanf:"config_file"`
	RetentionDays    int     `koanf:"retention_days"`
	BudgetMonthlyUSD float64 `koanf:"budget_monthly_usd"`
	DetectMode       string  `koanf:"detect_mode"`
}

// Paths holds the OS-standard directories mcplens uses.
type Paths struct {
	DataDir   string
	ConfigDir string
	CacheDir  string
}

// DefaultPaths returns the OS-standard data, config and cache directories.
func DefaultPaths() (Paths, error) {
	configBase, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, fmt.Errorf("config: locate user config dir: %w", err)
	}
	cacheBase, err := os.UserCacheDir()
	if err != nil {
		return Paths{}, fmt.Errorf("config: locate user cache dir: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("config: locate home dir: %w", err)
	}
	return pathsFor(runtime.GOOS, home, configBase, cacheBase, os.Getenv), nil
}

func pathsFor(goos, home, configBase, cacheBase string, getenv func(string) string) Paths {
	configDir := filepath.Join(configBase, "mcplens")
	cacheDir := filepath.Join(cacheBase, "mcplens")
	dataDir := configDir
	switch goos {
	case "linux":
		if xdg := getenv("XDG_DATA_HOME"); xdg != "" {
			dataDir = filepath.Join(xdg, "mcplens")
		} else {
			dataDir = filepath.Join(home, ".local", "share", "mcplens")
		}
	case "windows":
		if local := getenv("LOCALAPPDATA"); local != "" {
			dataDir = filepath.Join(local, "mcplens")
		}
	}
	return Paths{DataDir: dataDir, ConfigDir: configDir, CacheDir: cacheDir}
}

// Load resolves configuration. configFile may be empty, in which case
// <config dir>/config.yaml is used when it exists. flags may be nil; when
// given, only flags the user actually set override lower-precedence sources.
func Load(configFile string, flags *pflag.FlagSet) (Config, error) {
	paths, err := DefaultPaths()
	if err != nil {
		return Config{}, err
	}
	return load(paths, configFile, flags, os.Getenv)
}

func load(paths Paths, configFile string, flags *pflag.FlagSet, getenv func(string) string) (Config, error) {
	k := koanf.New(".")

	defaults := map[string]any{
		"log.level":      "info",
		"log.format":     "text",
		"data_dir":       paths.DataDir,
		"config_dir":     paths.ConfigDir,
		"cache_dir":      paths.CacheDir,
		"retention_days": 0,
	}
	if err := k.Load(confmap.Provider(defaults, "."), nil); err != nil {
		return Config{}, fmt.Errorf("config: load defaults: %w", err)
	}

	resolvedFile, explicit, err := resolveConfigFile(paths, configFile, flags, getenv)
	if err != nil {
		return Config{}, err
	}
	if resolvedFile != "" {
		if err := k.Load(file.Provider(resolvedFile), yaml.Parser()); err != nil {
			if explicit {
				return Config{}, fmt.Errorf("config: load %s: %w", resolvedFile, err)
			}
			return Config{}, fmt.Errorf("config: load %s: %w", resolvedFile, err)
		}
	}

	envProvider := env.Provider(".", env.Opt{
		Prefix:        "MCPLENS_",
		TransformFunc: transformEnvKey,
		EnvironFunc: func() []string {
			// Only MCPLENS_* variables are relevant; returning the full
			// environment would also work because of the prefix, but an
			// explicit list keeps tests hermetic.
			var out []string
			for _, key := range []string{
				"MCPLENS_LOG_LEVEL", "MCPLENS_LOG_FORMAT",
				"MCPLENS_DATA_DIR", "MCPLENS_CONFIG_DIR", "MCPLENS_CACHE_DIR",
				"MCPLENS_RETENTION_DAYS",
			} {
				if v := getenv(key); v != "" {
					out = append(out, key+"="+v)
				}
			}
			return out
		},
	})
	if err := k.Load(envProvider, nil); err != nil {
		return Config{}, fmt.Errorf("config: load environment: %w", err)
	}

	if flags != nil {
		flagProvider := posflag.ProviderWithValue(flags, ".", k, transformFlag)
		if err := k.Load(flagProvider, nil); err != nil {
			return Config{}, fmt.Errorf("config: load flags: %w", err)
		}
	}

	var flat flatConfig
	if err := k.UnmarshalWithConf("", &flat, koanf.UnmarshalConf{FlatPaths: true}); err != nil {
		return Config{}, fmt.Errorf("config: decode: %w", err)
	}
	cfg := Config{
		Log:              LogConfig{Level: strings.ToLower(flat.LogLevel), Format: strings.ToLower(flat.LogFormat)},
		DataDir:          flat.DataDir,
		ConfigDir:        flat.ConfigDir,
		CacheDir:         flat.CacheDir,
		ConfigFile:       resolvedFile,
		RetentionDays:    flat.RetentionDays,
		BudgetMonthlyUSD: flat.BudgetMonthlyUSD,
		DetectMode:       flat.DetectMode,
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func resolveConfigFile(paths Paths, configFile string, flags *pflag.FlagSet, getenv func(string) string) (string, bool, error) {
	if flags != nil {
		if f := flags.Lookup("config"); f != nil && f.Changed {
			configFile = f.Value.String()
		}
	}
	if configFile == "" {
		configFile = getenv("MCPLENS_CONFIG")
	}
	if configFile != "" {
		if _, err := os.Stat(configFile); err != nil {
			return "", true, fmt.Errorf("config: config file %s: %w", configFile, err)
		}
		return configFile, true, nil
	}
	candidate := filepath.Join(paths.ConfigDir, "config.yaml")
	if _, err := os.Stat(candidate); err == nil {
		return candidate, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, fmt.Errorf("config: stat %s: %w", candidate, err)
	}
	return "", false, nil
}

// transformEnvKey maps MCPLENS_LOG_LEVEL to log.level and keeps the
// directory keys flat (MCPLENS_DATA_DIR to data_dir).
func transformEnvKey(key, value string) (string, any) {
	name := strings.ToLower(strings.TrimPrefix(key, "MCPLENS_"))
	switch name {
	case "log_level":
		return "log.level", value
	case "log_format":
		return "log.format", value
	default:
		return name, value
	}
}

// transformFlag maps CLI flag names to koanf keys; "" omits the flag.
func transformFlag(key string, value string) (string, any) {
	switch key {
	case "log-level":
		return "log.level", value
	case "log-format":
		return "log.format", value
	case "data-dir":
		return "data_dir", value
	default:
		return "", nil
	}
}

func (c Config) validate() error {
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("config: invalid log level %q (want debug, info, warn or error)", c.Log.Level)
	}
	switch c.Log.Format {
	case "text", "json":
	default:
		return fmt.Errorf("config: invalid log format %q (want text or json)", c.Log.Format)
	}
	if c.DataDir == "" {
		return errors.New("config: data_dir must not be empty")
	}
	if c.ConfigDir == "" {
		return errors.New("config: config_dir must not be empty")
	}
	if c.CacheDir == "" {
		return errors.New("config: cache_dir must not be empty")
	}
	switch c.DetectMode {
	case "", "log-only", "redact-in-logs", "block":
	default:
		return errors.New("config: detect_mode must be log-only, redact-in-logs or block")
	}
	if c.BudgetMonthlyUSD < 0 {
		return errors.New("config: budget_monthly_usd must not be negative")
	}
	if c.RetentionDays < 0 {
		return errors.New("config: retention_days must not be negative")
	}
	return nil
}
