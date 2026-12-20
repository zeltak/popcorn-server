package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type Seerr struct {
	URL    string `json:"-" toml:"url"`
	APIKey string `json:"-" toml:"apiKey"`
}

func (s Seerr) Enabled() bool { return s.URL != "" && s.APIKey != "" }

type Config struct {
	ConfigPath          string          `json:"-" toml:"-"`
	Listen              string          `json:"listen" toml:"listen"`
	CaramelCompatListen []string        `json:"caramelCompatListen,omitempty" toml:"caramelCompatListen"`
	LogLevel            string          `json:"logLevel" toml:"logLevel"`
	DatabasePath        string          `json:"databasePath" toml:"databasePath"`
	ActorsDir           string          `json:"actorsDir" toml:"actorsDir"`
	NFOLanguage         string          `json:"nfoLanguage" toml:"nfoLanguage"`
	NFOFallbackLanguage string          `json:"nfoFallbackLanguage" toml:"nfoFallbackLanguage"`
	Libraries           []Library       `json:"libraries" toml:"libraries"`
	FFmpegPath        string          `json:"ffmpegPath" toml:"ffmpegPath"`
	FFprobePath       string          `json:"ffprobePath" toml:"ffprobePath"`
	YtDlpPath         string          `json:"ytDlpPath" toml:"ytDlpPath"`
	YtDlpCookiesPath  string          `json:"ytDlpCookiesPath" toml:"ytDlpCookiesPath"`
	// AlassPath enables re-timing downloaded subtitles to the video's speech
	// with alass (github.com/kaegi/alass). Empty: subtitles are saved as is.
	AlassPath         string          `json:"-" toml:"alassPath"`
	DownloadTrailers  bool            `json:"downloadTrailers" toml:"downloadTrailers"`
	DownloadThemes    bool            `json:"downloadThemes" toml:"downloadThemes"`
	HWAccel           string          `json:"hwAccel" toml:"hwAccel"`
	HWDevice          string          `json:"hwDevice" toml:"hwDevice"`
	Seerr               Seerr           `json:"-" toml:"seerr"`
	TraktClientID     string          `json:"traktClientId" toml:"traktClientId"`
	TraktClientSecret string          `json:"traktClientSecret" toml:"traktClientSecret"`
	TraktAPIURL       string          `json:"traktApiUrl" toml:"traktApiUrl"`
	TMDbAPIKey        string          `json:"tmdbApiKey" toml:"tmdbApiKey"`
	TMDbReadToken     string          `json:"tmdbReadAccessToken" toml:"tmdbReadAccessToken"`
	FanartAPIKey      string          `json:"fanartApiKey" toml:"fanartApiKey"`
	OMDbAPIKey        string          `json:"omdbApiKey" toml:"omdbApiKey"`
	TVDbAPIKey        string          `json:"tvdbApiKey" toml:"tvdbApiKey"`
	ScanOnStart       bool            `json:"scanOnStart" toml:"scanOnStart"`
	AutoScan          bool            `json:"autoScan" toml:"autoScan"`
	FillNewTitles     bool            `json:"fillNewTitles" toml:"fillNewTitles"`
	AppUpdate         AppUpdate       `json:"appUpdate" toml:"appUpdate"`
	AutoScanInterval  time.Duration   `json:"-"`
	ScanTimeout       time.Duration   `json:"-"`
	ReconcileInterval time.Duration   `json:"-"`
	EnvOverrides      map[string]bool `json:"-" toml:"-"`

	OpenSubtitles OpenSubtitles `json:"-" toml:"openSubtitles"`
	WatchLog      WatchLog      `json:"-" toml:"watchLog"`
}

// Clone returns a deep copy of Config safe for concurrent readers.
func (c Config) Clone() Config {
	out := c
	out.CaramelCompatListen = append([]string(nil), c.CaramelCompatListen...)
	if c.Libraries != nil {
		out.Libraries = append([]Library(nil), c.Libraries...)
	}
	if c.EnvOverrides != nil {
		out.EnvOverrides = make(map[string]bool, len(c.EnvOverrides))
		for k, v := range c.EnvOverrides {
			out.EnvOverrides[k] = v
		}
	}
	return out
}

// EffectiveActorsDir returns the configured shared actor portrait directory
// (expanding leading ~/), or falls back to an "actors" folder next to the DB.
func (c Config) EffectiveActorsDir() string {
	p := strings.TrimSpace(c.ActorsDir)
	if p != "" {
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				p = filepath.Join(home, p[2:])
			}
		}
		return filepath.Clean(p)
	}
	if db := strings.TrimSpace(c.DatabasePath); db != "" && db != ":memory:" {
		return filepath.Join(filepath.Dir(db), "actors")
	}
	return ""
}

type Library struct {
	PauseNFOExports bool `json:"pauseNfoExports,omitempty" toml:"pauseNfoExports"`
	ID   string `json:"id" toml:"id"`
	Name string `json:"name" toml:"name"`
	Path string `json:"path" toml:"path"`
	Type string `json:"type" toml:"type"`
}

