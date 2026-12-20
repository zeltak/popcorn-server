// Settings: personal viewer preferences (Account, Playback, Home layout, Trakt,
// Not interested) and, for admins, library order. All other server & admin settings
// live in Cinnamon Studio (/studio/settings).
import { html, useState, useEffect, useRef, cx } from "../lib/html.js";
import { api, setToken } from "../lib/api.js";
import { useResource, invalidate, setData, clearAll } from "../lib/cache.js";
import { R } from "../lib/resources.js";
import { Link } from "../lib/router.js";
import { paths, formatBytes } from "../lib/paths.js";
import { preferences, QUALITY_OPTIONS } from "../lib/playback.js";
import { loadUserState, setItemExcluded, setShowExcluded } from "../lib/userstate.js";
import { accents, savedAccent, saveAccent } from "../lib/accent.js";
import { toast } from "../lib/toast.js";
import { Artwork } from "../ui/artwork.js";
import { Icon } from "../ui/icons.js";
import { Empty, ErrorState, SelectField } from "../ui/controls.js";

const SECTIONS = [
  { id: "", label: "Account", icon: "settings" },
  { id: "playback", label: "Playback", icon: "play" },
  { id: "home", label: "Home layout", icon: "layers" },
  { id: "trakt", label: "Trakt", icon: "history" },
  { id: "hidden", label: "Not interested", icon: "eyeOff" },
  { id: "libraries", label: "Libraries", icon: "layers", admin: true },
];

const LANGUAGES = [["de", "Deutsch"], ["en", "English"], ["fr", "Français"], ["es", "Español"], ["it", "Italiano"], ["ja", "日本語"]];

const METADATA_LANGUAGES = [
  ["en-US", "English"],
  ["de-DE", "Deutsch"],
  ["fr-FR", "Français"],
  ["es-ES", "Español"],
  ["it-IT", "Italiano"],
  ["nl-NL", "Nederlands"],
  ["pl-PL", "Polski"],
  ["pt-BR", "Português"],
  ["tr-TR", "Türkçe"],
  ["ja-JP", "日本語"],
  ["ko-KR", "한국어"],
];

const formatDate = (value) => {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? String(value || "") : date.toLocaleString([], { dateStyle: "medium", timeStyle: "short" });
};

// ---- the building blocks every section uses ---------------------------------

function Group({ title, description, children }) {
  return html`<section class="set-group">
    ${(title || description) && html`<header>${title && html`<h2>${title}</h2>`}${description && html`<p>${description}</p>`}</header>`}
    <div class="set-rows">${children}</div>
  </section>`;
}

function Row({ title, description, children, stacked = false }) {
  return html`<div class=${cx("set-row", stacked && "is-stacked")}>
    <div class="set-copy"><strong>${title}</strong>${description && html`<span>${description}</span>`}</div>
    ${children && html`<div class="set-control">${children}</div>`}
  </div>`;
}

function Switch({ checked, disabled, onChange, label }) {
  return html`<label class=${cx("switch", disabled && "is-disabled")}>
    <input type="checkbox" role="switch" aria-label=${label} checked=${checked} disabled=${disabled} onChange=${(e) => onChange(e.currentTarget.checked)} />
    <span></span>
  </label>`;
}

function TextField({ label, ...props }) {
  return html`<label class="field"><span>${label}</span><input ...${props} /></label>`;
}

// Runs an action with busy state and shows its result right under the group.
function useAction() {
  const [state, setState] = useState({ busy: null, result: null, error: "" });
  const run = async (name, action) => {
    setState({ busy: name, result: null, error: "" });
    try {
      const result = await action();
      setState({ busy: null, result: result ?? "Done.", error: "" });
    } catch (err) {
      setState({ busy: null, result: null, error: err.message || String(err) });
    }
  };
  return { ...state, run };
}

function ActionResult({ action }) {
  if (action.busy) return html`<div class="set-result is-busy" role="status"><span class="dot-spinner"></span> Working…</div>`;
  if (action.error) return html`<div class="set-result is-error" role="alert">${action.error}</div>`;
  if (!action.result) return null;
  return html`<div class="set-result" role="status">${action.result}</div>`;
}

