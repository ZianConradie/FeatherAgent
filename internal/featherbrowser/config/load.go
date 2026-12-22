package config

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Overrides represents request/CLI-level configuration values. A nil field is
// not overridden. Non-nil values take precedence over environment, file and
// built-in defaults.
type Overrides struct {
	NetworkTimeout              *time.Duration
	NetworkMaxResponseBytes     *int64
	NetworkMaxDecompressedBytes *int64
	NetworkMaxRedirects         *int
	NetworkMaxConcurrent        *int
	Offline                     *bool
	AllowPrivateNetwork         *bool
	TLSCAFile                   *string
	SearchDepth                 *string
	SearchMaxResults            *int
	SearchMode                  *string
	SearchCategory              *string
	ExtractFormat               *string
	ExtractMaxChars             *int
	CacheEnabled                *bool
	CacheTTL                    *time.Duration
	CacheDir                    *string
	BrowserEngine               *string
	BrowserHeadless             *bool
	LoggingLevel                *string
}

// LoadOptions controls where configuration values come from. Paths and
// environment lookup are explicit so tests remain deterministic and isolated.
type LoadOptions struct {
	// ConfigFile is the highest-priority source for the configuration file
	// location (normally the CLI --config flag). If empty, the
	// FEATHERBROWSER_CONFIG environment variable is consulted. If both are
	// empty, no configuration file is loaded and defaults are used.
	ConfigFile string

	// Overrides contains request/CLI-level values.
	Overrides Overrides

	// Getenv is used for environment overrides and FEATHERBROWSER_CONFIG.
	// If nil, os.LookupEnv is used.
	Getenv func(string) (string, bool)
}

// Load builds configuration with approved precedence:
// request/CLI > environment > configuration file > built-in defaults.
func Load(opts LoadOptions) (Config, error) {
	cfg := Default()
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.LookupEnv
	}

	filePath := opts.ConfigFile
	if filePath == "" {
		if value, ok := getenv("FEATHERBROWSER_CONFIG"); ok {
			filePath = value
		}
	}
	if filePath != "" {
		data, err := readBoundedFile(filePath, MaxConfigFileBytes)
		if err != nil {
			return Config{}, err
		}
		if err := decodeTOML(data, &cfg); err != nil {
			return Config{}, err
		}
	}

	if err := applyEnvironment(&cfg, getenv); err != nil {
		return Config{}, err
	}
	applyOverrides(&cfg, opts.Overrides)

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// ParseTOML validates and decodes TOML into the default configuration. It is
// primarily used by tests and fuzz targets; callers normally use Load.
func ParseTOML(data []byte) (Config, error) {
	cfg := Default()
	if err := decodeTOML(data, &cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func decodeTOML(data []byte, cfg *Config) error {
	md, err := toml.Decode(string(data), cfg)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, key := range undecoded {
			keys = append(keys, key.String())
		}
		return fmt.Errorf("%w: %s", ErrUnknownConfig, strings.Join(keys, ", "))
	}
	return nil
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfigRead, err)
	}
	defer f.Close()

	// Read at most maxBytes+1 to detect an oversized file without loading it.
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrConfigRead, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: maximum %d bytes", ErrConfigTooLarge, maxBytes)
	}
	return data, nil
}

