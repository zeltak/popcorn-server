# popcornd and Cinnamon

**popcornd** is the local media server. Run it on a machine with access to
your movies and TV shows. **Cinnamon** is the client for the browser, Android
TV and Android phones. The server bundles the Cinnamon web client and Studio.
You can also use the desktop mpv client or [build your own client](API.md).

The server runs without a NAS helper or acquisition service. An optional
[popcorn-watch](packaging/popcorn-watch.md) installation reports local changes
from a storage host. For acquisition, popcornd can connect directly to Sonarr
and Radarr or use the HTTP bridge with popcorn-fetch or another service.

Each account has its own watch history, resume points, watchlist, and home
layout. You can arrange shelves around what you watch: recent additions,
unfinished shows, recommendations, or filters such as genre, decade, and rating.
The web, TV, and phone apps share that layout.

The server is written in Go, stores its data in SQLite, and includes the web
client in the binary. Playback uses the original file when the client supports
it; otherwise, ffmpeg remuxes or transcodes it.

The project was previously called Popcorn. The commands, config paths, and
`POPCORN_*` environment variables still use the old name.

See [upgrading and recovering popcornd](METADATA.md) before migrating an
existing library. After the first full scan, Studio builds local inventories
in the background. Movie and show edits commit to SQLite before NFO export.

## Screenshots

### Android TV

Browse the library or open a movie for ratings, cast, and playback options.

![Cinnamon on Android TV: movie library with genre, rating, and watched filters](Screenshots/tv-cinnamon-2.png)

![Cinnamon on Android TV: movie details for 10 Cloverfield Lane](Screenshots/tv-cinnamon-3.png)

### Android phone

Browse and play on your phone, or use it to control playback on the TV.

<p>
  <img src="Screenshots/phone-cinnamon-2.png" alt="Cinnamon on Android: movie library with TV playback controls" width="280">
  <img src="Screenshots/phone-cinnamon-3.png" alt="Cinnamon on Android: movie details and playback options" width="280">
</p>

## Getting started

You need Go 1.26.3 or later, plus `ffmpeg` and `ffprobe` on your `PATH`.

```sh
git clone https://github.com/carnager/cinnamon.git
cd cinnamon
cp config.example.toml config.toml
$EDITOR config.toml
```

Set the library paths to your movie and TV folders. The example config uses
VAAPI; change `hwAccel` to `"none"` if you want CPU transcoding. Set
`scanOnStart = true` to scan your libraries when the server starts.

```sh
go run ./cmd/popcornd -config config.toml
```

Open <http://localhost:8097>. On an empty database, the server creates an admin
account. The username defaults to `admin`; set `POPCORN_ADMIN_USER` to change
it. Set `POPCORN_ADMIN_PASSWORD` before starting the server to choose the
password, or use the generated password printed once in the startup log.

To build and run the server binary:

```sh
go build -o popcornd ./cmd/popcornd
./popcornd -config config.toml
```

You can also run with environment variables alone:

```sh
POPCORN_LIBRARY=/media/movies POPCORN_LISTEN=:8097 go run ./cmd/popcornd
```

Add `POPCORN_LIBRARY_TYPE=tv` for a TV library. Set `POPCORN_LOG_LEVEL=debug`
when you need more detail about scans or playback.

## Libraries and metadata

Cinnamon reads local `.nfo` files and artwork in the layout used by
TinyMediaManager. Keep posters and backdrops beside the videos. Each library
has a type:

```toml
[[libraries]]
id = "movies"
name = "Movies"
type = "movies"
path = "/media/movies"

[[libraries]]
id = "tv"
name = "TV Shows"
type = "tv"
path = "/media/tv"
```

For TV, episode `.nfo` files supply the show title, season, episode number, and
episode title. If the show title is missing, the scanner checks `tvshow.nfo`,
then falls back to the first folder below the library root.

