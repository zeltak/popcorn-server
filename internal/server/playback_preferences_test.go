package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/media"
)

func TestPlaybackPreferences(t *testing.T) {
	app := newAuthGateTestApp(t)
	defer app.Close()
	ctx := context.Background()
	login := func(name string) (int64, string) {
		user, err := app.auth.CreateUser(ctx, auth.CreateUserInput{Username: name, Password: "secret1"})
		if err != nil {
			t.Fatal(err)
		}
		token, err := app.auth.CreateSession(ctx, user.ID, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return user.ID, token
	}
	id, alice := login("alice")
	_, bob := login("bob")
	api := app.Routes()
	request := func(token, path, body string) string {
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
		return strings.TrimSpace(rec.Body.String())
	}
	prefs := `{"audio":["en","he"],"subtitles":"en","rules":{"en":"he","he":"","ja":"en"}}`
	request(alice, "user/cinnamon-settings", `{"changes":{"languages":`+prefs+`}}`)
	languages := func(token string) string {
		var settings map[string]json.RawMessage
		if err := json.Unmarshal([]byte(request(token, "user/cinnamon-settings", "")), &settings); err != nil {
			t.Fatal(err)
		}
		return string(settings["languages"])
	}
	if got := languages(alice); got != prefs {
		t.Fatal(got)
	}
	if got := languages(bob); got != "" {
		t.Fatal(got)
	}
	db := app.store.DB()
	exec := func(query string, args ...any) {
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media_items(id,library_id,path,kind,title,sort_title,year,imdb_id,mtime_unix) VALUES
 (1,'a','/1','movie','Movie','movie',2020,'tt1',1),
 (2,'a','/2','movie','Movie 4K','movie',2020,'tt1',1),
 (3,'b','/3','movie','Movie','movie',2020,'tt1',1),
 (4,'a','/4','movie','Movie','movie',2020,'tt2',1)`)
	exec(`INSERT INTO media_items(id,library_id,path,kind,title,sort_title,show_title,season_number,episode_number,mtime_unix) VALUES
 (5,'a','/5','episode','One','one','Show',1,1,1),
 (6,'a','/6','episode','One','one','Show',1,1,1),
 (7,'a','/7','episode','Two','two','Show',2,1,1)`)
	for path, want := range map[string]int64{"items/1/versions": 2, "items/5/versions": 6} {
		var got []media.Item
		data := request(alice, path, "")
		if json.Unmarshal([]byte(data), &got) != nil || len(got) != 1 || got[0].ID != want {
			t.Fatal(data)
		}
	}
	check := func(token string, want int64, active bool) {
		var result struct {
			Item   media.Item
			Active bool
		}
		data := request(token, "tv/continue?libraryId=a&showTitle=Show", "")
		if json.Unmarshal([]byte(data), &result) != nil || result.Item.ID != want || result.Active != active {
			t.Fatal(data)
		}
	}
	check(alice, 5, false)
	exec("INSERT INTO playback_progress(user_id,item_id,position_ms) VALUES(?,6,100)", id)
	check(alice, 6, true)
	check(bob, 5, false)
	exec("UPDATE playback_progress SET completed=1")
	check(alice, 7, true)
	exec("INSERT INTO playback_progress(user_id,item_id,completed) VALUES(?,7,1)", id)
	check(alice, 5, false)
}

func TestContinueEpisode(t *testing.T) {
	episodes := []episodeState{
		{id: 1, season: 1, number: 1, done: true},
		{id: 2, season: 1, number: 2},
		{id: 3, season: 1, number: 3, done: true},
	}
	if id, active := continueEpisode(episodes); id != 2 || !active {
		t.Fatalf("missed episode: %d %v", id, active)
	}
	episodes[0] = episodeState{id: 1, season: 1, number: 1, position: 123, date: "2026-01-01"}
	episodes[1].position = 400
	episodes[1].date = "2026-01-02"
	if id, active := continueEpisode(episodes); id != 2 || !active {
		t.Fatalf("latest partial: %d %v", id, active)
	}
}
