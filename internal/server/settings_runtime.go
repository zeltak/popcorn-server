package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"popcorn/internal/config"
	"popcorn/internal/organizer"
)

func (a *App) config() config.Config {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Clone()
}

// CurrentConfig returns a concurrency-safe snapshot of the active configuration.
func (a *App) CurrentConfig() config.Config {
	return a.config()
}

// SetConfigChangeHook registers a callback invoked whenever runtime settings change.
func (a *App) SetConfigChangeHook(fn func(config.Config)) {
	a.cfgMu.Lock()
	a.onConfigChange = fn
	a.cfgMu.Unlock()
}

func (a *App) loadRuntimeSettings(ctx context.Context) {
	if a.store == nil {
		return
	}
	overrides, err := a.readAllAppSettings(ctx)
	if err != nil {
		if a.log != nil {
			a.log.Warn("load runtime settings failed", "error", err)
		}
		return
	}
	next, err := a.buildRuntimeConfig(overrides)
	if err != nil {
		if a.log != nil {
			a.log.Warn("invalid persisted runtime settings; using base config", "error", err)
		}
		return
	}
	a.applyRuntimeConfig(next)
}

func (a *App) readAllAppSettings(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	if a.store == nil {
		return out, nil
	}
	rows, err := a.store.DB().QueryContext(ctx, `SELECT key, value FROM app_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (a *App) saveAppSetting(ctx context.Context, key, value string) error {
	_, err := a.store.DB().ExecContext(ctx, `
INSERT INTO app_settings(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

func (a *App) deleteAppSetting(ctx context.Context, key string) error {
	_, err := a.store.DB().ExecContext(ctx, `DELETE FROM app_settings WHERE key = ?`, key)
	return err
}

func (a *App) buildRuntimeConfig(db map[string]string) (config.Config, error) {
	a.cfgMu.RLock()
	base := a.baseCfg.Clone()
	a.cfgMu.RUnlock()

	env := base.EnvOverrides
	locked := func(k string) bool { return env != nil && env[k] }

	if v, ok := db["server.logLevel"]; ok && !locked("logLevel") {
		base.LogLevel = v
	}
	if v, ok := db["server.actorsDir"]; ok && !locked("actorsDir") {
		base.ActorsDir = v
	}
	if v, ok := db["metadata.nfoLanguage"]; ok && !locked("nfoLanguage") {
		base.NFOLanguage = v
	}
	if v, ok := db["metadata.nfoFallbackLanguage"]; ok && !locked("nfoFallbackLanguage") {
		base.NFOFallbackLanguage = v
	}
	if v, ok := db["server.libraries"]; ok && !locked("libraries") {
		var libs []config.Library
		if err := json.Unmarshal([]byte(v), &libs); err != nil {
			return config.Config{}, fmt.Errorf("invalid saved libraries: %w", err)
		}
		base.Libraries = libs
	}
	if v, ok := db["transcode.ffmpegPath"]; ok && !locked("ffmpegPath") {
		base.FFmpegPath = v
	}
	if v, ok := db["transcode.ffprobePath"]; ok && !locked("ffprobePath") {
		base.FFprobePath = v
	}
	if v, ok := db["transcode.ytDlpPath"]; ok && !locked("ytDlpPath") {
		base.YtDlpPath = v
	}
	if v, ok := db["transcode.ytDlpCookiesPath"]; ok && !locked("ytDlpCookiesPath") {
		base.YtDlpCookiesPath = v
	}
	if v, ok := db["transcode.downloadTrailers"]; ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			base.DownloadTrailers = b
		}
	}
	if v, ok := db["transcode.downloadThemes"]; ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			base.DownloadThemes = b
		}
	}
	if v, ok := db["transcode.hwAccel"]; ok && !locked("hwAccel") {
		base.HWAccel = v
	}
	if v, ok := db["transcode.hwDevice"]; ok && !locked("hwDevice") {
		base.HWDevice = v
	}
	if v, ok := db["scanner.scanOnStart"]; ok && !locked("scanOnStart") {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			base.ScanOnStart = b
		}
	}
	if v, ok := db["scanner.autoScan"]; ok && !locked("autoScan") {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			base.AutoScan = b
		}
	}
	if v, ok := db["scanner.fillNewTitles"]; ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			base.FillNewTitles = b
		}
	}
	if v, ok := db["scanner.autoScanInterval"]; ok && !locked("autoScanInterval") {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return config.Config{}, fmt.Errorf("invalid autoScanInterval %q: %w", v, err)
		}
		base.AutoScanInterval = d
	}
	if v, ok := db["scanner.scanTimeout"]; ok && !locked("scanTimeout") {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return config.Config{}, fmt.Errorf("invalid scanTimeout %q: %w", v, err)
		}
		base.ScanTimeout = d
	}
	if v, ok := db["scanner.reconcileInterval"]; ok && !locked("reconcileInterval") {
		d, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return config.Config{}, fmt.Errorf("invalid reconcileInterval %q: %w", v, err)
		}
		base.ReconcileInterval = d
	}
	if v, ok := db["integrations.tmdbApiKey"]; ok && !locked("tmdbApiKey") {
		base.TMDbAPIKey = v
	}
	if v, ok := db["integrations.tmdbReadAccessToken"]; ok && !locked("tmdbReadAccessToken") {
		base.TMDbReadToken = v
	}
	if v, ok := db["integrations.fanartApiKey"]; ok && !locked("fanartApiKey") {
		base.FanartAPIKey = v
	}
	if v, ok := db["integrations.omdbApiKey"]; ok && !locked("omdbApiKey") {
		base.OMDbAPIKey = v
	}
	if v, ok := db["integrations.tvdbApiKey"]; ok && !locked("tvdbApiKey") {
		base.TVDbAPIKey = v
	}
	if v, ok := db["integrations.traktClientId"]; ok && !locked("traktClientId") {
		base.TraktClientID = v
	}
	if v, ok := db["integrations.traktClientSecret"]; ok && !locked("traktClientSecret") {
		base.TraktClientSecret = v
	}
	if v, ok := db["integrations.traktApiUrl"]; ok && !locked("traktApiUrl") {
		base.TraktAPIURL = v
	}

	config.Normalize(&base)
	if err := config.Validate(base); err != nil {
		return config.Config{}, err
	}
	return base, nil
}