type AppUpdate struct {
	TVAPKPath             string `json:"tvApkPath" toml:"tvApkPath"`
	TVVersionCode         int    `json:"tvVersionCode" toml:"tvVersionCode"`
	TVVersionName         string `json:"tvVersionName" toml:"tvVersionName"`
	TVReleaseNotes        string `json:"tvReleaseNotes" toml:"tvReleaseNotes"`
	CompanionAPKPath      string `json:"companionApkPath" toml:"companionApkPath"`
	CompanionVersionCode  int    `json:"companionVersionCode" toml:"companionVersionCode"`
	CompanionVersionName  string `json:"companionVersionName" toml:"companionVersionName"`
	CompanionReleaseNotes string `json:"companionReleaseNotes" toml:"companionReleaseNotes"`
}

type serverSection struct {
	Listen              string  `json:"listen" toml:"listen"`
	CaramelCompatListen []string `json:"caramelCompatListen,omitempty" toml:"caramelCompatListen"`
	LogLevel            string  `json:"logLevel" toml:"logLevel"`
	DatabasePath        string  `json:"databasePath" toml:"databasePath"`
	ActorsDir           string  `json:"actorsDir" toml:"actorsDir"`
	NFOLanguage         string  `json:"nfoLanguage" toml:"nfoLanguage"`
	NFOFallbackLanguage *string `json:"nfoFallbackLanguage" toml:"nfoFallbackLanguage"`
}

type transcodeSection struct {
	FFmpegPath       string `json:"ffmpegPath" toml:"ffmpegPath"`
	FFprobePath      string `json:"ffprobePath" toml:"ffprobePath"`
	YtDlpPath        string `json:"ytDlpPath" toml:"ytDlpPath"`
	YtDlpCookiesPath string `json:"ytDlpCookiesPath" toml:"ytDlpCookiesPath"`
	AlassPath        string `json:"alassPath" toml:"alassPath"`
	DownloadTrailers *bool  `json:"downloadTrailers" toml:"downloadTrailers"`
	DownloadThemes   *bool  `json:"downloadThemes" toml:"downloadThemes"`
	HWAccel          string `json:"hwAccel" toml:"hwAccel"`
	HWDevice         string `json:"hwDevice" toml:"hwDevice"`
}

type scannerSection struct {
	ScanOnStart       *bool  `json:"scanOnStart" toml:"scanOnStart"`
	AutoScan          *bool  `json:"autoScan" toml:"autoScan"`
	FillNewTitles     *bool  `json:"fillNewTitles" toml:"fillNewTitles"`
	AutoScanInterval  string `json:"autoScanInterval" toml:"autoScanInterval"`
	ScanTimeout       string `json:"scanTimeout" toml:"scanTimeout"`
	ReconcileInterval string `json:"reconcileInterval" toml:"reconcileInterval"`
}

type integrationsSection struct {
	Seerr             Seerr  `json:"-" toml:"seerr"`
	TraktClientID     string `json:"traktClientId" toml:"traktClientId"`
	TraktClientSecret string `json:"traktClientSecret" toml:"traktClientSecret"`
	TraktAPIURL       string `json:"traktApiUrl" toml:"traktApiUrl"`
	TMDbAPIKey        string `json:"tmdbApiKey" toml:"tmdbApiKey"`
	TMDbReadToken     string `json:"tmdbReadAccessToken" toml:"tmdbReadAccessToken"`
	FanartAPIKey      string `json:"fanartApiKey" toml:"fanartApiKey"`
	OMDbAPIKey        string `json:"omdbApiKey" toml:"omdbApiKey"`
	TVDbAPIKey        string `json:"tvdbApiKey" toml:"tvdbApiKey"`

	OpenSubtitles OpenSubtitles `json:"-" toml:"openSubtitles"`
}