function ActionButton({ action, name, label, primary, run, danger }) {
  return html`<button type="button" class=${cx("btn", primary ? "btn-primary" : danger ? "btn-danger" : "btn-ghost")}
    disabled=${Boolean(action.busy)} onClick=${() => action.run(name, run)}>${action.busy === name ? "Working…" : label}</button>`;
}

function Summary({ rows, samples = [] }) {
  return html`<div class="summary">
    <dl>${rows.map(([k, v]) => html`<div key=${k}><dt>${k}</dt><dd>${v}</dd></div>`)}</dl>
    ${samples.filter(([, list]) => list?.length).map(([title, list]) => html`<details key=${title}><summary>${title} <span class="count">${list.length}</span></summary>
      <ul>${list.slice(0, 40).map((value, i) => html`<li key=${i}>${value}</li>`)}</ul></details>`)}
  </div>`;
}

const watchedSummary = (s) => html`<${Summary}
  rows=${[
    ["Movies", `${s.moviesMatched || 0} of ${s.moviesSeen || 0} matched`],
    ["Episodes", `${s.episodesMatched || 0} of ${s.episodesSeen || 0} matched`],
    ["Not in this library", String((s.moviesUnmatched || 0) + (s.episodesUnmatched || 0))],
  ]}
  samples=${[["Unmatched movies", s.debug?.unmatchedMovies], ["Unmatched episodes", s.debug?.unmatchedEpisodes]]} />`;

const listSummary = (s) => html`<${Summary}
  rows=${[
    ["Entries", String(s.entriesSeen || 0)],
    ["Movies", `${s.moviesMatched || 0} of ${s.moviesSeen || 0} matched`],
    ["Shows", `${s.showsMatched || 0} of ${s.showsSeen || 0} matched`],
    ["Episodes", `${s.episodesMatched || 0} of ${s.episodesSeen || 0} matched`],
  ]}
  samples=${[["Matched", s.matched]]} />`;

async function afterImport() {
  invalidate("home");
  invalidate("watchlist");
  invalidate("history");
  invalidate("exclusions");
  await loadUserState({ force: true }).catch(() => {});
}

// ---- Account ------------------------------------------------------------------

function AvatarImage({ user, size = 64 }) {
  const initial = (user?.displayName || user?.username || "?").slice(0, 1).toUpperCase();
  return html`<span class="set-avatar" style=${`width:${size}px;height:${size}px;font-size:${size * 0.4}px`}>
    ${user?.avatar ? html`<img src=${`/api/users/${user.id}/avatar?v=${encodeURIComponent(user.avatar)}`} alt="" />` : initial}
  </span>`;
}

function AccentPicker({ userId }) {
  const [selected, setSelected] = useState(() => savedAccent(userId));
  function choose(accent) {
    setSelected(accent);
    try {
      saveAccent(userId, accent);
    } catch {
      toast("Color applied for now. Browser storage is unavailable.");
    }
  }
  return html`<${Group} title="Appearance" description="Saved for your account in this browser.">
    <${Row} title="Accent color" description=${selected[0]}>
      <div class="accent-options" role="radiogroup" aria-label="Accent color">
        ${accents.map((accent) => html`<label key=${accent[0]} title=${accent[0]} style=${{ "--swatch": accent[1] }}>
          <input type="radio" name="accent" aria-label=${accent[0]} checked=${selected === accent} onChange=${() => choose(accent)} />
          ${selected === accent && html`<${Icon} name="check" size=${19} />`}
        </label>`)}
      </div>
    <//>
  <//>`;
}

