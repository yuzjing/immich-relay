package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type AppConfig struct {
	Name       string `toml:"name"`
	Env        string `toml:"env"`
	Debug      bool   `toml:"debug"`
	DataDir    string `toml:"data_dir"`
	ToolsProxy string `toml:"tools_proxy"`
}

type ServerConfig struct {
	Listen         string `toml:"listen"`
	MetricsEnabled bool   `toml:"metrics_enabled"`
}

type LogConfig struct {
	Level  string `toml:"level"`
	Format string `toml:"format"`
}

type ImmichConfig struct {
	BaseURL     string `toml:"base_url"`
	ExternalURL string `toml:"external_url"`
	APIKey      string `toml:"api_key"`
}

type RelayConfig struct {
	QueuedTag        string `toml:"queued_tag"`
	SyncedTag        string `toml:"synced_tag"`
	SkipTag          string `toml:"skip_tag"`
	UnsupportedTag   string `toml:"unsupported_tag"`
	LimitMode        string `toml:"limit_mode"`
	MaxBatchGB       int64  `toml:"max_batch_gb"`
	MaxBatchCount    int    `toml:"max_batch_count"`
	LivePhotoMode    string `toml:"live_photo_mode"`
	IncludeLocked    bool   `toml:"include_locked"`
	BlockedExts      string `toml:"blocked_exts"`
	ExtAction        string `toml:"ext_action"` // skip | mark_unsupported
	RemuxEnabled     bool   `toml:"remux_enabled"`
	TranscodeEnabled bool   `toml:"transcode_enabled"`
	SinceDate        string `toml:"since_date"`
}

type WebDAVConfig struct {
	Prefix   string `toml:"prefix"`
	Username string `toml:"username"`
	Password string `toml:"password"`
}

type NotifyConfig struct {
	WebhookURL string `toml:"webhook_url"`
}

type UserAccountConfig struct {
	Slug           string `toml:"slug"`
	DisplayName    string `toml:"display_name"`
	ImmichAPIKey   string `toml:"immich_api_key"`
	WebDAVUser     string `toml:"webdav_user"`
	WebDAVPassword string `toml:"webdav_password"`
}

type Config struct {
	App    AppConfig           `toml:"app"`
	Server ServerConfig        `toml:"server"`
	Log    LogConfig           `toml:"log"`
	Immich ImmichConfig        `toml:"immich"`
	Relay  RelayConfig         `toml:"relay"`
	WebDAV WebDAVConfig        `toml:"webdav"`
	Notify NotifyConfig        `toml:"notify"`
	Users  []UserAccountConfig `toml:"users"`
}

func defaultConfig() Config {
	return Config{
		App:    AppConfig{Name: "immich-relay", Env: "production", DataDir: "/data"},
		Server: ServerConfig{Listen: ":8080", MetricsEnabled: false},
		Log:    LogConfig{Level: "info", Format: "text"},
		Immich: ImmichConfig{
			BaseURL:     "http://immich-pod:2283",
			ExternalURL: "https://immich.lab.528900.xyz",
		},
		Relay: RelayConfig{
			QueuedTag:        "gphotos-queued",
			SyncedTag:        "gphotos-synced",
			SkipTag:          "gphotos-skip",
			UnsupportedTag:   "gphotos-unsupported",
			LimitMode:        "size",
			MaxBatchGB:       50,
			MaxBatchCount:    5000,
			LivePhotoMode:    "still_only",
			IncludeLocked:    false,
			BlockedExts:      ".mov,.mkv,.avi,.webm,.dng,.cr2,.nef,.arw,.raf,.avif,.tiff",
			ExtAction:        "skip",
			RemuxEnabled:     false,
			TranscodeEnabled: false,
		},
		WebDAV: WebDAVConfig{Prefix: "/dav", Username: "pixel"},
	}
}