type diskConfig struct {
	// Sectioned TOML format (preferred)
	Server       serverSection       `json:"server" toml:"server"`
	Transcode    transcodeSection    `json:"transcode" toml:"transcode"`
	Scanner      scannerSection      `json:"scanner" toml:"scanner"`
	Integrations integrationsSection `json:"integrations" toml:"integrations"`

	// Legacy flat format (kept for full backwards compatibility)
	Listen              string    `json:"listen" toml:"listen"`
	LogLevel            string    `json:"logLevel" toml:"logLevel"`
	DatabasePath        string    `json:"databasePath" toml:"databasePath"`
	ActorsDir           string    `json:"actorsDir" toml:"actorsDir"`
	NFOLanguage         string    `json:"nfoLanguage" toml:"nfoLanguage"`
	NFOFallbackLanguage *string   `json:"nfoFallbackLanguage" toml:"nfoFallbackLanguage"`
	Libraries           []Library `json:"libraries" toml:"libraries"`
	FFmpegPath        string    `json:"ffmpegPath" toml:"ffmpegPath"`
	FFprobePath       string    `json:"ffprobePath" toml:"ffprobePath"`
	YtDlpPath         string    `json:"ytDlpPath" toml:"ytDlpPath"`
	YtDlpCookiesPath  string    `json:"ytDlpCookiesPath" toml:"ytDlpCookiesPath"`
	DownloadTrailers  *bool     `json:"downloadTrailers" toml:"downloadTrailers"`
	DownloadThemes    *bool     `json:"downloadThemes" toml:"downloadThemes"`
	HWAccel           string    `json:"hwAccel" toml:"hwAccel"`
	HWDevice          string    `json:"hwDevice" toml:"hwDevice"`
	Seerr               Seerr     `json:"-" toml:"seerr"`
	TraktClientID     string    `json:"traktClientId" toml:"traktClientId"`
	TraktClientSecret string    `json:"traktClientSecret" toml:"traktClientSecret"`
	TraktAPIURL       string    `json:"traktApiUrl" toml:"traktApiUrl"`
	TMDbAPIKey        string    `json:"tmdbApiKey" toml:"tmdbApiKey"`
	TMDbReadToken     string    `json:"tmdbReadAccessToken" toml:"tmdbReadAccessToken"`
	FanartAPIKey      string    `json:"fanartApiKey" toml:"fanartApiKey"`
	OMDbAPIKey        string    `json:"omdbApiKey" toml:"omdbApiKey"`
	TVDbAPIKey        string    `json:"tvdbApiKey" toml:"tvdbApiKey"`
	ScanOnStart       *bool     `json:"scanOnStart" toml:"scanOnStart"`
	AutoScan          *bool     `json:"autoScan" toml:"autoScan"`
	AppUpdate         AppUpdate `json:"appUpdate" toml:"appUpdate"`
	AutoScanInterval  string    `json:"autoScanInterval" toml:"autoScanInterval"`
	ScanTimeout       string    `json:"scanTimeout" toml:"scanTimeout"`
	ReconcileInterval string    `json:"reconcileInterval" toml:"reconcileInterval"`

	OpenSubtitles OpenSubtitles `json:"-" toml:"openSubtitles"`
	WatchLog      WatchLog      `json:"-" toml:"watchLog"`
}

func Load(path string) (Config, error) {
	cfg := defaults()
	if path == "" {
		path = os.Getenv("POPCORN_CONFIG")
	}
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			cfg.ConfigPath = abs
		} else {
			cfg.ConfigPath = path
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return Config{}, err
		}
		var raw diskConfig
		if err := decodeDiskConfig(path, b, &raw); err != nil {
			return Config{}, err
		}
		if err := merge(&cfg, raw); err != nil {
			return Config{}, err
		}
	}
	if err := applyEnv(&cfg); err != nil {
		return Config{}, err
	}
	Normalize(&cfg)
	if err := Validate(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func decodeDiskConfig(path string, b []byte, raw *diskConfig) error {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".toml":
		if err := toml.Unmarshal(b, raw); err != nil {
			return fmt.Errorf("parse TOML config: %w", err)
		}
	default:
		if err := json.Unmarshal(b, raw); err != nil {
			return fmt.Errorf("parse JSON config: %w", err)
		}
	}
	return nil
}

func defaults() Config {
	dataDir := os.Getenv("XDG_DATA_HOME")
	if dataDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dataDir = filepath.Join(home, ".local", "share")
		}
	}
	if dataDir == "" {
		dataDir = "."
	}
	return Config{
		Listen:              ":8097",
		LogLevel:            "info",
		DatabasePath:        filepath.Join(dataDir, "popcorn", "popcorn.db"),
		NFOLanguage:         "de-DE",
		NFOFallbackLanguage: "en-US",
		DownloadTrailers:    true,
		DownloadThemes:    true,
		FFmpegPath:        "ffmpeg",
		FFprobePath:       "ffprobe",
		YtDlpPath:         "yt-dlp",
		HWAccel:           "auto",
		HWDevice:          "/dev/dri/renderD128",
		TraktAPIURL:       "https://api.trakt.tv",
		ScanOnStart:       false,
		AutoScan:          false,
		AutoScanInterval:  6 * time.Hour,
		ScanTimeout:       2 * time.Hour,
		ReconcileInterval: time.Hour,
		EnvOverrides:      map[string]bool{},
	}
}

