package server

import (
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IMDb publishes daily TSV dumps for personal, non-commercial use
// (https://developer.imdb.com/non-commercial-datasets/). Cinnamon keeps
// title.ratings — every title's rating and vote count — in a local table and
// refreshes it weekly, so IMDb ratings need no API key and no per-title calls.
// It is off unless POPCORN_IMDB_DATASET=on.

const (
	imdbRatingsKey      = "cinnamon.imdbRatingsFetchedAt"
	imdbRatingsInterval = 7 * 24 * time.Hour
)

var imdbRatingsURL = "https://datasets.imdbws.com/title.ratings.tsv.gz"

var imdbHTTP = &http.Client{Timeout: 5 * time.Minute}

func (a *App) ensureIMDbTables(ctx context.Context) error {
	_, err := a.store.DB().ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS imdb_dataset_ratings (
	tconst TEXT PRIMARY KEY,
	rating REAL NOT NULL,
	votes INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS tmdb_imdb_map (
	media_type TEXT NOT NULL,
	tmdb_id INTEGER NOT NULL,
	imdb_id TEXT NOT NULL DEFAULT '',
	resolved_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (media_type, tmdb_id)
);`)
	return err
}

func imdbDatasetEnabled() bool {
	return os.Getenv("POPCORN_IMDB_DATASET") == "on"
}

// imdbDatasetWorker loads the ratings file at startup when it is missing or a
// week old, then checks again every day.
func (a *App) imdbDatasetWorker() {
	if !imdbDatasetEnabled() {
		return
	}
	wait := 20 * time.Second
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(wait):
		}
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
		if err := a.refreshIMDbRatings(ctx, false); err != nil {
			a.log.Warn("imdb ratings dataset refresh failed", "error", err)
		}
		cancel()
		wait = 24 * time.Hour
	}
}

func (a *App) refreshIMDbRatings(ctx context.Context, force bool) error {
	if err := a.ensureIMDbTables(ctx); err != nil {
		return err
	}
	db := a.store.DB()
	if !force {
		var last string
		_ = db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, imdbRatingsKey).Scan(&last)
		if at, err := time.Parse(time.RFC3339, last); err == nil && time.Since(at) < imdbRatingsInterval {
			return nil
		}
	}
	started := time.Now()
	// Download first so no database transaction waits on the network.
	file, err := downloadIMDbRatings(ctx)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gz.Close()

	// Fill a staging table in short transactions, then swap it in at once so
	// readers never see a partial table.
	if _, err := db.ExecContext(ctx, `DROP TABLE IF EXISTS imdb_dataset_ratings_new;
CREATE TABLE imdb_dataset_ratings_new (
	tconst TEXT PRIMARY KEY,
	rating REAL NOT NULL,
	votes INTEGER NOT NULL
) WITHOUT ROWID;`); err != nil {
		return err
	}
	// After a successful swap the staging table is gone; otherwise drop it.
	defer db.ExecContext(ctx, `DROP TABLE IF EXISTS imdb_dataset_ratings_new`)
	scanner := bufio.NewScanner(gz)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	rows := 0
	for more := true; more; {
		batch := 0
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for batch < 5000 {
			if more = scanner.Scan(); !more {
				break
			}
			tconst, rating, votes, ok := parseIMDbRatingLine(scanner.Text())
			if !ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO imdb_dataset_ratings_new(tconst, rating, votes) VALUES (?, ?, ?)`, tconst, rating, votes); err != nil {
				_ = tx.Rollback()
				return err
			}
			batch++
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		rows += batch
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if rows < 100_000 {
		return fmt.Errorf("imdb dataset: only %d rows, keeping the previous copy", rows)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DROP TABLE imdb_dataset_ratings;
ALTER TABLE imdb_dataset_ratings_new RENAME TO imdb_dataset_ratings;`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, imdbRatingsKey, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	discoverCache.clear()
	a.log.Info("imdb ratings dataset loaded", "titles", rows, "elapsed", time.Since(started).Round(time.Second))
	return nil
}

// downloadIMDbRatings saves the gzipped ratings file to a temporary file and
// returns it rewound; the caller removes it.
func downloadIMDbRatings(ctx context.Context) (*os.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, imdbRatingsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Cinnamon/1.0 (personal media server)")
	resp, err := imdbHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("imdb dataset: HTTP %d", resp.StatusCode)
	}
	file, err := os.CreateTemp("", "imdb-ratings-*.tsv.gz")
	if err != nil {
		return nil, err
	}
	if _, err = io.Copy(file, resp.Body); err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return file, nil
}

// parseIMDbRatingLine reads "tt0000001\t5.7\t2150"; the header and malformed
// lines are rejected.
func parseIMDbRatingLine(line string) (string, float64, int, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 3 || !strings.HasPrefix(parts[0], "tt") {
		return "", 0, 0, false
	}
	rating, err := strconv.ParseFloat(parts[1], 64)
	if err != nil || rating <= 0 {
		return "", 0, 0, false
	}
	votes, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", 0, 0, false
	}
	return parts[0], rating, votes, true
}

// imdbRating looks a title up in the local dataset.
func (a *App) imdbRating(ctx context.Context, imdbID string) (float64, int, bool) {
	imdbID = strings.TrimSpace(imdbID)
	if !strings.HasPrefix(imdbID, "tt") {
		return 0, 0, false
	}
	var rating float64
	var votes int
	err := a.store.DB().QueryRowContext(ctx, `SELECT rating, votes FROM imdb_dataset_ratings WHERE tconst = ?`, imdbID).Scan(&rating, &votes)
	return rating, votes, err == nil
}

// imdbRatings looks up many titles at once.
func (a *App) imdbRatings(ctx context.Context, ids []string) map[string][2]float64 {
	out := map[string][2]float64{}
	for start := 0; start < len(ids); start += 400 {
		chunk := ids[start:min(len(ids), start+400)]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := a.store.DB().QueryContext(ctx,
			`SELECT tconst, rating, votes FROM imdb_dataset_ratings WHERE tconst IN (?`+strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return out
		}
		for rows.Next() {
			var id string
			var rating float64
			var votes int
			if rows.Scan(&id, &rating, &votes) == nil {
				out[id] = [2]float64{rating, float64(votes)}
			}
		}
		rows.Close()
	}
	return out
}

// --- TMDb → IMDb ids for career credits ---

var imdbResolving sync.Map // "movie:123" → struct{} while a lookup is running

// imdbIDsFor maps TMDb credits to IMDb ids: stored answers first, then Seerr
// lookups (8 at a time) until the budget runs out; the rest finish in the
// background so the next visit has them.
func (a *App) imdbIDsFor(ctx context.Context, credits []careerCredit, budget time.Duration) map[string]string {
	ids := map[string]string{}
	if a.ensureIMDbTables(ctx) != nil {
		return ids
	}
	var wanted []careerCredit
	seen := map[string]bool{}
	for _, c := range credits {
		key := c.MediaType + ":" + strconv.Itoa(c.TMDbID)
		if seen[key] || c.TMDbID == 0 {
			continue
		}
		seen[key] = true
		wanted = append(wanted, c)
	}
	for start := 0; start < len(wanted); start += 400 {
		chunk := wanted[start:min(len(wanted), start+400)]
		args := make([]any, len(chunk))
		for i, c := range chunk {
			args[i] = c.TMDbID
		}
		rows, err := a.store.DB().QueryContext(ctx,
			`SELECT media_type, tmdb_id, imdb_id FROM tmdb_imdb_map WHERE tmdb_id IN (?`+strings.Repeat(",?", len(chunk)-1)+`)`, args...)
		if err != nil {
			return ids
		}
		for rows.Next() {
			var mediaType, id string
			var tmdbID int
			if rows.Scan(&mediaType, &tmdbID, &id) == nil && seen[mediaType+":"+strconv.Itoa(tmdbID)] {
				ids[mediaType+":"+strconv.Itoa(tmdbID)] = id
			}
		}
		rows.Close()
	}
	var missing []careerCredit
	for _, c := range wanted {
		if _, ok := ids[c.MediaType+":"+strconv.Itoa(c.TMDbID)]; !ok {
			missing = append(missing, c)
		}
	}
	if len(missing) == 0 || !a.seerrConfigured() {
		return ids
	}
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		bg, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
		defer cancel()
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, c := range missing {
			if bg.Err() != nil {
				break
			}
			key := c.MediaType + ":" + strconv.Itoa(c.TMDbID)
			if _, busy := imdbResolving.LoadOrStore(key, struct{}{}); busy {
				continue
			}
			wg.Add(1)
			sem <- struct{}{}
			go func(c careerCredit, key string) {
				defer wg.Done()
				defer func() { <-sem; imdbResolving.Delete(key) }()
				id, ok := a.resolveIMDbID(bg, c.MediaType, c.TMDbID)
				if !ok {
					return
				}
				_, _ = a.store.DB().ExecContext(bg, `INSERT OR REPLACE INTO tmdb_imdb_map(media_type, tmdb_id, imdb_id) VALUES (?, ?, ?)`, c.MediaType, c.TMDbID, id)
				mu.Lock()
				ids[key] = id
				mu.Unlock()
			}(c, key)
		}
		wg.Wait()
	}()
	select {
	case <-done:
	case <-time.After(budget):
	case <-ctx.Done():
	}
	mu.Lock()
	defer mu.Unlock()
	out := make(map[string]string, len(ids))
	for k, v := range ids {
		out[k] = v
	}
	return out
}

// resolveIMDbID asks Seerr for a title's IMDb id. ok is false only on errors,
// so titles without an IMDb page are remembered as "" and not asked again.
func (a *App) resolveIMDbID(ctx context.Context, mediaType string, tmdbID int) (string, bool) {
	switch mediaType {
	case "movie":
		var movie struct {
			IMDbID string `json:"imdbId"`
		}
		if err := a.seerrDo(ctx, http.MethodGet, "movie/"+strconv.Itoa(tmdbID), nil, nil, &movie); err != nil {
			return "", false
		}
		return movie.IMDbID, true
	case "tv":
		var tv struct {
			ExternalIDs struct {
				IMDbID string `json:"imdbId"`
			} `json:"externalIds"`
		}
		if err := a.seerrDo(ctx, http.MethodGet, "tv/"+strconv.Itoa(tmdbID), nil, nil, &tv); err != nil {
			return "", false
		}
		return tv.ExternalIDs.IMDbID, true
	}
	return "", true
}

// attachIMDbRatings fills IMDb ratings on credits from the dataset.
func (a *App) attachIMDbRatings(ctx context.Context, lists ...[]careerCredit) {
	if !imdbDatasetEnabled() {
		return
	}
	var all []careerCredit
	for _, list := range lists {
		all = append(all, list...)
	}
	if len(all) == 0 {
		return
	}
	ids := a.imdbIDsFor(ctx, all, 4*time.Second)
	var tconsts []string
	for _, id := range ids {
		if id != "" {
			tconsts = append(tconsts, id)
		}
	}
	ratings := a.imdbRatings(ctx, tconsts)
	for _, list := range lists {
		for i := range list {
			id := ids[list[i].MediaType+":"+strconv.Itoa(list[i].TMDbID)]
			if r, ok := ratings[id]; ok {
				list[i].IMDbID, list[i].IMDb, list[i].IMDbVotes = id, r[0], int(r[1])
			}
		}
	}
}

// applyIMDbDataset overrides a ratings view with the dataset's current numbers.
func (a *App) applyIMDbDataset(ctx context.Context, imdbID string, out *ratingsView) {
	if !imdbDatasetEnabled() {
		return
	}
	if rating, votes, ok := a.imdbRating(ctx, imdbID); ok {
		out.IMDb, out.IMDbVotes = rating, votes
	}
}

// showIMDbID finds a series' IMDb id through Seerr when its NFO has none.
func (a *App) showIMDbID(ctx context.Context, tmdbID string) string {
	n, err := strconv.Atoi(tmdbID)
	if err != nil || n == 0 {
		return ""
	}
	ids := a.imdbIDsFor(ctx, []careerCredit{{MediaType: "tv", TMDbID: n}}, 5*time.Second)
	return ids["tv:"+tmdbID]
}