func (a *App) applyRuntimeConfig(next config.Config) {
	a.cfgMu.Lock()
	a.cfg = next.Clone()
	hook := a.onConfigChange
	levelVar := a.logLevelVar
	org := a.organizer
	a.cfgMu.Unlock()

	if levelVar != nil {
		levelVar.Set(parseSlogLevel(next.LogLevel))
	}
	if org != nil {
		var tmdb organizer.TMDb
		if strings.TrimSpace(next.TMDbAPIKey) != "" || strings.TrimSpace(next.TMDbReadToken) != "" {
			tmdb = organizerTMDb{a}
		}
		org.UpdateConfig(next.Libraries, tmdb, next.FanartAPIKey, next.FFmpegPath, next.FFprobePath, next.YtDlpPath, next.YtDlpCookiesPath, next.EffectiveActorsDir())
		org.SetExtraDownloads(next.DownloadTrailers, next.DownloadThemes)
		org.SetFillNewTitles(next.FillNewTitles)
		org.SetNFOLanguages(next.NFOLanguage, next.NFOFallbackLanguage)
		org.SetTVDbKey(next.TVDbAPIKey)
	}
	if hook != nil {
		hook(next.Clone())
	}
	a.invalidateLibraryCache()
}

func parseSlogLevel(level string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func maskSecret(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "••••"
	}
	return "••••" + s[len(s)-4:]
}