func merge(cfg *Config, raw diskConfig) error {
	// Flat legacy values first, then sectioned values override them if both are set.
	if raw.Listen != "" {
		cfg.Listen = raw.Listen
	}
	if raw.Server.Listen != "" {
		cfg.Listen = raw.Server.Listen
	}
	cfg.CaramelCompatListen = raw.Server.CaramelCompatListen
	if raw.LogLevel != "" {
		cfg.LogLevel = raw.LogLevel
	}
	if raw.Server.LogLevel != "" {
		cfg.LogLevel = raw.Server.LogLevel
	}
	if raw.DatabasePath != "" {
		cfg.DatabasePath = raw.DatabasePath
	}
	if raw.Server.DatabasePath != "" {
		cfg.DatabasePath = raw.Server.DatabasePath
	}
	if raw.ActorsDir != "" {
		cfg.ActorsDir = raw.ActorsDir
	}
	if raw.Server.ActorsDir != "" {
		cfg.ActorsDir = raw.Server.ActorsDir
	}
	if raw.NFOLanguage != "" {
		cfg.NFOLanguage = raw.NFOLanguage
	}
	if raw.Server.NFOLanguage != "" {
		cfg.NFOLanguage = raw.Server.NFOLanguage
	}
	if raw.NFOFallbackLanguage != nil {
		cfg.NFOFallbackLanguage = *raw.NFOFallbackLanguage
	}
	if raw.Server.NFOFallbackLanguage != nil {
		cfg.NFOFallbackLanguage = *raw.Server.NFOFallbackLanguage
	}
	if raw.Libraries != nil {
		cfg.Libraries = raw.Libraries
	}
	if raw.FFmpegPath != "" {
		cfg.FFmpegPath = raw.FFmpegPath
	}
	if raw.Transcode.FFmpegPath != "" {
		cfg.FFmpegPath = raw.Transcode.FFmpegPath
	}
	if raw.FFprobePath != "" {
		cfg.FFprobePath = raw.FFprobePath
	}
	if raw.Transcode.FFprobePath != "" {
		cfg.FFprobePath = raw.Transcode.FFprobePath
	}
	if raw.YtDlpPath != "" {
		cfg.YtDlpPath = raw.YtDlpPath
	}
	if raw.Transcode.YtDlpPath != "" {
		cfg.YtDlpPath = raw.Transcode.YtDlpPath
	}
	if raw.YtDlpCookiesPath != "" {
		cfg.YtDlpCookiesPath = raw.YtDlpCookiesPath
	}
	cfg.AlassPath = strings.TrimSpace(raw.Transcode.AlassPath)
	if raw.Transcode.YtDlpCookiesPath != "" {
		cfg.YtDlpCookiesPath = raw.Transcode.YtDlpCookiesPath
	}
	if raw.DownloadTrailers != nil {
		cfg.DownloadTrailers = *raw.DownloadTrailers
	}
	if raw.Transcode.DownloadTrailers != nil {
		cfg.DownloadTrailers = *raw.Transcode.DownloadTrailers
	}
	if raw.DownloadThemes != nil {
		cfg.DownloadThemes = *raw.DownloadThemes
	}
	if raw.Transcode.DownloadThemes != nil {
		cfg.DownloadThemes = *raw.Transcode.DownloadThemes
	}
	if raw.HWAccel != "" {
		cfg.HWAccel = raw.HWAccel
	}
	if raw.Transcode.HWAccel != "" {
		cfg.HWAccel = raw.Transcode.HWAccel
	}
	if raw.HWDevice != "" {
		cfg.HWDevice = raw.HWDevice
	}
	if raw.Transcode.HWDevice != "" {
		cfg.HWDevice = raw.Transcode.HWDevice
	}
	cfg.Seerr = raw.Seerr
	if raw.Integrations.Seerr != (Seerr{}) {
		cfg.Seerr = raw.Integrations.Seerr
	}
	if raw.TraktClientID != "" {
		cfg.TraktClientID = raw.TraktClientID
	}
	if raw.Integrations.TraktClientID != "" {
		cfg.TraktClientID = raw.Integrations.TraktClientID
	}
	if raw.TraktClientSecret != "" {
		cfg.TraktClientSecret = raw.TraktClientSecret
	}
	if raw.Integrations.TraktClientSecret != "" {
		cfg.TraktClientSecret = raw.Integrations.TraktClientSecret
	}
	if raw.TraktAPIURL != "" {
		cfg.TraktAPIURL = raw.TraktAPIURL
	}
	if raw.Integrations.TraktAPIURL != "" {
		cfg.TraktAPIURL = raw.Integrations.TraktAPIURL
	}
	if raw.TMDbAPIKey != "" {
		cfg.TMDbAPIKey = raw.TMDbAPIKey
	}
	if raw.Integrations.TMDbAPIKey != "" {
		cfg.TMDbAPIKey = raw.Integrations.TMDbAPIKey
	}
	if raw.TMDbReadToken != "" {
		cfg.TMDbReadToken = raw.TMDbReadToken
	}
	if raw.Integrations.TMDbReadToken != "" {
		cfg.TMDbReadToken = raw.Integrations.TMDbReadToken
	}
	if raw.FanartAPIKey != "" {
		cfg.FanartAPIKey = raw.FanartAPIKey
	}
	if raw.Integrations.FanartAPIKey != "" {
		cfg.FanartAPIKey = raw.Integrations.FanartAPIKey
	}
	if raw.OMDbAPIKey != "" {
		cfg.OMDbAPIKey = raw.OMDbAPIKey
	}
	if raw.Integrations.OMDbAPIKey != "" {
		cfg.OMDbAPIKey = raw.Integrations.OMDbAPIKey
	}
	if raw.TVDbAPIKey != "" {
		cfg.TVDbAPIKey = raw.TVDbAPIKey
	}
	if raw.Integrations.TVDbAPIKey != "" {
		cfg.TVDbAPIKey = raw.Integrations.TVDbAPIKey
	}
	cfg.OpenSubtitles = raw.OpenSubtitles
	cfg.WatchLog = raw.WatchLog
	if raw.Integrations.OpenSubtitles.Enabled() {
		cfg.OpenSubtitles = raw.Integrations.OpenSubtitles
	}
	if raw.ScanOnStart != nil {
		cfg.ScanOnStart = *raw.ScanOnStart
	}
	if raw.Scanner.ScanOnStart != nil {
		cfg.ScanOnStart = *raw.Scanner.ScanOnStart
	}
	if raw.AutoScan != nil {
		cfg.AutoScan = *raw.AutoScan
	}
	if raw.Scanner.AutoScan != nil {
		cfg.AutoScan = *raw.Scanner.AutoScan
	}
	if raw.Scanner.FillNewTitles != nil {
		cfg.FillNewTitles = *raw.Scanner.FillNewTitles
	}
	if raw.AppUpdate.TVAPKPath != "" {
		cfg.AppUpdate.TVAPKPath = raw.AppUpdate.TVAPKPath
	}
	if raw.AppUpdate.TVVersionCode != 0 {
		cfg.AppUpdate.TVVersionCode = raw.AppUpdate.TVVersionCode
	}
	if raw.AppUpdate.TVVersionName != "" {
		cfg.AppUpdate.TVVersionName = raw.AppUpdate.TVVersionName
	}
	if raw.AppUpdate.TVReleaseNotes != "" {
		cfg.AppUpdate.TVReleaseNotes = raw.AppUpdate.TVReleaseNotes
	}
	if raw.AppUpdate.CompanionAPKPath != "" {
		cfg.AppUpdate.CompanionAPKPath = raw.AppUpdate.CompanionAPKPath
	}
	if raw.AppUpdate.CompanionVersionCode != 0 {
		cfg.AppUpdate.CompanionVersionCode = raw.AppUpdate.CompanionVersionCode
	}
	if raw.AppUpdate.CompanionVersionName != "" {
		cfg.AppUpdate.CompanionVersionName = raw.AppUpdate.CompanionVersionName
	}
	if raw.AppUpdate.CompanionReleaseNotes != "" {
		cfg.AppUpdate.CompanionReleaseNotes = raw.AppUpdate.CompanionReleaseNotes
	}

	autoScanInterval := raw.AutoScanInterval
	if raw.Scanner.AutoScanInterval != "" {
		autoScanInterval = raw.Scanner.AutoScanInterval
	}
	if autoScanInterval != "" {
		d, err := time.ParseDuration(autoScanInterval)
		if err != nil {
			return fmt.Errorf("invalid autoScanInterval %q: %w", autoScanInterval, err)
		}
		cfg.AutoScanInterval = d
	}

	scanTimeout := raw.ScanTimeout
	if raw.Scanner.ScanTimeout != "" {
		scanTimeout = raw.Scanner.ScanTimeout
	}
	if scanTimeout != "" {
		d, err := time.ParseDuration(scanTimeout)
		if err != nil {
			return fmt.Errorf("invalid scanTimeout %q: %w", scanTimeout, err)
		}
		cfg.ScanTimeout = d
	}

	reconcileInterval := raw.ReconcileInterval
	if raw.Scanner.ReconcileInterval != "" {
		reconcileInterval = raw.Scanner.ReconcileInterval
	}
	if reconcileInterval != "" {
		d, err := time.ParseDuration(reconcileInterval)
		if err != nil {
			return fmt.Errorf("invalid reconcileInterval %q: %w", reconcileInterval, err)
		}
		cfg.ReconcileInterval = d
	}
	return nil
}

