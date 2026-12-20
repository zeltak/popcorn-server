package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"popcorn/internal/auth"
)

func TestCinnamonSettings(t *testing.T) {
	app := newAuthGateTestApp(t)
	defer app.Close()
	ctx := context.Background()
	account := func(name string) int64 {
		u, err := app.auth.CreateUser(ctx, auth.CreateUserInput{Username: name, Password: "secret1"})
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	session := func(id int64) string {
		token, err := app.auth.CreateSession(ctx, id, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	alice := account("alice")
	tv1, tv2, bob := session(alice), session(alice), session(account("bob"))
	routes := app.Routes()
	request := func(token, body string, want int) map[string]any {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		req := httptest.NewRequest(method, "/api/user/cinnamon-settings", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var values map[string]any
		if want == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &values); err != nil {
				t.Fatal(err)
			}
		}
		return values
	}
	request("", "", 401)
	request(tv1, `{"seed":{"videoQuality":"4K","impatient":true,"skipSeconds":10,"playerMode":"Auto","preferences":{"hidden":[],"views":[]},"pins":[],"languages":{"audio":["en"],"subtitles":"he","rules":{"he":""}}}}`, 200)
	joined := request(tv2, `{"seed":{"videoQuality":"1080p","impatient":false,"autoplay":true}}`, 200)
	if joined["impatient"] != true || joined["videoQuality"] != "4K" || joined["autoplay"] != true {
		t.Fatal(joined)
	}
	request(tv1, `{"changes":{"skipSeconds":15}}`, 200)
	request(tv2, `{"changes":{"videoQuality":"1080p","theme":"Solarized Light"}}`, 200)
	request(tv1, `{"changes":{"theme":""}}`, 400)
	request(tv2, `{"changes":{"skipSeconds":30,"deleteLibraries":["all"]}}`, 400)
	request(tv1, `{"changes":{"playerMode":"unsupported"}}`, 400)
	got := request(tv1, "", 200)
	if got["videoQuality"] != "1080p" || got["skipSeconds"] != float64(15) || got["languages"].(map[string]any)["subtitles"] != "he" || got["theme"] != "Solarized Light" {
		t.Fatal(got)
	}
	if other := request(bob, "", 200); len(other) != 0 {
		t.Fatal(other)
	}
}