func formatDurationClean(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	if d%time.Second == 0 {
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

type adminSettingsResponse struct {
	ConfigPath          string                    `json:"configPath"`
	Listen              string                    `json:"listen"`
	DatabasePath        string                    `json:"databasePath"`
	ActorsDir           string                    `json:"actorsDir"`
	EffectiveActorsDir  string                    `json:"effectiveActorsDir"`
	NFOLanguage         string                    `json:"nfoLanguage"`
	NFOFallbackLanguage string                    `json:"nfoFallbackLanguage"`
	LogLevel            string                    `json:"logLevel"`
	Transcode           adminTranscodeSettings    `json:"transcode"`
	Scanner             adminScannerSettings      `json:"scanner"`
	Integrations        adminIntegrationsSettings `json:"integrations"`
	LockedByEnv         map[string]bool           `json:"lockedByEnv"`
}

type adminTranscodeSettings struct {
	FFmpegPath       string `json:"ffmpegPath"`
	FFprobePath      string `json:"ffprobePath"`
	YtDlpPath        string `json:"ytDlpPath"`
	YtDlpCookiesPath string `json:"ytDlpCookiesPath"`
	DownloadTrailers bool   `json:"downloadTrailers"`
	DownloadThemes   bool   `json:"downloadThemes"`
	HWAccel          string `json:"hwAccel"`
	HWDevice         string `json:"hwDevice"`
}

type adminScannerSettings struct {
	ScanOnStart       bool   `json:"scanOnStart"`
	AutoScan          bool   `json:"autoScan"`
	FillNewTitles     bool   `json:"fillNewTitles"`
	AutoScanInterval  string `json:"autoScanInterval"`
	ScanTimeout       string `json:"scanTimeout"`
	ReconcileInterval string `json:"reconcileInterval"`
}

type adminIntegrationsSettings struct {
	TMDbAPIKeySet              bool   `json:"tmdbApiKeySet"`
	TMDbAPIKeyPreview          string `json:"tmdbApiKeyPreview,omitempty"`
	TMDbReadAccessTokenSet     bool   `json:"tmdbReadAccessTokenSet"`
	TMDbReadAccessTokenPreview string `json:"tmdbReadAccessTokenPreview,omitempty"`
	FanartAPIKeySet            bool   `json:"fanartApiKeySet"`
	FanartAPIKeyPreview        string `json:"fanartApiKeyPreview,omitempty"`
	OMDbAPIKeySet              bool   `json:"omdbApiKeySet"`
	OMDbAPIKeyPreview          string `json:"omdbApiKeyPreview,omitempty"`
	TVDbAPIKeySet              bool   `json:"tvdbApiKeySet"`
	TVDbAPIKeyPreview          string `json:"tvdbApiKeyPreview,omitempty"`
	TraktClientID              string `json:"traktClientId"`
	TraktClientSecretSet       bool   `json:"traktClientSecretSet"`
	TraktClientSecretPreview   string `json:"traktClientSecretPreview,omitempty"`
	TraktAPIURL                string `json:"traktApiUrl"`
}

func (a *App) buildAdminSettingsResponse(cfg config.Config) adminSettingsResponse {
	locked := map[string]bool{}
	for k, v := range cfg.EnvOverrides {
		if v {
			locked[k] = true
		}
	}
	return adminSettingsResponse{
		ConfigPath:         cfg.ConfigPath,
		Listen:             cfg.Listen,
		DatabasePath:       cfg.DatabasePath,
		ActorsDir:           cfg.ActorsDir,
		EffectiveActorsDir:  cfg.EffectiveActorsDir(),
		NFOLanguage:         cfg.NFOLanguage,
		NFOFallbackLanguage: cfg.NFOFallbackLanguage,
		LogLevel:            cfg.LogLevel,
		Transcode: adminTranscodeSettings{
			FFmpegPath:       cfg.FFmpegPath,
			FFprobePath:      cfg.FFprobePath,
			YtDlpPath:        cfg.YtDlpPath,
			YtDlpCookiesPath: cfg.YtDlpCookiesPath,
			DownloadTrailers: cfg.DownloadTrailers,
			DownloadThemes:   cfg.DownloadThemes,
			HWAccel:          cfg.HWAccel,
			HWDevice:         cfg.HWDevice,
		},
		Scanner: adminScannerSettings{
			ScanOnStart:       cfg.ScanOnStart,
			AutoScan:          cfg.AutoScan,
			FillNewTitles:     cfg.FillNewTitles,
			AutoScanInterval:  formatDurationClean(cfg.AutoScanInterval),
			ScanTimeout:       formatDurationClean(cfg.ScanTimeout),
			ReconcileInterval: formatDurationClean(cfg.ReconcileInterval),
		},
		Integrations: adminIntegrationsSettings{
			TMDbAPIKeySet:              cfg.TMDbAPIKey != "",
			TMDbAPIKeyPreview:          maskSecret(cfg.TMDbAPIKey),
			TMDbReadAccessTokenSet:     cfg.TMDbReadToken != "",
			TMDbReadAccessTokenPreview: maskSecret(cfg.TMDbReadToken),
			FanartAPIKeySet:            cfg.FanartAPIKey != "",
			FanartAPIKeyPreview:        maskSecret(cfg.FanartAPIKey),
			OMDbAPIKeySet:              cfg.OMDbAPIKey != "",
			OMDbAPIKeyPreview:          maskSecret(cfg.OMDbAPIKey),
			TVDbAPIKeySet:              cfg.TVDbAPIKey != "",
			TVDbAPIKeyPreview:          maskSecret(cfg.TVDbAPIKey),
			TraktClientID:              cfg.TraktClientID,
			TraktClientSecretSet:       cfg.TraktClientSecret != "",
			TraktClientSecretPreview:   maskSecret(cfg.TraktClientSecret),
			TraktAPIURL:                cfg.TraktAPIURL,
		},
		LockedByEnv: locked,
	}
}

func (a *App) adminGetSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, a.buildAdminSettingsResponse(a.config()))
}