func applyEnv(cfg *Config) error {
	if cfg.EnvOverrides == nil {
		cfg.EnvOverrides = map[string]bool{}
	}
	mark := func(key string) { cfg.EnvOverrides[key] = true }

	if v := os.Getenv("POPCORN_LISTEN"); v != "" {
		cfg.Listen = v
		mark("listen")
	}
	if v := os.Getenv("POPCORN_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
		mark("logLevel")
	}
	if v := os.Getenv("POPCORN_DATABASE"); v != "" {
		cfg.DatabasePath = v
		mark("databasePath")
	}
	if v := os.Getenv("POPCORN_ACTORS_DIR"); v != "" {
		cfg.ActorsDir = v
		mark("actorsDir")
	}
	if v := os.Getenv("POPCORN_FFMPEG"); v != "" {
		cfg.FFmpegPath = v
		mark("ffmpegPath")
	}
	if v := os.Getenv("POPCORN_FFPROBE"); v != "" {
		cfg.FFprobePath = v
		mark("ffprobePath")
	}
	if v := os.Getenv("POPCORN_YTDLP"); v != "" {
		cfg.YtDlpPath = v
		mark("ytDlpPath")
	}
	if v := os.Getenv("POPCORN_YTDLP_COOKIES"); v != "" {
		cfg.YtDlpCookiesPath = v
		mark("ytDlpCookiesPath")
	}
	if v := os.Getenv("POPCORN_HWACCEL"); v != "" {
		cfg.HWAccel = v
		mark("hwAccel")
	}
	if v := os.Getenv("POPCORN_HWDEVICE"); v != "" {
		cfg.HWDevice = v
		mark("hwDevice")
	}
	if v := os.Getenv("POPCORN_TRAKT_CLIENT_ID"); v != "" {
		cfg.TraktClientID = v
		mark("traktClientId")
	}
	if v := os.Getenv("POPCORN_TRAKT_CLIENT_SECRET"); v != "" {
		cfg.TraktClientSecret = v
		mark("traktClientSecret")
	}
	if v := os.Getenv("POPCORN_TRAKT_API_URL"); v != "" {
		cfg.TraktAPIURL = v
		mark("traktApiUrl")
	}
	if v := os.Getenv("POPCORN_SEERR_URL"); v != "" {
		cfg.Seerr.URL = v
	}
	if v := os.Getenv("POPCORN_SEERR_API_KEY"); v != "" {
		cfg.Seerr.APIKey = v
	}
	if v := os.Getenv("POPCORN_TMDB_API_KEY"); v != "" {
		cfg.TMDbAPIKey = v
		mark("tmdbApiKey")
	}
	if v := os.Getenv("POPCORN_TMDB_READ_ACCESS_TOKEN"); v != "" {
		cfg.TMDbReadToken = v
		mark("tmdbReadAccessToken")
	}
	if v := os.Getenv("POPCORN_FANART_API_KEY"); v != "" {
		cfg.FanartAPIKey = v
		mark("fanartApiKey")
	}
	if v := os.Getenv("POPCORN_OMDB_API_KEY"); v != "" {
		cfg.OMDbAPIKey = v
		mark("omdbApiKey")
	}
	if v := os.Getenv("POPCORN_TVDB_API_KEY"); v != "" {
		cfg.TVDbAPIKey = v
		mark("tvdbApiKey")
	}
	if v := os.Getenv("POPCORN_WATCH_LOG"); v != "" {
		cfg.WatchLog.Path = v
	}
	if v := os.Getenv("POPCORN_OPENSUBTITLES_API_KEY"); v != "" {
		cfg.OpenSubtitles.APIKey = v
	}
	if v := os.Getenv("POPCORN_OPENSUBTITLES_USERNAME"); v != "" {
		cfg.OpenSubtitles.Username = v
	}
	if v := os.Getenv("POPCORN_OPENSUBTITLES_PASSWORD"); v != "" {
		cfg.OpenSubtitles.Password = v
	}
	if v := os.Getenv("POPCORN_SCAN_ON_START"); v != "" {
		b, err := parseStrictBool(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_SCAN_ON_START %q: %w", v, err)
		}
		cfg.ScanOnStart = b
		mark("scanOnStart")
	}
	if v := os.Getenv("POPCORN_AUTO_SCAN"); v != "" {
		b, err := parseStrictBool(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_AUTO_SCAN %q: %w", v, err)
		}
		cfg.AutoScan = b
		mark("autoScan")
	}
	if v := os.Getenv("POPCORN_AUTO_SCAN_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_AUTO_SCAN_INTERVAL %q: %w", v, err)
		}
		cfg.AutoScanInterval = d
		mark("autoScanInterval")
	}
	if v := os.Getenv("POPCORN_SCAN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_SCAN_TIMEOUT %q: %w", v, err)
		}
		cfg.ScanTimeout = d
		mark("scanTimeout")
	}
	if v := os.Getenv("POPCORN_RECONCILE_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_RECONCILE_INTERVAL %q: %w", v, err)
		}
		cfg.ReconcileInterval = d
		mark("reconcileInterval")
	}
	if v := os.Getenv("POPCORN_TV_APK"); v != "" {
		cfg.AppUpdate.TVAPKPath = v
	}
	if v := os.Getenv("POPCORN_TV_VERSION_CODE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_TV_VERSION_CODE %q: %w", v, err)
		}
		cfg.AppUpdate.TVVersionCode = n
	}
	if v := os.Getenv("POPCORN_TV_VERSION_NAME"); v != "" {
		cfg.AppUpdate.TVVersionName = v
	}
	if v := os.Getenv("POPCORN_TV_RELEASE_NOTES"); v != "" {
		cfg.AppUpdate.TVReleaseNotes = v
	}
	if v := os.Getenv("POPCORN_COMPANION_APK"); v != "" {
		cfg.AppUpdate.CompanionAPKPath = v
	}
	if v := os.Getenv("POPCORN_COMPANION_VERSION_CODE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid POPCORN_COMPANION_VERSION_CODE %q: %w", v, err)
		}
		cfg.AppUpdate.CompanionVersionCode = n
	}
	if v := os.Getenv("POPCORN_COMPANION_VERSION_NAME"); v != "" {
		cfg.AppUpdate.CompanionVersionName = v
	}
	if v := os.Getenv("POPCORN_COMPANION_RELEASE_NOTES"); v != "" {
		cfg.AppUpdate.CompanionReleaseNotes = v
	}
	if v := os.Getenv("POPCORN_NFO_LANGUAGE"); v != "" {
		cfg.NFOLanguage = v
		mark("nfoLanguage")
	}
	if v, ok := os.LookupEnv("POPCORN_NFO_FALLBACK_LANGUAGE"); ok {
		cfg.NFOFallbackLanguage = v
		mark("nfoFallbackLanguage")
	}
	if v := os.Getenv("POPCORN_LIBRARY"); v != "" {
		libraryType := os.Getenv("POPCORN_LIBRARY_TYPE")
		if libraryType == "" {
			libraryType = "movies"
		}
		cfg.Libraries = []Library{{ID: "default", Name: "Media", Path: v, Type: libraryType}}
		mark("libraries")
	}
	return nil
}