function AccountSection({ user }) {
  const { data: server } = useResource({ key: "capabilities", fetch: () => api("/api/v1/capabilities") });
  const build = new URL(import.meta.url).pathname.split("/").find((part) => part.startsWith("@"))?.slice(1) || "dev";
  const [metaLang, setMetaLang] = useState(user?.metadataLanguage || "en-US");
  const [savingLang, setSavingLang] = useState(false);

  const changeMetaLang = async (next) => {
    setMetaLang(next);
    setSavingLang(true);
    try {
      await api("/api/user/preferences", { method: "PUT", body: { metadataLanguage: next } });
      if (user) user.metadataLanguage = next;
      toast("Synopsis language saved");
    } catch (err) {
      toast(err.message || "Could not save language");
    } finally {
      setSavingLang(false);
    }
  };

  const logout = async () => {
    await api("/api/auth/logout", { method: "POST" }).catch(() => {});
    setToken("");
    clearAll();
    location.href = "/";
  };
  return html`
    <${Group}>
      <div class="set-identity">
        <${AvatarImage} user=${user} />
        <div><strong>${user.displayName || user.username}</strong><span>${user.username} · ${user.isAdmin ? "Admin" : "User"}</span></div>
        <button type="button" class="btn btn-ghost" onClick=${logout}><${Icon} name="logout" size=${18} /> Sign out</button>
      </div>
    <//>
    <${AccentPicker} key=${user.id} userId=${user.id} />
    <${Group} title="Connection">
      <${Row} title="Cinnamon web client" description=${"Build " + build} />
      <${Row} title=${"popcornd " + (server?.version || "")} description=${location.origin}>
        <a class="btn btn-ghost" href="/api/v1/docs">API reference</a>
      <//>
    <//>
    <${Group} title="Language" description="Synced across all your Cinnamon clients (web, phone, TV).">
      <${Row} title="Remote synopsis language" description=${user?.caramel ? "Used for remote synopses in Cinnamon. Caramel has its own language settings." : "Used for Discover, Upcoming recommendations, and TMDb request search."}>
        <${SelectField} label="Remote synopsis language" class="is-bare" value=${metaLang} disabled=${savingLang}
          options=${METADATA_LANGUAGES}
          onChange=${(v) => void changeMetaLang(v)} />
      <//>
    <//>
    ${user?.isAdmin && html`<${Group} title="Server administration">
      <${Row} title="Cinnamon Studio" description="Manage libraries, API keys, transcoding, scanner, users, and Android builds.">
        <a class="btn btn-primary" href="/studio/settings">Open Studio Settings</a>
      <//>
    <//>`}`;
}

// ---- Playback -----------------------------------------------------------------

function PlaybackSection() {
  const [audio, setAudio] = useState(preferences.audio());
  const [subtitle, setSubtitle] = useState(preferences.subtitle());
  const [quality, setQuality] = useState(preferences.bandwidth());
  return html`<${Group} title="Defaults" description="Saved in this browser. You can still change tracks for a single title on its page or in the player.">
    <${Row} title="Preferred audio" description="Used when a title has this language.">
      <${SelectField} label="Preferred audio" class="is-bare" value=${audio}
        options=${[["", "Track default"], ...LANGUAGES]}
        onChange=${(v) => { preferences.setAudio(v); setAudio(v); }} />
    <//>
    <${Row} title="Preferred subtitles" description="Turned on automatically when a title has them.">
      <${SelectField} label="Preferred subtitles" class="is-bare" value=${subtitle}
        options=${[["off", "Off"], ["default", "Track default"], ...LANGUAGES]}
        onChange=${(v) => { preferences.setSubtitle(v); setSubtitle(v); }} />
    <//>
    <${Row} title="Streaming quality" description="Auto plays the original when it can. A limit always transcodes.">
      <${SelectField} label="Streaming quality" class="is-bare" value=${quality ?? ""}
        options=${QUALITY_OPTIONS.map((o) => [o.kbps ?? "", o.label])}
        onChange=${(v) => { const kbps = v === "" ? null : Number(v); preferences.setBandwidth(kbps); setQuality(kbps); }} />
    <//>
  <//>`;
}

// ---- Home layout --------------------------------------------------------------