func (a *App) adminPutSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var in struct {
		LogLevel            *string `json:"logLevel"`
		ActorsDir           *string `json:"actorsDir"`
		NFOLanguage         *string `json:"nfoLanguage"`
		NFOFallbackLanguage *string `json:"nfoFallbackLanguage"`
		Transcode *struct {
			FFmpegPath       *string `json:"ffmpegPath"`
			FFprobePath      *string `json:"ffprobePath"`
			YtDlpPath        *string `json:"ytDlpPath"`
			YtDlpCookiesPath *string `json:"ytDlpCookiesPath"`
			DownloadTrailers *bool   `json:"downloadTrailers"`
			DownloadThemes   *bool   `json:"downloadThemes"`
			HWAccel          *string `json:"hwAccel"`
			HWDevice         *string `json:"hwDevice"`
		} `json:"transcode"`
		Scanner *struct {
			ScanOnStart       *bool   `json:"scanOnStart"`
			AutoScan          *bool   `json:"autoScan"`
			FillNewTitles     *bool   `json:"fillNewTitles"`
			AutoScanInterval  *string `json:"autoScanInterval"`
			ScanTimeout       *string `json:"scanTimeout"`
			ReconcileInterval *string `json:"reconcileInterval"`
		} `json:"scanner"`
		Integrations *struct {
			TMDbAPIKey               *string `json:"tmdbApiKey"`
			ClearTMDbAPIKey          bool    `json:"clearTmdbApiKey"`
			TMDbReadAccessToken      *string `json:"tmdbReadAccessToken"`
			ClearTMDbReadAccessToken bool    `json:"clearTmdbReadAccessToken"`
			FanartAPIKey             *string `json:"fanartApiKey"`
			ClearFanartAPIKey        bool    `json:"clearFanartApiKey"`
			OMDbAPIKey               *string `json:"omdbApiKey"`
			ClearOMDbAPIKey          bool    `json:"clearOmdbApiKey"`
			TVDbAPIKey               *string `json:"tvdbApiKey"`
			ClearTVDbAPIKey          bool    `json:"clearTvdbApiKey"`
			TraktClientID            *string `json:"traktClientId"`
			TraktClientSecret        *string `json:"traktClientSecret"`
			ClearTraktClientSecret   bool    `json:"clearTraktClientSecret"`
			TraktAPIURL              *string `json:"traktApiUrl"`
		} `json:"integrations"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	cur, err := a.readAllAppSettings(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	baseCfg := a.config()
	locked := func(k string) bool { return baseCfg.EnvOverrides != nil && baseCfg.EnvOverrides[k] }
	pending := map[string]string{}
	setStr := func(envKey, dbKey string, ptr *string) {
		if ptr == nil || locked(envKey) {
			return
		}
		v := strings.TrimSpace(*ptr)
		cur[dbKey] = v
		pending[dbKey] = v
	}
	setSecret := func(envKey, dbKey string, ptr *string, clear bool) {
		if locked(envKey) {
			return
		}
		if clear {
			cur[dbKey] = ""
			pending[dbKey] = ""
			return
		}
		if ptr != nil && strings.TrimSpace(*ptr) != "" {
			v := strings.TrimSpace(*ptr)
			cur[dbKey] = v
			pending[dbKey] = v
		}
	}

	setStr("logLevel", "server.logLevel", in.LogLevel)
	setStr("actorsDir", "server.actorsDir", in.ActorsDir)
	if in.NFOLanguage != nil && !locked("nfoLanguage") {
		v := config.NormalizeLanguageTag(*in.NFOLanguage)
		if v == "" {
			v = "de-DE"
		}
		cur["metadata.nfoLanguage"] = v
		pending["metadata.nfoLanguage"] = v
	}
	if in.NFOFallbackLanguage != nil && !locked("nfoFallbackLanguage") {
		v := config.NormalizeLanguageTag(*in.NFOFallbackLanguage)
		cur["metadata.nfoFallbackLanguage"] = v
		pending["metadata.nfoFallbackLanguage"] = v
	}
	if in.Transcode != nil {
		setStr("ffmpegPath", "transcode.ffmpegPath", in.Transcode.FFmpegPath)
		setStr("ffprobePath", "transcode.ffprobePath", in.Transcode.FFprobePath)
		setStr("ytDlpPath", "transcode.ytDlpPath", in.Transcode.YtDlpPath)
		setStr("ytDlpCookiesPath", "transcode.ytDlpCookiesPath", in.Transcode.YtDlpCookiesPath)
		if in.Transcode.DownloadTrailers != nil {
			v := strconv.FormatBool(*in.Transcode.DownloadTrailers)
			cur["transcode.downloadTrailers"] = v
			pending["transcode.downloadTrailers"] = v
		}
		if in.Transcode.DownloadThemes != nil {
			v := strconv.FormatBool(*in.Transcode.DownloadThemes)
			cur["transcode.downloadThemes"] = v
			pending["transcode.downloadThemes"] = v
		}
		setStr("hwAccel", "transcode.hwAccel", in.Transcode.HWAccel)
		setStr("hwDevice", "transcode.hwDevice", in.Transcode.HWDevice)
	}
	if in.Scanner != nil {
		if in.Scanner.ScanOnStart != nil && !locked("scanOnStart") {
			v := strconv.FormatBool(*in.Scanner.ScanOnStart)
			cur["scanner.scanOnStart"] = v
			pending["scanner.scanOnStart"] = v
		}
		if in.Scanner.AutoScan != nil && !locked("autoScan") {
			v := strconv.FormatBool(*in.Scanner.AutoScan)
			cur["scanner.autoScan"] = v
			pending["scanner.autoScan"] = v
		}
		if in.Scanner.FillNewTitles != nil {
			v := strconv.FormatBool(*in.Scanner.FillNewTitles)
			cur["scanner.fillNewTitles"] = v
			pending["scanner.fillNewTitles"] = v
		}
		setStr("autoScanInterval", "scanner.autoScanInterval", in.Scanner.AutoScanInterval)
		setStr("scanTimeout", "scanner.scanTimeout", in.Scanner.ScanTimeout)
		setStr("reconcileInterval", "scanner.reconcileInterval", in.Scanner.ReconcileInterval)
	}
	if in.Integrations != nil {
		setSecret("tmdbApiKey", "integrations.tmdbApiKey", in.Integrations.TMDbAPIKey, in.Integrations.ClearTMDbAPIKey)
		setSecret("tmdbReadAccessToken", "integrations.tmdbReadAccessToken", in.Integrations.TMDbReadAccessToken, in.Integrations.ClearTMDbReadAccessToken)
		setSecret("fanartApiKey", "integrations.fanartApiKey", in.Integrations.FanartAPIKey, in.Integrations.ClearFanartAPIKey)
		setSecret("omdbApiKey", "integrations.omdbApiKey", in.Integrations.OMDbAPIKey, in.Integrations.ClearOMDbAPIKey)
		setSecret("tvdbApiKey", "integrations.tvdbApiKey", in.Integrations.TVDbAPIKey, in.Integrations.ClearTVDbAPIKey)
		setStr("traktClientId", "integrations.traktClientId", in.Integrations.TraktClientID)
		setSecret("traktClientSecret", "integrations.traktClientSecret", in.Integrations.TraktClientSecret, in.Integrations.ClearTraktClientSecret)
		setStr("traktApiUrl", "integrations.traktApiUrl", in.Integrations.TraktAPIURL)
	}

	next, err := a.buildRuntimeConfig(cur)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	for k, v := range pending {
		if err := a.saveAppSetting(r.Context(), k, v); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	a.applyRuntimeConfig(next)
	writeJSON(w, http.StatusOK, a.buildAdminSettingsResponse(next))
}

func inspectYouTubeCookies(data []byte) (total int, hasAuth bool) {
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		total++
		fields := strings.Split(s, "\t")
		if len(fields) < 7 {
			continue
		}
		domain := strings.ToLower(strings.TrimSpace(fields[0]))
		name := strings.TrimSpace(fields[5])
		val := strings.TrimSpace(fields[6])
		if val == "" || !strings.Contains(domain, "youtube.com") {
			continue
		}
		switch name {
		case "LOGIN_INFO", "SID", "__Secure-1PSID", "__Secure-3PSID", "SAPISID", "__Secure-1PAPISID", "__Secure-3PAPISID":
			hasAuth = true
		}
	}
	return total, hasAuth
}

func (a *App) adminUploadYtDlpCookies(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	if cfg.EnvOverrides != nil && cfg.EnvOverrides["ytDlpCookiesPath"] {
		http.Error(w, "ytDlpCookiesPath is locked by POPCORN_YTDLP_COOKIES", http.StatusConflict)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 5<<20)
	var data []byte
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var in struct {
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		data = []byte(in.Content)
	} else {
		if err := r.ParseMultipartForm(5 << 20); err != nil {
			http.Error(w, "invalid upload (max 5 MB)", http.StatusBadRequest)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing cookies file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		var errRead error
		data, errRead = io.ReadAll(io.LimitReader(file, 5<<20))
		if errRead != nil {
			http.Error(w, "could not read cookies file", http.StatusBadRequest)
			return
		}
	}
	cookieLines := 0
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		cookieLines++
	}
	if cookieLines == 0 {
		http.Error(w, "pasted/uploaded cookies contain no cookie entries", http.StatusBadRequest)
		return
	}

	dest := strings.TrimSpace(cfg.YtDlpCookiesPath)
	if dest != "" {
		if strings.HasPrefix(dest, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				dest = filepath.Join(home, dest[2:])
			}
		}
		dest = filepath.Clean(dest)
	} else {
		targetDir := ""
		if cfg.ConfigPath != "" {
			targetDir = filepath.Dir(cfg.ConfigPath)
		} else if cfg.DatabasePath != "" {
			targetDir = filepath.Dir(cfg.DatabasePath)
		} else {
			targetDir = "."
		}
		dest = filepath.Join(targetDir, "youtube-cookies.txt")
	}
	targetDir := filepath.Dir(dest)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tmp, err := os.CreateTemp(targetDir, "youtube-cookies-*.tmp")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	cur, err := a.readAllAppSettings(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cur["transcode.ytDlpCookiesPath"] = dest
	next, err := a.buildRuntimeConfig(cur)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := a.saveAppSetting(r.Context(), "transcode.ytDlpCookiesPath", dest); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.applyRuntimeConfig(next)
	writeJSON(w, http.StatusOK, a.buildAdminSettingsResponse(next))
}

func (a *App) adminTestSetting(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var in struct {
		Target string `json:"target"`
		Value  string `json:"value"`
		Token  string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	cfg := a.config()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 8 * time.Second}

	respond := func(ok bool, detail string) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "detail": detail})
	}

	switch strings.TrimSpace(in.Target) {
	case "ffmpeg", "ffprobe", "ytdlp":
		bin := strings.TrimSpace(in.Value)
		flag := "-version"
		if bin == "" {
			switch in.Target {
			case "ffmpeg":
				bin = cfg.FFmpegPath
			case "ffprobe":
				bin = cfg.FFprobePath
			case "ytdlp":
				bin = cfg.YtDlpPath
			}
		}
		if in.Target == "ytdlp" {
			flag = "--version"
		}
		resolved, err := exec.LookPath(bin)
		if err != nil {
			respond(false, fmt.Sprintf("not found: %v", err))
			return
		}
		out, err := exec.CommandContext(ctx, resolved, flag).CombinedOutput()
		if err != nil {
			respond(false, fmt.Sprintf("failed to execute %s: %v", resolved, err))
			return
		}
		line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
		respond(true, fmt.Sprintf("%s (%s)", line, resolved))

	case "ytdlpCookies":
		p := strings.TrimSpace(in.Value)
		if p == "" {
			p = cfg.YtDlpCookiesPath
		}
		if p == "" {
			respond(false, "no cookies file path configured")
			return
		}
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				p = filepath.Join(home, p[2:])
			}
		}
		info, err := os.Stat(p)
		if err != nil {
			respond(false, err.Error())
			return
		}
		if info.IsDir() {
			respond(false, fmt.Sprintf("%s is a directory", p))
			return
		}
		b, err := os.ReadFile(p)
		if err != nil {
			respond(false, fmt.Sprintf("not readable: %v", err))
			return
		}
		cookieLines, hasYouTubeAuth := inspectYouTubeCookies(b)
		if cookieLines == 0 {
			respond(false, fmt.Sprintf("%s contains no cookie entries", p))
			return
		}
		if !hasYouTubeAuth {
			respond(false, fmt.Sprintf("Found %d cookies, but no YouTube sign-in session (missing LOGIN_INFO / SID). Sign into YouTube in your browser and export via an extension (e.g. Get cookies.txt LOCALLY).", cookieLines))
			return
		}
		ytBin := cfg.YtDlpPath
		if ytBin == "" {
			ytBin = "yt-dlp"
		}
		resolved, err := exec.LookPath(ytBin)
		if err != nil {
			respond(true, fmt.Sprintf("%s readable (%d cookies with YouTube session; yt-dlp not in PATH to live-verify)", p, cookieLines))
			return
		}
		testCtx, testCancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer testCancel()
		out, err := exec.CommandContext(testCtx, resolved,
			"--no-playlist", "--simulate", "--no-warnings", "--no-cache-dir",
			"--cookies", p, "--print", "title", "--",
			"https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		).CombinedOutput()
		if err != nil {
			detail := strings.TrimSpace(string(out))
			for _, ln := range strings.Split(detail, "\n") {
				if strings.HasPrefix(strings.TrimSpace(ln), "ERROR:") {
					detail = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ln), "ERROR:"))
					break
				}
			}
			if detail == "" {
				detail = err.Error()
			}
			respond(false, fmt.Sprintf("YouTube check failed: %s", detail))
			return
		}
		respond(true, fmt.Sprintf("Valid (%d cookies, YouTube sign-in verified)", cookieLines))

	case "hwDevice":
		dev := strings.TrimSpace(in.Value)
		if dev == "" {
			dev = cfg.HWDevice
		}
		info, err := os.Stat(dev)
		if err != nil {
			respond(false, err.Error())
			return
		}
		f, err := os.OpenFile(dev, os.O_RDWR, 0)
		if err != nil {
			respond(false, fmt.Sprintf("exists (%s) but not readable/writable: %v", info.Mode(), err))
			return
		}
		_ = f.Close()
		respond(true, fmt.Sprintf("%s is accessible (%s)", dev, info.Mode()))

	case "tmdb":
		apiKey := strings.TrimSpace(in.Value)
		token := strings.TrimSpace(in.Token)
		if apiKey == "" && token == "" {
			apiKey = cfg.TMDbAPIKey
			token = cfg.TMDbReadToken
		}
		if apiKey == "" && token == "" {
			respond(false, "no TMDb API key or read access token configured")
			return
		}
		u := "https://api.themoviedb.org/3/configuration"
		if token == "" {
			u += "?api_key=" + url.QueryEscape(apiKey)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			respond(false, err.Error())
			return
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			respond(false, err.Error())
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
		if resp.StatusCode == http.StatusOK {
			respond(true, "TMDb credentials valid")
		} else {
			respond(false, fmt.Sprintf("TMDb returned HTTP %d", resp.StatusCode))
		}

	case "fanart":
		key := strings.TrimSpace(in.Value)
		if key == "" {
			key = cfg.FanartAPIKey
		}
		if key == "" {
			respond(false, "no Fanart.tv API key configured")
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://webservice.fanart.tv/v3/movies/603?api_key="+url.QueryEscape(key), nil)
		if err != nil {
			respond(false, err.Error())
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			respond(false, err.Error())
			return
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8192))
		if resp.StatusCode == http.StatusOK {
			respond(true, "Fanart.tv API key valid")
		} else {
			respond(false, fmt.Sprintf("Fanart.tv returned HTTP %d", resp.StatusCode))
		}

	case "omdb":
		key := strings.TrimSpace(in.Value)
		if key == "" {
			key = cfg.OMDbAPIKey
		}
		if key == "" {
			respond(false, "no OMDb API key configured")
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, omdbAPIBaseURL+"?i=tt0133093&apikey="+url.QueryEscape(key), nil)
		if err != nil {
			respond(false, err.Error())
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			respond(false, err.Error())
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		var raw struct {
			Response string `json:"Response"`
			Error    string `json:"Error"`
		}
		_ = json.Unmarshal(body, &raw)
		if resp.StatusCode == http.StatusOK && raw.Response == "True" {
			respond(true, "OMDb API key valid")
		} else if raw.Error != "" {
			respond(false, raw.Error)
		} else {
			respond(false, fmt.Sprintf("OMDb returned HTTP %d", resp.StatusCode))
		}

	case "tvdb":
		key := strings.TrimSpace(in.Value)
		if key == "" {
			key = cfg.TVDbAPIKey
		}
		if key == "" {
			respond(false, "no TheTVDB API key configured")
			return
		}
		if err := organizer.TestTVDbKey(ctx, key); err != nil {
			respond(false, err.Error())
		} else {
			respond(true, "TheTVDB v4 API key valid")
		}

	default:
		http.Error(w, "unknown test target", http.StatusBadRequest)
	}
}

type adminLibraryView struct {
	config.Library
	ItemCount int  `json:"itemCount"`
	Exists    bool `json:"exists"`
}

var libraryIDSlugRe = regexp.MustCompile(`[^a-z0-9_-]+`)

func slugifyLibraryID(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.ReplaceAll(s, " ", "_")
	s = libraryIDSlugRe.ReplaceAllString(s, "")
	s = strings.Trim(s, "_-")
	if s == "" {
		return "library"
	}
	return s
}

func (a *App) adminListLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	counts := map[string]int{}
	if a.store != nil {
		rows, err := a.store.DB().QueryContext(r.Context(), `SELECT library_id, COUNT(*) FROM media_items GROUP BY library_id`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var id string
				var n int
				if rows.Scan(&id, &n) == nil {
					counts[id] = n
				}
			}
		}
	}
	out := make([]adminLibraryView, 0, len(cfg.Libraries))
	for _, lib := range cfg.Libraries {
		info, err := os.Stat(lib.Path)
		out = append(out, adminLibraryView{
			Library:   lib,
			ItemCount: counts[lib.ID],
			Exists:    err == nil && info.IsDir(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"libraries":   out,
		"lockedByEnv": cfg.EnvOverrides != nil && cfg.EnvOverrides["libraries"],
	})
}

func (a *App) saveLibraries(ctx context.Context, libs []config.Library) (config.Config, error) {
	raw, err := json.Marshal(libs)
	if err != nil {
		return config.Config{}, err
	}
	cur, err := a.readAllAppSettings(ctx)
	if err != nil {
		return config.Config{}, err
	}
	cur["server.libraries"] = string(raw)
	next, err := a.buildRuntimeConfig(cur)
	if err != nil {
		return config.Config{}, err
	}
	if err := a.saveAppSetting(ctx, "server.libraries", string(raw)); err != nil {
		return config.Config{}, err
	}
	a.applyRuntimeConfig(next)
	return next, nil
}

func (a *App) adminCreateLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	if cfg.EnvOverrides != nil && cfg.EnvOverrides["libraries"] {
		http.Error(w, "libraries are locked by POPCORN_LIBRARY environment variable", http.StatusConflict)
		return
	}
	var in config.Library
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Path = filepath.Clean(strings.TrimSpace(in.Path))
	in.Type = strings.ToLower(strings.TrimSpace(in.Type))
	if in.Type == "" {
		in.Type = "movies"
	}
	in.ID = strings.TrimSpace(in.ID)
	if in.ID == "" {
		in.ID = slugifyLibraryID(in.Name)
	}
	libs := append(cfg.Libraries, in)
	if _, err := a.saveLibraries(r.Context(), libs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.adminListLibraries(w, r)
}

// adminReorderLibraries sets the order libraries are listed in everywhere
// (navigation, home, clients). The body names every library ID exactly once.
func (a *App) adminReorderLibraries(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	if cfg.EnvOverrides != nil && cfg.EnvOverrides["libraries"] {
		http.Error(w, "libraries are locked by POPCORN_LIBRARY environment variable", http.StatusConflict)
		return
	}
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if len(in.IDs) != len(cfg.Libraries) {
		http.Error(w, "ids must list every library exactly once", http.StatusBadRequest)
		return
	}
	byID := make(map[string]config.Library, len(cfg.Libraries))
	for _, lib := range cfg.Libraries {
		byID[lib.ID] = lib
	}
	libs := make([]config.Library, 0, len(in.IDs))
	for _, id := range in.IDs {
		lib, ok := byID[strings.TrimSpace(id)]
		if !ok {
			http.Error(w, "ids must list every library exactly once", http.StatusBadRequest)
			return
		}
		delete(byID, lib.ID)
		libs = append(libs, lib)
	}
	if _, err := a.saveLibraries(r.Context(), libs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.adminListLibraries(w, r)
}

func (a *App) adminUpdateLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	if cfg.EnvOverrides != nil && cfg.EnvOverrides["libraries"] {
		http.Error(w, "libraries are locked by POPCORN_LIBRARY environment variable", http.StatusConflict)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		PauseNFOExports *bool `json:"pauseNfoExports"`
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	found := false
	libs := make([]config.Library, len(cfg.Libraries))
	for i, lib := range cfg.Libraries {
		if lib.ID == id {
			if in.PauseNFOExports != nil {
				lib.PauseNFOExports = *in.PauseNFOExports
			}
			if strings.TrimSpace(in.Name) != "" {
				lib.Name = strings.TrimSpace(in.Name)
			}
			if strings.TrimSpace(in.Path) != "" {
				lib.Path = filepath.Clean(strings.TrimSpace(in.Path))
			}
			if strings.TrimSpace(in.Type) != "" {
				lib.Type = strings.ToLower(strings.TrimSpace(in.Type))
			}
			found = true
		}
		libs[i] = lib
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if _, err := a.saveLibraries(r.Context(), libs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.adminListLibraries(w, r)
}

func (a *App) adminDeleteLibrary(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	cfg := a.config()
	if cfg.EnvOverrides != nil && cfg.EnvOverrides["libraries"] {
		http.Error(w, "libraries are locked by POPCORN_LIBRARY environment variable", http.StatusConflict)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	libs := make([]config.Library, 0, len(cfg.Libraries))
	found := false
	for _, lib := range cfg.Libraries {
		if lib.ID == id {
			found = true
			continue
		}
		libs = append(libs, lib)
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	if _, err := a.saveLibraries(r.Context(), libs); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("purge") == "1" && a.store != nil {
		_, _ = a.store.DB().ExecContext(r.Context(), `DELETE FROM media_items WHERE library_id = ?`, id)
		_, _ = a.store.DB().ExecContext(r.Context(), `DELETE FROM media_shows WHERE library_id = ?`, id)
		_, _ = a.store.DB().ExecContext(r.Context(), `DELETE FROM media_seasons WHERE library_id = ?`, id)
		_, _ = a.store.DB().ExecContext(r.Context(), `DELETE FROM scan_state WHERE library_id = ?`, id)
		_, _ = a.store.DB().ExecContext(r.Context(), `DELETE FROM user_libraries WHERE library_id = ?`, id)
	}
	a.adminListLibraries(w, r)
}

func (a *App) studioGetRenameTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var raw string
	err := a.store.DB().QueryRowContext(r.Context(), `SELECT value FROM app_settings WHERE key = 'studio.renamer.templates'`).Scan(&raw)
	if err != nil || strings.TrimSpace(raw) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"templates": nil})
		return
	}
	var tpl json.RawMessage
	if json.Unmarshal([]byte(raw), &tpl) != nil {
		writeJSON(w, http.StatusOK, map[string]any{"templates": nil})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": tpl})
}

func (a *App) studioSaveRenameTemplates(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var body json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := a.saveAppSetting(r.Context(), "studio.renamer.templates", string(body)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