func applyEnvironment(cfg *Config, getenv func(string) (string, bool)) error {
	type envSetter struct {
		name  string
		apply func(value string) error
	}

	setters := []envSetter{
		{"FEATHERBROWSER_NETWORK_TIMEOUT", func(v string) error {
			d, err := parseDurationEnv(v)
			if err != nil {
				return err
			}
			cfg.Network.Timeout = Duration(d)
			return nil
		}},
		{"FEATHERBROWSER_NETWORK_MAX_RESPONSE_BYTES", func(v string) error {
			n, err := parseInt64Env(v)
			if err != nil {
				return err
			}
			cfg.Network.MaxResponseBytes = n
			return nil
		}},
		{"FEATHERBROWSER_NETWORK_MAX_DECOMPRESSED_BYTES", func(v string) error {
			n, err := parseInt64Env(v)
			if err != nil {
				return err
			}
			cfg.Network.MaxDecompressedBytes = n
			return nil
		}},
		{"FEATHERBROWSER_NETWORK_MAX_REDIRECTS", func(v string) error {
			n, err := parseIntEnv(v)
			if err != nil {
				return err
			}
			cfg.Network.MaxRedirects = n
			return nil
		}},
		{"FEATHERBROWSER_NETWORK_MAX_CONCURRENT", func(v string) error {
			n, err := parseIntEnv(v)
			if err != nil {
				return err
			}
			cfg.Network.MaxConcurrent = n
			return nil
		}},
		{"FEATHERBROWSER_SECURITY_OFFLINE", func(v string) error {
			b, err := parseBoolEnv(v)
			if err != nil {
				return err
			}
			cfg.Security.Offline = b
			return nil
		}},
		{"FEATHERBROWSER_SECURITY_ALLOW_PRIVATE_NETWORK", func(v string) error {
			b, err := parseBoolEnv(v)
			if err != nil {
				return err
			}
			cfg.Security.AllowPrivateNetwork = b
			return nil
		}},
		{"FEATHERBROWSER_SECURITY_TLS_CA_FILE", func(v string) error {
			cfg.Security.TLSCAFile = v
			return nil
		}},
		{"FEATHERBROWSER_SEARCH_DEPTH", func(v string) error {
			cfg.Search.Depth = v
			return nil
		}},
		{"FEATHERBROWSER_SEARCH_MAX_RESULTS", func(v string) error {
			n, err := parseIntEnv(v)
			if err != nil {
				return err
			}
			cfg.Search.MaxResults = n
			return nil
		}},
		{"FEATHERBROWSER_SEARCH_MODE", func(v string) error {
			cfg.Search.Mode = strings.TrimSpace(v)
			return nil
		}},
		{"FEATHERBROWSER_SEARCH_CATEGORY", func(v string) error {
			cfg.Search.Category = strings.TrimSpace(v)
			return nil
		}},
		{"FEATHERBROWSER_EXTRACT_FORMAT", func(v string) error {
			cfg.Extract.Format = v
			return nil
		}},
		{"FEATHERBROWSER_EXTRACT_MAX_CHARS", func(v string) error {
			n, err := parseIntEnv(v)
			if err != nil {
				return err
			}
			cfg.Extract.MaxChars = n
			return nil
		}},
		{"FEATHERBROWSER_CACHE_ENABLED", func(v string) error {
			b, err := parseBoolEnv(v)
			if err != nil {
				return err
			}
			cfg.Cache.Enabled = b
			return nil
		}},
		{"FEATHERBROWSER_CACHE_TTL", func(v string) error {
			d, err := parseDurationEnv(v)
			if err != nil {
				return err
			}
			cfg.Cache.TTL = Duration(d)
			return nil
		}},
		{"FEATHERBROWSER_CACHE_MODE", func(v string) error { cfg.Cache.Mode = v; return nil }},
		{"FEATHERBROWSER_CACHE_DIR", func(v string) error {
			cfg.Cache.Dir = v
			return nil
		}},
		{"FEATHERBROWSER_BROWSER_ENGINE", func(v string) error {
			cfg.Browser.Engine = v
			return nil
		}},
		{"FEATHERBROWSER_BROWSER_HEADLESS", func(v string) error {
			b, err := parseBoolEnv(v)
			if err != nil {
				return err
			}
			cfg.Browser.Headless = b
			return nil
		}},
		{"FEATHERBROWSER_LOGGING_LEVEL", func(v string) error {
			cfg.Logging.Level = v
			return nil
		}},
	}

	for _, setter := range setters {
		value, ok := getenv(setter.name)
		if !ok {
			continue
		}
		if err := setter.apply(value); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrInvalidConfig, setter.name, err)
		}
	}
	return nil
}

func applyOverrides(cfg *Config, o Overrides) {
	if o.NetworkTimeout != nil {
		cfg.Network.Timeout = Duration(*o.NetworkTimeout)
	}
	if o.NetworkMaxResponseBytes != nil {
		cfg.Network.MaxResponseBytes = *o.NetworkMaxResponseBytes
	}
	if o.NetworkMaxDecompressedBytes != nil {
		cfg.Network.MaxDecompressedBytes = *o.NetworkMaxDecompressedBytes
	}
	if o.NetworkMaxRedirects != nil {
		cfg.Network.MaxRedirects = *o.NetworkMaxRedirects
	}
	if o.NetworkMaxConcurrent != nil {
		cfg.Network.MaxConcurrent = *o.NetworkMaxConcurrent
	}
	if o.Offline != nil {
		cfg.Security.Offline = *o.Offline
	}
	if o.AllowPrivateNetwork != nil {
		cfg.Security.AllowPrivateNetwork = *o.AllowPrivateNetwork
	}
	if o.TLSCAFile != nil {
		cfg.Security.TLSCAFile = *o.TLSCAFile
	}
	if o.SearchDepth != nil {
		cfg.Search.Depth = *o.SearchDepth
	}
	if o.SearchMaxResults != nil {
		cfg.Search.MaxResults = *o.SearchMaxResults
	}
	if o.SearchMode != nil {
		cfg.Search.Mode = *o.SearchMode
	}
	if o.SearchCategory != nil {
		cfg.Search.Category = *o.SearchCategory
	}
	if o.ExtractFormat != nil {
		cfg.Extract.Format = *o.ExtractFormat
	}
	if o.ExtractMaxChars != nil {
		cfg.Extract.MaxChars = *o.ExtractMaxChars
	}
	if o.CacheEnabled != nil {
		cfg.Cache.Enabled = *o.CacheEnabled
	}
	if o.CacheTTL != nil {
		cfg.Cache.TTL = Duration(*o.CacheTTL)
	}
	if o.CacheDir != nil {
		cfg.Cache.Dir = *o.CacheDir
	}
	if o.BrowserEngine != nil {
		cfg.Browser.Engine = *o.BrowserEngine
	}
	if o.BrowserHeadless != nil {
		cfg.Browser.Headless = *o.BrowserHeadless
	}
	if o.LoggingLevel != nil {
		cfg.Logging.Level = *o.LoggingLevel
	}
}

func parseDurationEnv(value string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return 0, err
	}
	return d, nil
}

func parseInt64Env(value string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(value), 10, 64)
}

func parseIntEnv(value string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, err
	}
	return n, nil
}

func parseBoolEnv(value string) (bool, error) {
	return strconv.ParseBool(strings.TrimSpace(value))
}