function ShelfParam({ param, entry, match, onChange }) {
  const choices = param.options?.length ? param.options : param.choices;
  const value = entry.params[param.name] || param.default || (choices?.[0] ?? "");
  const write = (name, next, fallback) => {
    const params = { ...entry.params };
    const clean = String(next ?? "").trim();
    if (clean && clean !== fallback) params[name] = clean;
    else delete params[name];
    onChange({ ...entry, params });
  };
  const type = param.type === "int" || param.type === "number" ? "number" : "text";
  return html`<div class="shelf-param">
    ${choices?.length
      ? html`<${SelectField} label=${param.label || param.name} value=${value}
          options=${choices.map((o) => [o, o === "" ? "Any" : param.suffix ? `${o} ${param.suffix}` : o])}
          onChange=${(v) => write(param.name, v)} />`
      : html`<${TextField} label=${param.label || param.name} type=${type} value=${entry.params[param.name] || param.default || ""}
          min=${param.type === "int" ? 1 : param.type === "number" ? 0 : undefined} step=${param.type === "number" ? 0.5 : undefined}
          placeholder=${param.multi ? (param.required ? "required, comma separated" : "any of these, comma separated") : param.required ? "required" : ""}
          onChange=${(e) => write(param.name, e.currentTarget.value)} />`}
    ${match && html`<${SelectField} label="Match" value=${entry.params[match.name] || match.default || "any"}
      options=${(match.options || []).map((o) => [o, o === "all" ? "all of them" : "any of them"])}
      onChange=${(v) => write(match.name, v, match.default)} />`}
  </div>`;
}

function ShelfRow({ entry, definition, index, count, update, move, remove }) {
  const [open, setOpen] = useState(false);
  const params = definition?.params || [];
  const byName = new Map(params.map((p) => [p.name, p]));
  const visible = params.filter((p) => !p.hidden);
  return html`<li class=${cx("shelf-edit", !entry.enabled && "is-off")}>
    <div class="shelf-edit-main">
      <span class="shelf-move">
        <button type="button" class="btn btn-icon" aria-label="Move up" disabled=${index === 0} onClick=${() => move(index, -1)}><${Icon} name="chevronLeft" class="rot-up" size=${16} /></button>
        <button type="button" class="btn btn-icon" aria-label="Move down" disabled=${index === count - 1} onClick=${() => move(index, 1)}><${Icon} name="chevronLeft" class="rot-down" size=${16} /></button>
      </span>
      <div class="set-copy">
        <strong>${entry.title || definition?.label || entry.type}</strong>
        <span>${definition ? definition.description || "" : "This server no longer offers this shelf."}</span>
      </div>
      <span class="shelf-tools">
        ${visible.length > 0 && html`<button type="button" class=${cx("btn", "btn-text", open && "is-on")} aria-expanded=${open} onClick=${() => setOpen(!open)}><${Icon} name="sliders" size=${17} /> Options</button>`}
        <button type="button" class="btn btn-text" onClick=${() => remove(index)}>Remove</button>
        <${Switch} label=${`Show ${definition?.label || entry.type}`} checked=${entry.enabled} onChange=${(on) => update(index, { ...entry, enabled: on })} />
      </span>
    </div>
    ${open && html`<div class="shelf-params">
      ${visible.map((p) => html`<${ShelfParam} key=${p.name} param=${p} entry=${entry} match=${byName.get(p.matchParam)} onChange=${(next) => update(index, next)} />`)}
    </div>`}
  </li>`;
}