Use **Update Libraries** from an admin account to scan manually. Scans notice
removed files and reuse probe results for files that have not changed.
`autoScan = true` enables filesystem watching and periodic scans. A separate
reconciliation scan runs every hour by default, even with `autoScan` off;
set `reconcileInterval = "0s"` to disable it.
With `fillNewTitles = true`, titles a scan adds without an NFO or provider
IDs are filled in automatically, the same as Fill Missing in Maintenance.

For media on a NAS, [popcorn-watch](packaging/popcorn-watch.md) can run on the
storage host and notify the server when a folder changes.

## Seerr

Clients can browse and request movies and TV shows through the
[Seerr endpoints](API.md#seerr). Set `url` and `apiKey` in
`[integrations.seerr]` or set `POPCORN_SEERR_URL` and `POPCORN_SEERR_API_KEY`,
then restart popcornd. Use the Seerr base URL, such as `http://seerr:5055`,
and a key that can list users and submit requests on their behalf.

All signed-in users can browse the shared Seerr feed and submit requests.
popcornd matches usernames case-insensitively. **Unmatched users submit as
the API key owner.** Check account names before enabling this integration.
Seerr handles approval, quotas and download settings. These endpoints
operate independently of the local request queue and Studio acquisition settings.

## Optional acquisition

Open **Studio → Settings → Acquisition**. Select **Disabled** to handle
requests manually. Choose **popcorn-fetch** or **Custom bridge** for Inbox
delivery. Existing bridge installations continue to work under Custom bridge.

For direct integration, select **Sonarr / Radarr** and enable either service
or both. No adapter process is needed.

1. Enter the service base URL as seen from popcornd, including any proxy
   prefix, and its API key. Choose **Test and load profiles**.
2. Select a quality profile and a root folder for new titles. Use a folder
   that popcornd indexes. Each service can have its own mount path.
3. Review outstanding requests before saving. Saving starts dispatching
   approved requests. Stop the old downloader first if switching providers.
   Changing providers leaves jobs already submitted to the previous service
   under its control.

Sonarr handles shows by TVDB ID and Radarr handles movies by TMDB ID.
They import directly into the library, bypassing Inbox. Existing titles
keep their paths, quality profiles and monitoring settings. The optional
monitored shows setting adds missing series to Sonarr for future episodes
without requesting a backfill. Turning it off leaves those series in Sonarr.

Follow progress in **Inbox → Requests & discovery**. The server checks active
queues every 30 seconds. Availability depends on a library scan. Enable
`autoScan`, use popcorn-watch or run **Update Libraries**. For a failed
submission, check the message and the provider before approving it again.

In Cinnamon, open **Caramel** to search for a title and check availability before requesting it. Servers without Caramel keep **Discover**.
With popcorn-fetch connected at its standard webhook URL, the check shows
releases matching your quality settings. You can also request a title for
later. The native Torrent-Syndikat indexer supplies recently uploaded movies
and shows for the **Recently available** shelf. The shelf covers the last seven days of uploads that meet your quality
settings, newest first. Older titles may still be available through search.

## Clients

The web client is served at the server's root URL. The Android TV and phone
apps live in `android-tv/`; both connect to the same server and support QR
sign-in. The phone app can also act as a TV remote.

On the desktop, `popcorn-mpv` uses mpv for playback and rofi or fzf to choose
what to watch:

```sh
go run ./cmd/popcorn-mpv -server http://localhost:8097 -selector rofi
```

Use `-selector fzf` for a terminal picker. The launcher saves its login token
in `$XDG_CONFIG_HOME/popcorn/mpv.toml`, or `~/.config/popcorn/mpv.toml`.

## Playback

The server chooses direct playback, an HLS remux, an audio transcode, or a full
transcode based on the client's supported formats and bandwidth limit. Direct
playback supports HTTP range requests; transcoded playback can restart at the
requested position when you seek.

Set `hwAccel` in the server config to choose how ffmpeg transcodes video:

| Value | Behaviour |
| --- | --- |
| `none` | CPU encoding with libx264 |
| `auto` | Automatic hardware decoding, CPU encoding |
| `nvenc` | NVIDIA H.264 encoding |
| `qsv` | Intel Quick Sync H.264 encoding |
| `vaapi` | Software decoding, VAAPI H.264 encoding |

For VAAPI, set `hwDevice` to your render node, usually `/dev/dri/renderD128`.

Embedded text subtitles in Matroska files can be read directly from the file's
index. Files without a usable subtitle index fall back to ffmpeg, which can be
slow on large files. PGS and VobSub image subtitles need conversion to text for
the apps. [SUBTITLES.md](SUBTITLES.md) covers extraction and the repair and OCR
scripts.

## Trakt and discovery

Connect Trakt from your account settings to scrobble playback and access your
Trakt watchlist, history, and recommendations. You can import watched status,
watchlists, ratings, and hidden recommendations. Collection sync records which
titles are in your libraries and removes entries Cinnamon added when those
files are gone.

### Caramel

The standard `go build ./cmd/popcornd` includes Caramel. Configure
`tmdbReadAccessToken` in Popcorn or Studio and restart popcornd to enable
`/caramel/`. The web UI and Android clients share the Popcorn login.
Caramel uses the Popcorn SQLite database and user IDs. Popcorn owns the
login and Trakt credentials. Saved and Watchlist share a single list. The
library client shows playable matches, and Caramel can also save a title
before its files arrive. A matching TMDb movie or show ID connects the two.

Open **Movie mixer** from Caramel’s Home or Discover page on the web,
or from the Caramel tab on the phone and Android TV. Search for one to
four movies and select each one to add it. Remove a pick with × to try
a different combination. The mix updates as you go. Selecting a search
result in the mixer never requests or saves it.

The mixer puts films recommended for multiple picks first. It also uses
shared genres, your genre preferences and TMDb’s ranking. It skips your
picks, watched and rated movies, hidden titles and disliked genres.
The mix is temporary and uses the existing TMDb configuration.

Without a linked Trakt account, Caramel includes completed movies and
episodes from libraries the user can access. Popcorn keeps one current
position per file. Manual plays and imported history retain individual
rewatches without changing that position. The Popcorn history page includes
manual plays alongside its local or live Trakt feed.

To keep legacy Caramel bookmarks and proxies after migration, set
`caramelCompatListen` under `[server]` in the main Popcorn configuration.
Use explicit IP addresses and ports, for example `["192.168.1.10:8099"]`.
Direct visits redirect to the main listener under `/caramel/`. Proxies that
strip the prefix and send `X-Forwarded-Proto` continue to work. A legacy
`-caramel-config` file with `compat_listen` overrides this list.

#### Upgrading a two-database installation

1. Stop other processes writing to the legacy file and take consistent SQLite
   backups of both databases. Keep the previous binary and configuration.
2. Start the new daemon with the same configuration. It looks for the
   existing `<databasePath>.caramel.db` or the `database` path specified by
   `-caramel-config`. Keep any existing `[popcorn_profiles]` assignments for
   this first start. The keys are Popcorn user IDs and values are legacy
   account IDs. Unbound standalone accounts need explicit assignments.
3. The first enabled start opens the legacy file read-only, verifies the
   profile bindings and checks imported rows inside a single transaction.
   Missing configured files, unknown owners, conflicts or an unsupported
   legacy schema stop startup and roll back the discovery migration.
   No passwords, sessions or provider tokens are copied.
4. Check Saved, History and Settings. Once version 1 is present in
   `discovery_migrations`, restarts skip the legacy file. Archive it and
   back up just the Popcorn database going forward. Keep the optional
   configuration file if it supplies listener addresses or a TMDb override.

For rollback, stop the daemon and restore the matching pre-upgrade Popcorn
backup, original Caramel file, configuration and binary together. Writes
made after the upgrade will only be in the newer database. Save a copy
before rolling back.

The built UI is checked in. After editing `web/caramel`, run
`npm --prefix web/caramel ci` and `npm --prefix web/caramel run build`
and commit the updated `web/caramel-dist`. Run `scripts/check-caramel`
with Chromium installed to test the UI and daemon together.

On Android TV and the phone, **Caramel** replaces Discover. These clients use your
Popcorn session and the Trakt account linked in Cinnamon. Trending, For you,
Saved and History have separate movie and TV views. History shows the latest
100 plays of each type. Library matches respect your library permissions.

Use **Search** for TMDb search and recent releases, or **Upcoming** for
scheduled episodes and suggestions. An upload stays visible across languages
unless all its localized checks find no usable release.
Highlight a poster for a preview and press OK
to see details. Choose **Check availability** to search trackers for a movie.
TV details show a TMDb guide with library ownership. Select a season pack or
episode to check that target on the tracker. Browsing seasons uses no tracker
requests. Confirm the selection separately to submit a request.
You can also enter a target such as `S02E03` on Android to wait for a future
release. Administrators can separately enable **Monitor new episodes** for
the whole server. When there are no episodes in the library, monitoring can
also download releases uploaded in the past 14 days.

Update popcorn-fetch before deploying the TV picker on popcornd and clients.

**Requests** shows transfer progress and lets you cancel your own pending requests.
Administrators can approve or decline pending requests there.

**Caramel → Saved** shares bookmarks across clients and updates the linked Trakt watchlist. **Watchlist** shows the playable subset. **Voice** uses the
TV's speech recognition app when one is installed.

Configure `tmdbApiKey` or `tmdbReadAccessToken` for
TMDb artwork and details. Imports and request details use IMDb’s daily
ratings export without an API key. Popcornd caches the compressed file next
to the database on first use and checks for updates after 24 hours. Imports
keep the TMDb rating as a fallback. An optional `omdbApiKey` is still
supported for library details and Trakt recommendations.

Trakt app credentials are included for device sign-in. To use your own Trakt
app, set `traktClientId` and `traktClientSecret`, or the matching
`POPCORN_TRAKT_CLIENT_ID` and `POPCORN_TRAKT_CLIENT_SECRET` environment variables.
Each Cinnamon user connects their Trakt account separately.

## Installing on Arch Linux

From a checkout:

```sh
cd packaging/arch
makepkg -si
sudoedit /etc/popcorn/config.toml
sudo systemctl enable --now popcornd
popcorn-mpv -selector rofi
```

The package installs the server, desktop launcher, and systemd integration.
See [the packaging notes](packaging/arch/README.md) for details.

## Development and releases

Run the Go tests and build both Android debug APKs:

```sh
./scripts/check
```

Android builds need Java 21 and Android SDK platform 36. The script selects
`/usr/lib/jvm/java-21-openjdk` when it exists and `JAVA_HOME` is unset.
Set `POPCORN_CHECK_ANDROID=0` to run only the Go tests, or
`POPCORN_CHECK_GO=0` to build only the Android apps.

Build a release bundle with:

```sh
./scripts/release
```

Use `--server` for the server and desktop launcher, `--phone` for the phone
app, or `--androidtv` for the TV app. Flags can be combined. Bundles go into
`dist/<git-version>/` with SHA-256 checksums.

Android releases require signing credentials. By default, the build reads
`~/.local/android/release-keys/popcorn.properties`. The web admin's **App
Updates** screen accepts release APKs for clients to download.
[DEPLOYMENT.md](DEPLOYMENT.md) covers signing, release options, uploads, and
systemd setup.

## API

The clients use a JSON API under `/api/`. Authenticate with
`Authorization: Bearer <token>` or the `popcorn_token` login cookie. Health,
login, and the QR start/poll/claim routes are public; other API routes require
a login, and administrative actions require an admin account.

Useful starting points are `GET /api/libraries`, `GET /api/items`,
`GET /api/home`, and `POST /api/playback/plan`. The route list is in
[internal/server/server.go](internal/server/server.go).
