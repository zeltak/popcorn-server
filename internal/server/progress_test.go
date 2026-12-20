package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/media"
)

func TestResumeEvidenceThresholdRequiresSettledPlayback(t *testing.T) {
	if got, want := resumeEvidenceThreshold(2*60*60_000), int64(30_000); got != want {
		t.Fatalf("movie threshold = %d, want %d", got, want)
	}
	if got, want := resumeEvidenceThreshold(5*60_000), int64(30_000); got != want {
		t.Fatalf("short video threshold = %d, want %d", got, want)
	}
}

func TestCompletionEvidenceThresholdRejectsEndSampling(t *testing.T) {
	if got, want := completionEvidenceThreshold(2*60*60_000), int64(5*60_000); got != want {
		t.Fatalf("movie threshold = %d, want %d", got, want)
	}
	if got, want := completionEvidenceThreshold(6*60_000), int64(2*60_000); got != want {
		t.Fatalf("short video threshold = %d, want %d", got, want)
	}
}

func TestAdminUserProgressIsAdminOnly(t *testing.T) {
	app := newAuthGateTestApp(t)
	ctx := context.Background()
	admin, err := app.auth.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "secret1", IsAdmin: true})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	viewer, err := app.auth.CreateUser(ctx, auth.CreateUserInput{Username: "viewer", Password: "secret1"})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	if err := app.store.UpsertItem(ctx, media.Item{LibraryID: "movies", Kind: "movie", Title: "Dune", Path: "/m/dune.mkv"}); err != nil {
		t.Fatalf("upsert item: %v", err)
	}
	items, err := app.store.AllItems(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %v, %v", items, err)
	}
	itemID := items[0].ID
	if _, err := app.store.SaveProgress(ctx, viewer.ID, itemID, 100, 100, true); err != nil {
		t.Fatalf("save progress: %v", err)
	}

	get := func(userID int64) *httptest.ResponseRecorder {
		token, err := app.auth.CreateSession(ctx, userID, time.Hour)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/users/%d/progress", viewer.ID), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		app.Routes().ServeHTTP(rec, req)
		return rec
	}

	if rec := get(viewer.ID); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	rec := get(admin.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status = %d: %s", rec.Code, rec.Body.String())
	}
	var got []media.PlaybackProgress
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 1 || got[0].ItemID != itemID || !got[0].Completed {
		t.Fatalf("progress = %+v, want viewer's completed item", got)
	}
}