// NormalizeLanguageTag normalizes a BCP-47 language tag (e.g. "de" -> "de-DE",
// "en-us" -> "en-US"). Returns "" for empty or "none".
func NormalizeLanguageTag(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "none") {
		return ""
	}
	s = strings.ReplaceAll(s, "_", "-")
	parts := strings.Split(s, "-")
	if len(parts) == 1 && len(parts[0]) == 2 {
		switch strings.ToLower(parts[0]) {
		case "de":
			return "de-DE"
		case "en":
			return "en-US"
		case "fr":
			return "fr-FR"
		case "es":
			return "es-ES"
		case "it":
			return "it-IT"
		case "pt":
			return "pt-BR"
		case "nl":
			return "nl-NL"
		case "pl":
			return "pl-PL"
		case "ja":
			return "ja-JP"
		case "ko":
			return "ko-KR"
		case "tr":
			return "tr-TR"
		default:
			l := strings.ToLower(parts[0])
			return l + "-" + strings.ToUpper(l)
		}
	}
	if len(parts) == 2 && len(parts[0]) == 2 && len(parts[1]) == 2 {
		return strings.ToLower(parts[0]) + "-" + strings.ToUpper(parts[1])
	}
	return s
}

// Normalize trims and cleans path and identifier fields in place.
func Normalize(cfg *Config) {
	cfg.LogLevel = strings.ToLower(strings.TrimSpace(cfg.LogLevel))
	cfg.HWAccel = strings.ToLower(strings.TrimSpace(cfg.HWAccel))
	cfg.HWDevice = strings.TrimSpace(cfg.HWDevice)
	cfg.FFmpegPath = strings.TrimSpace(cfg.FFmpegPath)
	cfg.FFprobePath = strings.TrimSpace(cfg.FFprobePath)
	cfg.YtDlpPath = strings.TrimSpace(cfg.YtDlpPath)
	cfg.YtDlpCookiesPath = strings.TrimSpace(cfg.YtDlpCookiesPath)
	cfg.ActorsDir = strings.TrimSpace(cfg.ActorsDir)
	cfg.NFOLanguage = NormalizeLanguageTag(cfg.NFOLanguage)
	if cfg.NFOLanguage == "" {
		cfg.NFOLanguage = "de-DE"
	}
	cfg.NFOFallbackLanguage = NormalizeLanguageTag(cfg.NFOFallbackLanguage)
	if strings.EqualFold(cfg.NFOFallbackLanguage, cfg.NFOLanguage) {
		cfg.NFOFallbackLanguage = ""
	}
	cfg.TraktClientID = strings.TrimSpace(cfg.TraktClientID)
	cfg.TraktClientSecret = strings.TrimSpace(cfg.TraktClientSecret)
	cfg.TraktAPIURL = strings.TrimSpace(cfg.TraktAPIURL)
	cfg.TMDbAPIKey = strings.TrimSpace(cfg.TMDbAPIKey)
	cfg.TMDbReadToken = strings.TrimSpace(cfg.TMDbReadToken)
	cfg.FanartAPIKey = strings.TrimSpace(cfg.FanartAPIKey)
	cfg.OMDbAPIKey = strings.TrimSpace(cfg.OMDbAPIKey)
	cfg.TVDbAPIKey = strings.TrimSpace(cfg.TVDbAPIKey)
	if cfg.AppUpdate.TVAPKPath != "" {
		cfg.AppUpdate.TVAPKPath = filepath.Clean(strings.TrimSpace(cfg.AppUpdate.TVAPKPath))
	}
	cfg.AppUpdate.TVVersionName = strings.TrimSpace(cfg.AppUpdate.TVVersionName)
	cfg.AppUpdate.TVReleaseNotes = strings.TrimSpace(cfg.AppUpdate.TVReleaseNotes)
	if cfg.AppUpdate.CompanionAPKPath != "" {
		cfg.AppUpdate.CompanionAPKPath = filepath.Clean(strings.TrimSpace(cfg.AppUpdate.CompanionAPKPath))
	}
	cfg.AppUpdate.CompanionVersionName = strings.TrimSpace(cfg.AppUpdate.CompanionVersionName)
	cfg.AppUpdate.CompanionReleaseNotes = strings.TrimSpace(cfg.AppUpdate.CompanionReleaseNotes)
	for i, lib := range cfg.Libraries {
		path := strings.TrimSpace(lib.Path)
		cfg.Libraries[i].ID = strings.TrimSpace(lib.ID)
		cfg.Libraries[i].Name = strings.TrimSpace(lib.Name)
		cfg.Libraries[i].Path = path
		if path != "" {
			cfg.Libraries[i].Path = filepath.Clean(path)
		}
		cfg.Libraries[i].Type = strings.ToLower(strings.TrimSpace(lib.Type))
		if cfg.Libraries[i].Type == "" {
			cfg.Libraries[i].Type = "movies"
		}
	}
}