function HomeLayoutSection() {
  const { data: catalog, error: catalogError } = useResource(R.homeCatalog());
  const { data: layout, error } = useResource(R.homeLayout());
  const [draft, setDraft] = useState(null);
  const [dirty, setDirty] = useState(false);
  const action = useAction();

  const types = new Map((catalog?.sections || []).map((e) => [e.type, e]));
  const isHero = (s) => types.get(s.type)?.layout === "hero";

  // The hero draws at the top of home wherever it sits, so it is carried
  // through untouched rather than listed as a shelf you can move.
  useEffect(() => {
    if (!catalog || !layout || dirty) return;
    setDraft((layout.sections || []).filter((s) => !isHero(s)).map((s) => ({ ...s, params: { ...(s.params || {}) } })));
  }, [catalog, layout]);

  if (error || catalogError) return html`<${ErrorState} error=${error || catalogError} />`;
  if (!draft) return html`<div class="set-loading"></div>`;

  const change = (next) => { setDraft(next); setDirty(true); };
  const update = (i, entry) => change(draft.map((e, j) => (j === i ? entry : e)));
  const move = (i, delta) => {
    const next = [...draft];
    next.splice(i + delta, 0, next.splice(i, 1)[0]);
    change(next);
  };
  const remove = (i) => change(draft.filter((_, j) => j !== i));
  const add = (type) => {
    const entry = types.get(type);
    if (!entry) return;
    const params = {};
    for (const p of entry.params || []) if (p.default) params[p.name] = p.default;
    change([...draft, { id: "", type, enabled: true, title: "", params }]);
  };
  const addable = (catalog.sections || []).filter((e) => e.layout !== "hero" && (e.repeatable || !draft.some((s) => s.type === e.type)));
  const save = () => action.run("save", async () => {
    const pinned = (layout.sections || []).filter(isHero);
    const sections = [...pinned, ...draft].map(({ id, type, enabled, title, params }) => ({ id, type, enabled, title, params }));
    await api("/api/home/layout", { method: "PUT", body: { sections } });
    setDirty(false);
    invalidate("settings:home:layout");
    invalidate("home");
    return "Saved. Home uses this layout on every device you sign in from.";
  });
  const reset = () => action.run("reset", async () => {
    await api("/api/home/layout", { method: "DELETE" });
    setDirty(false);
    setDraft(null);
    invalidate("settings:home:layout");
    invalidate("home");
    return "Back to the default layout.";
  });

  return html`<${Group} title="Shelves" description=${layout.source === "user" ? "Your layout, used on every device you sign in from." : "Currently the default layout. Saving makes it your own, on every device."}>
    ${draft.length === 0 && html`<${Empty} title="No shelves">Add one below, or reset to the default layout.<//>`}
    <ul class="shelf-list">
      ${draft.map((entry, i) => html`<${ShelfRow} key=${`${entry.id || entry.type}:${i}`} entry=${entry} definition=${types.get(entry.type)} index=${i} count=${draft.length} update=${update} move=${move} remove=${remove} />`)}
    </ul>
    <div class="set-actions">
      <span class="select-wrap"><select aria-label="Add a shelf" value="" onChange=${(e) => { add(e.currentTarget.value); e.currentTarget.value = ""; }}>
        <option value="">Add a shelf…</option>
        ${addable.map((e) => html`<option key=${e.type} value=${e.type}>${e.label}</option>`)}
      </select><${Icon} name="chevronDown" size=${16} /></span>
      <span class="set-spacer"></span>
      <button type="button" class="btn btn-ghost" disabled=${Boolean(action.busy)} onClick=${reset}>Reset to default</button>
      <button type="button" class="btn btn-primary" disabled=${Boolean(action.busy) || !dirty} onClick=${save}>${dirty ? "Save layout" : "Saved"}</button>
    </div>
    <${ActionResult} action=${action} />
  <//>`;
}

// ---- Trakt --------------------------------------------------------------------

