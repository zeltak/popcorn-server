package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
)

// languagePreferences is the "languages" setting. It lives in its own
// language_preferences table rather than cinnamon_settings.
type languagePreferences struct {
	Audio     []string          `json:"audio"`
	Subtitles string            `json:"subtitles"`
	Rules     map[string]string `json:"rules"`
}

// Keep the wire format limited to profile preferences. Device permissions,
// credentials, and per-file calibration never belong to a shared profile.
func validSetting(key string, value json.RawMessage) bool {
	if string(value) == "null" {
		return false
	}
	var choices []string
	switch key {
	case "impatient", "impatientLimited", "autoplay":
		var b bool
		return json.Unmarshal(value, &b) == nil
	case "theme":
		// Clients fall back to their default for names they do not know.
		var s string
		return json.Unmarshal(value, &s) == nil && s != "" && len(s) <= 40
	case "skipSeconds":
		var n int
		return json.Unmarshal(value, &n) == nil && (n == 10 || n == 15 || n == 30)
	case "playerMode":
		choices = []string{"Auto", "Apple TV", "libmpv"}
	case "segmentSkip":
		choices = []string{"auto", "button", "off"}
	case "filterLayout":
		choices = []string{"sidebar", "top"}
	case "videoQuality":
		choices = []string{"Automatic", "4K", "1080p"}
	case "dynamicRange":
		choices = []string{"Automatic", "Dolby Vision", "HDR", "SDR"}
	case "soundQuality":
		choices = []string{"Automatic", "Surround", "Stereo", "Lossless + Atmos"}
	case "languages":
		var p languagePreferences
		return len(value) <= 16384 && json.Unmarshal(value, &p) == nil && p.Audio != nil && p.Rules != nil
	case "order", "following":
		var ids []string
		return json.Unmarshal(value, &ids) == nil && (key != "following" || len(ids) <= 3)
	case "pins":
		var pins []struct {
			LibraryID string `json:"libraryId"`
			Title     string `json:"title"`
		}
		if json.Unmarshal(value, &pins) != nil {
			return false
		}
		for _, p := range pins {
			if p.LibraryID == "" || p.Title == "" {
				return false
			}
		}
		return true
	case "preferences":
		var p struct {
			Hidden []string          `json:"hidden"`
			Views  []json.RawMessage `json:"views"`
		}
		return json.Unmarshal(value, &p) == nil && p.Hidden != nil && p.Views != nil
	default:
		return false
	}
	var s string
	return json.Unmarshal(value, &s) == nil && slices.Contains(choices, s)
}

// A joining device seeds missing keys only. Subsequent edits replace just
// the changed keys, so independent edits from two TVs compose.
func (a *App) cinnamonSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Seed    map[string]json.RawMessage `json:"seed"`
		Changes map[string]json.RawMessage `json:"changes"`
	}
	if r.Method == http.MethodPut {
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil || json.Unmarshal(data, &body) != nil {
			http.Error(w, "invalid settings", 400)
			return
		}
		for _, fields := range []map[string]json.RawMessage{body.Seed, body.Changes} {
			for key, value := range fields {
				if !validSetting(key, value) {
					http.Error(w, "invalid setting: "+key, 400)
					return
				}
			}
		}
	}
	settings := make(map[string]json.RawMessage)
	ctx := r.Context()
	tx, err := a.store.DB().BeginTx(ctx, nil)
	if err != nil {
		http.Error(w, "settings unavailable", 500)
		return
	}
	defer tx.Rollback()
	for i, fields := range []map[string]json.RawMessage{body.Seed, body.Changes} {
		for key, value := range fields {
			query := "INSERT INTO cinnamon_settings(user_id,name,value) VALUES(?,?,?) ON CONFLICT(user_id,name) DO "
			args := []any{user.ID, key, string(value)}
			update := "UPDATE SET value=excluded.value"
			if key == "languages" {
				query = "INSERT INTO language_preferences(user_id,settings) VALUES(?,?) ON CONFLICT(user_id) DO "
				update = "UPDATE SET settings=excluded.settings"
				args = []any{user.ID, string(value)}
			}
			if i == 0 {
				update = "NOTHING"
			}
			if _, err := tx.ExecContext(ctx, query+update, args...); err != nil {
				http.Error(w, "could not save settings", 500)
				return
			}
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT name,value FROM cinnamon_settings WHERE user_id=?", user.ID)
	if err != nil {
		http.Error(w, "settings unavailable", 500)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if rows.Scan(&key, &value) != nil {
			http.Error(w, "invalid settings", 500)
			return
		}
		settings[key] = json.RawMessage(value)
	}
	if rows.Err() != nil {
		http.Error(w, "settings unavailable", 500)
		return
	}
	var languages string
	err = tx.QueryRowContext(ctx, "SELECT settings FROM language_preferences WHERE user_id=?", user.ID).Scan(&languages)
	if err == nil {
		settings["languages"] = json.RawMessage(languages)
	} else if !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "settings unavailable", 500)
		return
	}
	if tx.Commit() != nil {
		http.Error(w, "could not commit settings", 500)
		return
	}
	writeJSON(w, 200, settings)
}