// Validate checks that a Config is well-formed.
func Validate(cfg Config) error {
	if cfg.Listen == "" {
		return errors.New("listen address is required")
	}
	if cfg.DatabasePath == "" {
		return errors.New("database path is required")
	}
	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return errors.New("log level must be debug, info, warn, or error")
	}
	switch cfg.HWAccel {
	case "", "auto", "none", "vaapi", "qsv", "nvenc", "videotoolbox":
	default:
		return fmt.Errorf("hwAccel must be auto, none, vaapi, qsv, nvenc, or videotoolbox (got %q)", cfg.HWAccel)
	}
	if cfg.AutoScanInterval < 0 {
		return errors.New("autoScanInterval cannot be negative")
	}
	if cfg.ScanTimeout <= 0 {
		return errors.New("scanTimeout must be positive")
	}
	if cfg.ReconcileInterval < 0 {
		return errors.New("reconcileInterval cannot be negative")
	}
	seenIDs := map[string]bool{}
	for _, lib := range cfg.Libraries {
		if strings.TrimSpace(lib.ID) == "" || strings.TrimSpace(lib.Name) == "" || strings.TrimSpace(lib.Path) == "" {
			return errors.New("library id, name, and path are required")
		}
		if lib.Type != "movies" && lib.Type != "tv" {
			return errors.New("library type must be movies or tv")
		}
		if seenIDs[lib.ID] {
			return fmt.Errorf("duplicate library id %q", lib.ID)
		}
		seenIDs[lib.ID] = true
	}
	if cfg.AppUpdate.TVAPKPath != "" {
		if cfg.AppUpdate.TVVersionCode <= 0 {
			return errors.New("appUpdate.tvVersionCode is required when appUpdate.tvApkPath is set")
		}
		if cfg.AppUpdate.TVVersionName == "" {
			return errors.New("appUpdate.tvVersionName is required when appUpdate.tvApkPath is set")
		}
	}
	if cfg.AppUpdate.CompanionAPKPath != "" {
		if cfg.AppUpdate.CompanionVersionCode <= 0 {
			return errors.New("appUpdate.companionVersionCode is required when appUpdate.companionApkPath is set")
		}
		if cfg.AppUpdate.CompanionVersionName == "" {
			return errors.New("appUpdate.companionVersionName is required when appUpdate.companionApkPath is set")
		}
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(cfg.Listen, ":") {
		return errors.New("windows listen addresses should include host, for example 127.0.0.1:8097")
	}
	return nil
}

func parseStrictBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("expected boolean value")
	}
}

// OpenSubtitles holds credentials for the opensubtitles.com REST API. The API
// key comes from a consumer registered at opensubtitles.com/consumers; the
// account is needed for downloads. Set it as [openSubtitles] or
// [integrations.openSubtitles].
type OpenSubtitles struct {
	APIKey   string `json:"-" toml:"apiKey"`
	Username string `json:"-" toml:"username"`
	Password string `json:"-" toml:"password"`
}

func (o OpenSubtitles) Enabled() bool {
	return o.APIKey != "" && o.Username != "" && o.Password != ""
}

// WatchLog appends each movie or episode popcornd marks watched to a Markdown
// file, the same "# Watched" journal the Jellyfin webhook listener writes.
// Path empty = off. Users limits it to those usernames; empty = every user.
type WatchLog struct {
	Path  string   `json:"-" toml:"path"`
	Users []string `json:"-" toml:"users"`
}

func (w WatchLog) Enabled() bool { return w.Path != "" }