function TraktLink({ onLinked }) {
  const [device, setDevice] = useState(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const stop = useRef(false);
  useEffect(() => () => { stop.current = true; }, []);

  // Poll until the code is authorized or expires, so nobody has to come back
  // and press a button.
  useEffect(() => {
    if (!device) return undefined;
    let timer = 0;
    const deadline = Date.now() + (device.expires_in || 600) * 1000;
    const tick = async () => {
      if (stop.current) return;
      if (Date.now() > deadline) {
        setDevice(null);
        setError("The code expired. Start again.");
        return;
      }
      try {
        const result = await api("/api/trakt/device/token", { method: "POST", body: { deviceCode: device.device_code } });
        if (result?.connected) {
          onLinked();
          return;
        }
      } catch (err) {
        setDevice(null);
        setError(err.message);
        return;
      }
      timer = setTimeout(tick, Math.max(2, device.interval || 5) * 1000);
    };
    timer = setTimeout(tick, Math.max(2, device.interval || 5) * 1000);
    return () => clearTimeout(timer);
  }, [device]);

  const start = async () => {
    setBusy(true);
    setError("");
    try {
      setDevice(await api("/api/trakt/device", { method: "POST" }));
    } catch (err) {
      setError(err.message);
    } finally {
      setBusy(false);
    }
  };

  if (device) {
    const url = device.verification_url || device.verification_url_complete || "https://trakt.tv/activate";
    return html`<div class="trakt-code-box">
      <span>Open Trakt and enter this code:</span>
      <code>${device.user_code}</code>
      <a class="btn btn-primary" href=${url} target="_blank" rel="noreferrer">Open Trakt</a>
      <small><span class="dot-spinner"></span> Waiting for you to confirm. This page updates by itself.</small>
    </div>`;
  }
  return html`<button type="button" class="btn btn-primary" disabled=${busy} onClick=${start}>Link account</button>
    ${error && html`<span class="set-inline-error" role="alert">${error}</span>`}`;
}

function TraktSection() {
  const { data: status, error } = useResource(R.traktStatus());
  const action = useAction();
  const fileRef = useRef(null);
  const [fileCount, setFileCount] = useState(0);
  if (error) return html`<${ErrorState} error=${error} />`;
  if (!status) return html`<div class="set-loading"></div>`;
  const refresh = () => invalidate("settings:trakt");
  const disconnect = async () => {
    if (!confirm("Disconnect this user from Trakt?")) return "Still connected.";
    await api("/api/trakt", { method: "DELETE" });
    refresh();
    return "Disconnected.";
  };
  const sync = (prune) => async () => {
    const s = await api(`/api/trakt/sync-collection${prune ? "?prune=1" : ""}`, { method: "POST" });
    const parts = [];
    if (s.movies) parts.push(`${s.movies} movies`);
    if (s.episodes) parts.push(`${s.episodes} episodes from ${s.shows} shows`);
    if (s.removed) parts.push(`removed ${s.removed} no longer here`);
    const limit = s.limitReached ? ` Trakt stopped accepting more: a free account caps how much it will hold${s.upgradeUrl ? ` (${s.upgradeUrl})` : ""}.` : "";
    if (!parts.length) return `${s.alreadyCollected ? `Trakt already had ${s.alreadyCollected} of your titles.` : "Nothing to send."}${limit}`;
    return `Collected ${parts.join(" · ")}${s.alreadyCollected ? ` · ${s.alreadyCollected} already there` : ""}${s.skipped ? ` · ${s.skipped} could not be identified` : ""}.${limit}`;
  };
  const upload = async () => {
    const files = fileRef.current?.files;
    if (!files?.length) return "Choose a Trakt export zip or JSON files first.";
    const form = new FormData();
    for (const file of files) form.append("files", file, file.webkitRelativePath || file.name);
    const summary = await api("/api/trakt/import-export-upload", { method: "POST", body: form });
    await afterImport();
    return watchedSummary(summary);
  };
  return html`
    <${Group} title="Account">
      <${Row} title=${status.connected ? "Connected" : "Not connected"}
        description=${status.connected ? (status.expiresAt ? `Token valid until ${formatDate(status.expiresAt)}` : "") : status.configured ? "Link Trakt to sync what you watch, your watchlist and your ratings." : "Configure your Trakt Client ID in Cinnamon Studio → Settings → Integrations."}>
        ${status.configured && (status.connected
          ? html`<${ActionButton} action=${action} name="disconnect" label="Disconnect" danger run=${disconnect} />`
          : html`<${TraktLink} onLinked=${() => { refresh(); toast("Trakt account linked."); }} />`)}
      <//>
    <//>
    ${status.configured && status.connected && html`
      <${Group} title="Import from Trakt" description="Bring what Trakt knows into Cinnamon. Nothing is removed.">
        <${Row} title="Seen status" description="Marks everything you watched on Trakt as seen.">
          <${ActionButton} action=${action} name="seen" label="Import" run=${async () => { const s = await api("/api/trakt/import-watched", { method: "POST" }); await afterImport(); return watchedSummary(s); }} />
        <//>
        <${Row} title="Watchlist">
          <${ActionButton} action=${action} name="watchlist" label="Import" run=${async () => { const s = await api("/api/trakt/import-watchlist", { method: "POST" }); await afterImport(); return listSummary(s); }} />
        <//>
        <${Row} title="Ratings">
          <${ActionButton} action=${action} name="ratings" label="Import" run=${async () => { const s = await api("/api/trakt/import-ratings", { method: "POST" }); await afterImport(); return listSummary(s); }} />
        <//>
        <${Row} title="Not interested" description="Titles you hid from Trakt's recommendations.">
          <${ActionButton} action=${action} name="hidden" label="Import" run=${async () => { const s = await api("/api/trakt/import-recommendation-exclusions", { method: "POST" }); await afterImport(); return `Imported ${s.moviesImported || 0} movies and ${s.showsImported || 0} shows${s.unmatched ? ` · ${s.unmatched} not in this library` : ""}.`; }} />
        <//>
      <//>
      <${Group} title="Send your library to Trakt" description="Marks your libraries as collected, so Trakt stops recommending films you already have. Removing takes back only entries Cinnamon added.">
        <${Row} title="Collection">
          <${ActionButton} action=${action} name="sync" label="Sync library" run=${sync(false)} />
          <${ActionButton} action=${action} name="prune" label="Sync and remove deleted" run=${sync(true)} />
        <//>
      <//>`}
    <${Group} title="Import a Trakt export" description="Upload the export zip or its JSON files. Works without linking an account.">
      <${Row} title=${fileCount ? `${fileCount} file${fileCount === 1 ? "" : "s"} selected` : "Export files"}>
        <input ref=${fileRef} type="file" multiple hidden accept=".zip,.json,application/zip,application/json" onChange=${(e) => setFileCount(e.currentTarget.files.length)} />
        <button type="button" class="btn btn-ghost" onClick=${() => fileRef.current?.click()}>Choose files</button>
        <${ActionButton} action=${action} name="upload" label="Upload" run=${upload} />
      <//>
    <//>
    <${ActionResult} action=${action} />`;
}

// ---- Not interested -----------------------------------------------------------

function HiddenSection() {
  const { data: entries, error } = useResource(R.exclusions());
  if (error) return html`<${ErrorState} error=${error} />`;
  if (!entries) return html`<div class="set-loading"></div>`;
  const restore = async (entry) => {
    setData("exclusions", (list) => list.filter((e) => e.key !== entry.key));
    try {
      if (entry.item) await setItemExcluded(entry.item, false);
      else if (entry.show) await setShowExcluded(entry.show, false);
    } catch {
      invalidate("exclusions");
    }
  };
  if (!entries.length) return html`<${Empty} title="Nothing hidden">Titles you mark as Not interested appear here.<//>`;
  return html`<${Group} title=${`${entries.length} hidden`} description="Left out of every recommendation. Their files stay in the library.">
    <ul class="hidden-list">
      ${entries.map((entry) => {
        const subject = entry.item || entry.show || {};
        return html`<li key=${entry.key}>
          <div class="hidden-art"><${Artwork} item=${subject} kind="poster" width=${160} /></div>
          <div class="set-copy"><strong>${subject.title || "Unavailable title"}</strong>
            <span title=${entry.path}>${[entry.path, formatBytes(entry.sizeBytes)].filter(Boolean).join(" · ")}</span></div>
          <button type="button" class="btn btn-ghost" onClick=${() => restore(entry)}>Restore</button>
        </li>`;
      })}
    </ul>
  <//>`;
}

// ---- Page ---------------------------------------------------------------------

// Admins set the order libraries appear in: the top bar here, Studio, home and
// every client that lists libraries.
function LibraryOrderSection() {
  const { data: libraries, error } = useResource(R.libraries());
  const [draft, setDraft] = useState(null);
  const [dirty, setDirty] = useState(false);
  const action = useAction();

  useEffect(() => {
    if (libraries && !dirty) setDraft(libraries.map(({ id, name, type }) => ({ id, name, type })));
  }, [libraries]);

  if (error) return html`<${ErrorState} error=${error} />`;
  if (!draft) return html`<div class="set-loading"></div>`;

  const move = (i, delta) => {
    const next = [...draft];
    next.splice(i + delta, 0, next.splice(i, 1)[0]);
    setDraft(next);
    setDirty(true);
  };
  const save = () => action.run("save", async () => {
    await api("/api/admin/libraries/reorder", { method: "POST", body: { ids: draft.map((l) => l.id) } });
    setDirty(false);
    invalidate("libraries");
    invalidate("home");
    return "Saved. Libraries appear in this order for everyone.";
  });
  const undo = () => {
    setDirty(false);
    setDraft(libraries.map(({ id, name, type }) => ({ id, name, type })));
  };

  return html`<${Group} title="Library order" description="The order libraries appear in the top bar, in Studio and on home, for every user.">
    ${draft.length === 0 && html`<${Empty} title="No libraries">Add libraries in Cinnamon Studio.<//>`}
    <ul class="shelf-list">
      ${draft.map((lib, i) => html`<li key=${lib.id} class="shelf-edit">
        <div class="shelf-edit-main">
          <span class="shelf-move">
            <button type="button" class="btn btn-icon" aria-label=${`Move ${lib.name} up`} disabled=${i === 0} onClick=${() => move(i, -1)}><${Icon} name="chevronLeft" class="rot-up" size=${16} /></button>
            <button type="button" class="btn btn-icon" aria-label=${`Move ${lib.name} down`} disabled=${i === draft.length - 1} onClick=${() => move(i, 1)}><${Icon} name="chevronLeft" class="rot-down" size=${16} /></button>
          </span>
          <div class="set-copy"><strong>${lib.name}</strong><span>${lib.type === "tv" ? "TV shows" : "Movies"} · ${lib.id}</span></div>
        </div>
      </li>`)}
    </ul>
    <div class="set-actions">
      <span class="set-spacer"></span>
      <button type="button" class="btn btn-ghost" disabled=${Boolean(action.busy) || !dirty} onClick=${undo}>Undo changes</button>
      <button type="button" class="btn btn-primary" disabled=${Boolean(action.busy) || !dirty} onClick=${save}>${dirty ? "Save order" : "Saved"}</button>
    </div>
    <${ActionResult} action=${action} />
  <//>`;
}

export function SettingsView({ section = "", user }) {
  const sections = SECTIONS.filter((s) => !s.admin || user?.isAdmin);
  const current = sections.find((s) => s.id === section) || sections[0];
  return html`<main class="page settings">
    <header class="page-head"><h1 class="display">Settings</h1></header>
    <div class="set-layout">
      <nav class="set-nav" aria-label="Settings sections">
        ${sections.map((s) => html`<${Link} key=${s.id} href=${paths.settings(s.id)} class=${cx("set-link", s.id === current.id && "is-active")} aria-current=${s.id === current.id ? "page" : undefined}>
          <${Icon} name=${s.icon} size=${18} /> ${s.label}
        <//>`)}
      </nav>
      <div class="set-panel" key=${current.id}>
        <h2 class="set-title">${current.label}</h2>
        ${current.id === "" && html`<${AccountSection} user=${user} />`}
        ${current.id === "playback" && html`<${PlaybackSection} />`}
        ${current.id === "home" && html`<${HomeLayoutSection} />`}
        ${current.id === "trakt" && html`<${TraktSection} />`}
        ${current.id === "hidden" && html`<${HiddenSection} />`}
        ${current.id === "libraries" && html`<${LibraryOrderSection} />`}
      </div>
    </div>
  </main>`;
}