func Load(paths ...string) (*Config, error) {
	cfg := defaultConfig()

	configPath := strings.TrimSpace(os.Getenv("CONFIG_PATH"))
	if len(paths) > 0 && paths[0] != "" {
		configPath = paths[0]
	}
	if configPath == "" {
		configPath = "config.toml"
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("读取配置文件 %s 失败: %w", configPath, err)
		}
	} else if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析 TOML 失败: %w", err)
	}

	applyEnv(&cfg)

	cfg.Immich.BaseURL = strings.TrimRight(cfg.Immich.BaseURL, "/")
	cfg.Immich.ExternalURL = strings.TrimRight(cfg.Immich.ExternalURL, "/")
	if cfg.Immich.ExternalURL == "" {
		cfg.Immich.ExternalURL = cfg.Immich.BaseURL
	}

	if len(cfg.Users) == 0 {
		if cfg.Immich.APIKey == "" {
			return nil, errors.New("未配置 IMMICH_API_KEY 或 [[users]]")
		}
		cfg.Users = []UserAccountConfig{{
			Slug:           "default",
			ImmichAPIKey:   cfg.Immich.APIKey,
			WebDAVUser:     cfg.WebDAV.Username,
			WebDAVPassword: cfg.WebDAV.Password,
		}}
	} else {
		for i := range cfg.Users {
			if cfg.Users[i].Slug == "" {
				cfg.Users[i].Slug = fmt.Sprintf("user%d", i+1)
			}
			upper := strings.ToUpper(strings.ReplaceAll(cfg.Users[i].Slug, "-", "_"))
			if v := os.Getenv("RELAY_USER_" + upper + "_API_KEY"); v != "" {
				cfg.Users[i].ImmichAPIKey = v
			}
			if v := os.Getenv("RELAY_USER_" + upper + "_WEBDAV_PASSWORD"); v != "" {
				cfg.Users[i].WebDAVPassword = v
			}
			if cfg.Users[i].ImmichAPIKey == "" {
				return nil, fmt.Errorf("用户 %s 缺少 immich_api_key", cfg.Users[i].Slug)
			}
		}
	}

	if !strings.HasPrefix(cfg.WebDAV.Prefix, "/") {
		cfg.WebDAV.Prefix = "/" + cfg.WebDAV.Prefix
	}
	cfg.WebDAV.Prefix = strings.TrimRight(cfg.WebDAV.Prefix, "/")
	return &cfg, nil
}

func applyEnv(cfg *Config) {
	setStr := func(env string, dst *string) {
		if v := os.Getenv(env); v != "" {
			*dst = v
		}
	}
	setStr("APP_NAME", &cfg.App.Name)
	setStr("APP_ENV", &cfg.App.Env)
	setStr("DATA_DIR", &cfg.App.DataDir)
	setStr("LISTEN", &cfg.Server.Listen)
	setStr("LOG_LEVEL", &cfg.Log.Level)
	setStr("LOG_FORMAT", &cfg.Log.Format)
	setStr("IMMICH_URL", &cfg.Immich.BaseURL)
	setStr("IMMICH_EXTERNAL_URL", &cfg.Immich.ExternalURL)
	setStr("IMMICH_API_KEY", &cfg.Immich.APIKey)
	setStr("RELAY_QUEUED_TAG", &cfg.Relay.QueuedTag)
	setStr("RELAY_SYNCED_TAG", &cfg.Relay.SyncedTag)
	setStr("RELAY_SKIP_TAG", &cfg.Relay.SkipTag)
	setStr("RELAY_LIMIT_MODE", &cfg.Relay.LimitMode)
	setStr("RELAY_LIVE_PHOTO_MODE", &cfg.Relay.LivePhotoMode)
	setStr("RELAY_SINCE_DATE", &cfg.Relay.SinceDate)
	setStr("WEBDAV_PREFIX", &cfg.WebDAV.Prefix)
	setStr("WEBDAV_USER", &cfg.WebDAV.Username)
	setStr("WEBDAV_PASSWORD", &cfg.WebDAV.Password)
	setStr("NOTIFY_WEBHOOK_URL", &cfg.Notify.WebhookURL)

	if v := os.Getenv("APP_DEBUG"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.App.Debug = b
		}
	}
	if v := os.Getenv("METRICS_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Server.MetricsEnabled = b
		}
	}
	if v := os.Getenv("RELAY_INCLUDE_LOCKED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Relay.IncludeLocked = b
		}
	}
	if v := os.Getenv("RELAY_MAX_BATCH_GB"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			cfg.Relay.MaxBatchGB = n
		}
	}
	if v := os.Getenv("RELAY_MAX_BATCH_COUNT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Relay.MaxBatchCount = n
		}
	}

	setStr("TOOLS_PROXY", &cfg.App.ToolsProxy)
	setStr("RELAY_UNSUPPORTED_TAG", &cfg.Relay.UnsupportedTag)
	setStr("RELAY_BLOCKED_EXTS", &cfg.Relay.BlockedExts)
	setStr("RELAY_EXT_ACTION", &cfg.Relay.ExtAction)
	if v := os.Getenv("RELAY_REMUX_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Relay.RemuxEnabled = b
		}
	}
	if v := os.Getenv("RELAY_TRANSCODE_ENABLED"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Relay.TranscodeEnabled = b
		}
	}
}
