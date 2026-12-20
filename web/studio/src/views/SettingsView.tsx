import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  Copy,
  Cpu,
  Folder,
  FolderOpen,
  HardDrive,
  KeyRound,
  Link2,
  Lock,
  Plus,
  RefreshCw,
  Save,
  Smartphone,
  Trash2,
  Upload,
  Users,
  XCircle,
} from "lucide-react";
import { api, q } from "../lib/api";
import { cx, formatBytes } from "../lib/format";
import type {
  AcquisitionConfig,
  ArrEndpoint,
  AdminLibrariesResponse,
  AdminLibrary,
  AdminSettings,
  AppBuildInfo,
  AppBuildsResponse,
  BrowseResponse,
  User,
} from "../lib/types";
import { Button } from "../components/ui";
import { useToast } from "../components/Toast";

export type SettingsSection =
  | "libraries"
  | "integrations"
  | "acquisition"
  | "transcode"
  | "scanner"
  | "users"
  | "apps";

const inputCls =
  "h-8 w-full rounded-md border border-line-strong bg-panel px-2.5 text-xs text-ink outline-none focus:border-accent disabled:opacity-50";

function EnvLockBadge({ locked }: { locked?: boolean }) {
  if (!locked) return null;
  return (
    <span
      title="Controlled by an environment variable — edit the service environment to change this."
      className="inline-flex items-center gap-1 rounded border border-warn/35 bg-warn/10 px-1.5 py-0.5 text-[11.5px] font-medium text-warn"
    >
      <Lock className="h-2.5 w-2.5" />
      Env
    </span>
  );
}

function TestResultChip({ result }: { result?: { ok: boolean; detail: string } }) {
  if (!result) return null;
  return (
    <div
      className={cx(
        "mt-1.5 flex items-center gap-1.5 rounded-md border px-2.5 py-1.5 text-[12.5px]",
        result.ok
          ? "border-ok/35 bg-ok/10 text-ok"
          : "border-danger/35 bg-danger/10 text-danger",
      )}
    >
      {result.ok ? <CheckCircle2 className="h-3.5 w-3.5 shrink-0" /> : <XCircle className="h-3.5 w-3.5 shrink-0" />}
      <span className="min-w-0 truncate" title={result.detail}>
        {result.detail}
      </span>
    </div>
  );
}

const EMPTY_LIBS: AdminLibrary[] = [];

const NFO_LANGUAGE_OPTIONS: ReadonlyArray<{ code: string; label: string }> = [
  { code: "de-DE", label: "German (de-DE)" },
  { code: "en-US", label: "English — US (en-US)" },
  { code: "en-GB", label: "English — UK (en-GB)" },
  { code: "fr-FR", label: "French (fr-FR)" },
  { code: "es-ES", label: "Spanish (es-ES)" },
  { code: "it-IT", label: "Italian (it-IT)" },
  { code: "pt-BR", label: "Portuguese — Brazil (pt-BR)" },
  { code: "nl-NL", label: "Dutch (nl-NL)" },
  { code: "pl-PL", label: "Polish (pl-PL)" },
  { code: "ja-JP", label: "Japanese (ja-JP)" },
  { code: "ko-KR", label: "Korean (ko-KR)" },
  { code: "tr-TR", label: "Turkish (tr-TR)" },
];

export function SettingsView({
  me,
  initialSection,
  onLibrariesChanged,
}: {
  me: User;
  initialSection?: SettingsSection;
  onLibrariesChanged: () => void;
}) {
  const { toast } = useToast();
  const keywords: Record<SettingsSection, string> = {
    libraries: "folders paths nfo metadata language pause exports portraits actors",
    integrations: "tmdb tvdb trakt omdb fanart credentials keys",
    acquisition: "sonarr radarr popcorn-fetch requests downloads webhook token bridge",
    transcode: "ffmpeg subtitles hardware playback youtube cookies yt-dlp",
    scanner: "scan interval schedule automatic detection",
    users: "permissions access password accounts admin",
    apps: "apk android tv phone updates versions",
  };
  const readSection = (): SettingsSection => {
    const value = new URLSearchParams(location.search).get("section") as SettingsSection;
    return Object.hasOwn(keywords, value) ? value : "libraries";
  };
  const [section, setSection] = useState<SettingsSection>(initialSection || readSection);
  const [query, setQuery] = useState("");
  useEffect(() => {
    const restore = () => { setSection(readSection()); setQuery(""); };
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, []);
  const chooseSection = (next: SettingsSection) => {
    setSection(next);
    setQuery("");
    if (next !== readSection()) history.pushState(null, "", "/studio/settings?section=" + next);
  };
  const [settings, setSettings] = useState<AdminSettings | null>(null);
  const [libsResp, setLibsResp] = useState<AdminLibrariesResponse | null>(null);
  const [users, setUsers] = useState<User[]>([]);
  const [apps, setApps] = useState<AppBuildsResponse | null>(null);
  const [loading, setLoading] = useState(true);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [s, l, u, a] = await Promise.all([
        api<AdminSettings>("/api/admin/settings"),
        api<AdminLibrariesResponse>("/api/admin/libraries"),
        api<User[]>("/api/users"),
        api<AppBuildsResponse>("/api/app/updates"),
      ]);
      setSettings(s);
      setLibsResp(l);
      setUsers(u);
      setApps(a);
    } catch (e) {
      toast(`Failed to load settings: ${(e as Error).message}`, "error");
    } finally {
      setLoading(false);
    }
  }, [toast]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const sections: Array<{ id: SettingsSection; label: string; icon: React.ReactNode }> = [
    { id: "libraries", label: "Libraries", icon: <HardDrive className="h-3.5 w-3.5" /> },
    { id: "integrations", label: "Integrations", icon: <KeyRound className="h-3.5 w-3.5" /> },
    { id: "acquisition", label: "Acquisition", icon: <Link2 className="h-3.5 w-3.5" /> },
    { id: "transcode", label: "Transcoding & Tools", icon: <Cpu className="h-3.5 w-3.5" /> },
    { id: "scanner", label: "Scanner", icon: <RefreshCw className="h-3.5 w-3.5" /> },
    { id: "users", label: "Users & Access", icon: <Users className="h-3.5 w-3.5" /> },
    { id: "apps", label: "App Builds", icon: <Smartphone className="h-3.5 w-3.5" /> },
  ];

  const matches = sections.filter(s => (s.label + " " + keywords[s.id]).toLowerCase().includes(query.trim().toLowerCase()));
  return (
    <div className="flex h-full flex-col overflow-hidden">
      {/* Top workstation sub-nav bar */}
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line bg-panel px-4 py-2.5 shrink-0">
        <input type="search" aria-label="Find settings" placeholder="Find settings…" value={query} onChange={e => setQuery(e.target.value)}
          onKeyDown={e => { if (e.key === "Enter" && matches.length === 1) chooseSection(matches[0].id); }}
          className="h-8 w-40 rounded-md border border-line bg-surface px-2 text-xs" />
        {!matches.length && <span role="status" className="text-xs text-ink-2">No matching section</span>}
        <div className="inline-flex flex-wrap rounded-md border border-line bg-surface p-0.5">
          {matches.map((s) => (
            <button
              key={s.id}
              type="button"
              onClick={() => chooseSection(s.id)}
              className={cx(
                "inline-flex items-center gap-1.5 h-6 rounded px-2.5 text-[12.5px] font-medium transition-colors cursor-pointer whitespace-nowrap",
                section === s.id ? "bg-surface-2 text-ink shadow-sm" : "text-ink-3 hover:text-ink-2",
              )}
            >
              {s.icon}
              <span>{s.label}</span>
            </button>
          ))}
        </div>
        <Button size="sm" variant="ghost" loading={loading} onClick={() => void loadAll()}>
          <RefreshCw className="h-3.5 w-3.5" />
          Refresh
        </Button>
      </div>

      {/* Main settings scroll area */}
      <div className="flex-1 overflow-y-auto px-6 py-5">
        <div className="mx-auto max-w-5xl flex flex-col gap-5">
          {section === "libraries" && (
            <LibrariesPanel
              data={libsResp}
              settings={settings}
              onSettingsUpdated={(next) => {
                setSettings(next);
                onLibrariesChanged();
              }}
              onUpdated={(next) => {
                setLibsResp(next);
                onLibrariesChanged();
              }}
            />
          )}
          {section === "integrations" && settings && (
            <IntegrationsPanel settings={settings} onUpdated={setSettings} />
          )}
          {section === "acquisition" && <AcquisitionPanel users={users} />}
          {section === "transcode" && settings && (
            <TranscodePanel settings={settings} onUpdated={setSettings} />
          )}
          {section === "scanner" && settings && (
            <ScannerPanel settings={settings} onUpdated={setSettings} />
          )}
          {section === "users" && (
            <UsersPanel
              me={me}
              users={users}
              libraries={libsResp?.libraries || EMPTY_LIBS}
              onReload={async () => {
                const u = await api<User[]>("/api/users");
                setUsers(u);
              }}
            />
          )}
          {section === "apps" && (
            <AppsPanel
              apps={apps}
              onReload={async () => {
                const a = await api<AppBuildsResponse>("/api/app/updates");
                setApps(a);
              }}
            />
          )}
        </div>
      </div>
    </div>
  );
}

/* =========================== 1. Libraries =========================== */

function LibrariesPanel({
  data,
  settings,
  onSettingsUpdated,
  onUpdated,
}: {
  data: AdminLibrariesResponse | null;
  settings: AdminSettings | null;
  onSettingsUpdated: (next: AdminSettings) => void;
  onUpdated: (next: AdminLibrariesResponse) => void;
}) {
  const { toast } = useToast();
  const [name, setName] = useState("");
  const [id, setId] = useState("");
  const [type, setType] = useState<"movies" | "tv">("movies");
  const [path, setPath] = useState("");
  const [saving, setSaving] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [scanningLibId, setScanningLibId] = useState<string | null>(null);

  const [actorsDir, setActorsDir] = useState(settings?.actorsDir || "");
  const [savingActorsDir, setSavingActorsDir] = useState(false);
  useEffect(() => {
    setActorsDir(settings?.actorsDir || "");
  }, [settings?.actorsDir]);

  const [nfoLanguage, setNfoLanguage] = useState(settings?.nfoLanguage || "de-DE");
  const [nfoFallbackLanguage, setNfoFallbackLanguage] = useState(settings?.nfoFallbackLanguage ?? "en-US");
  const [savingNfoLang, setSavingNfoLang] = useState(false);
  useEffect(() => {
    if (settings) {
      setNfoLanguage(settings.nfoLanguage || "de-DE");
      setNfoFallbackLanguage(settings.nfoFallbackLanguage ?? "");
    }
  }, [settings?.nfoLanguage, settings?.nfoFallbackLanguage]);

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editForm, setEditForm] = useState({ name: "", path: "", type: "movies", pauseNfoExports: false });

  // Folder browser
  const [browseTarget, setBrowseTarget] = useState<"new" | "edit" | "actors" | null>(null);
  const [browseData, setBrowseData] = useState<BrowseResponse | null>(null);
  const [browsing, setBrowsing] = useState(false);

  const openBrowser = async (target: "new" | "edit" | "actors", startPath = "") => {
    setBrowseTarget(target);
    setBrowsing(true);
    try {
      const res = await api<BrowseResponse>(q("/api/inbox/browse", { path: startPath || undefined }));
      setBrowseData(res);
    } catch (e) {
      toast(`Could not browse server: ${(e as Error).message}`, "error");
      setBrowseTarget(null);
    } finally {
      setBrowsing(false);
    }
  };

  const saveActorsDir = async () => {
    setSavingActorsDir(true);
    try {
      const next = await api<AdminSettings>("/api/admin/settings", {
        method: "PUT",
        body: { actorsDir: actorsDir.trim() },
      });
      onSettingsUpdated(next);
      toast("Shared actors folder saved", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSavingActorsDir(false);
    }
  };

  const saveNfoLanguages = async () => {
    setSavingNfoLang(true);
    try {
      const fallback = nfoFallbackLanguage === nfoLanguage ? "" : nfoFallbackLanguage;
      const next = await api<AdminSettings>("/api/admin/settings", {
        method: "PUT",
        body: { nfoLanguage, nfoFallbackLanguage: fallback },
      });
      onSettingsUpdated(next);
      toast(
        next.nfoFallbackLanguage
          ? `NFO language saved (${next.nfoLanguage}, fallback ${next.nfoFallbackLanguage})`
          : `NFO language saved (${next.nfoLanguage}, no fallback)`,
        "ok",
      );
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSavingNfoLang(false);
    }
  };

  const addLibrary = async () => {
    if (!name.trim() || !path.trim()) {
      toast("Library name and folder path are required", "error");
      return;
    }
    setSaving(true);
    try {
      const next = await api<AdminLibrariesResponse>("/api/admin/libraries", {
        method: "POST",
        body: { id: id.trim(), name: name.trim(), type, path: path.trim() },
      });
      onUpdated(next);
      setName("");
      setId("");
      setPath("");
      toast("Library added — run a scan to index its files", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const saveEdit = async (libId: string) => {
    setSaving(true);
    try {
      const next = await api<AdminLibrariesResponse>(`/api/admin/libraries/${encodeURIComponent(libId)}`, {
        method: "PUT",
        body: editForm,
      });
      onUpdated(next);
      setEditingId(null);
      toast("Library updated", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const removeLibrary = async (lib: AdminLibrary) => {
    const ok = window.confirm(
      `Remove library "${lib.name}" from popcornd?\n\nYour media files on disk are NEVER deleted.`,
    );
    if (!ok) return;
    const purge = lib.itemCount > 0 && window.confirm(`Also remove its ${lib.itemCount.toLocaleString()} indexed entries from the popcornd database?`);
    setSaving(true);
    try {
      const next = await api<AdminLibrariesResponse>(
        `/api/admin/libraries/${encodeURIComponent(lib.id)}${purge ? "?purge=1" : ""}`,
        { method: "DELETE" },
      );
      onUpdated(next);
      toast(`Removed "${lib.name}"`, "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const triggerScan = async (lib?: AdminLibrary) => {
    if (lib) {
      setScanningLibId(lib.id);
    } else {
      setScanning(true);
    }
    try {
      await api(lib ? `/api/v1/scan?libraryId=${encodeURIComponent(lib.id)}` : "/api/v1/scan", { method: "POST" });
      toast(lib ? `Scan started for ${lib.name}` : "Library scan started", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      if (lib) {
        setScanningLibId(null);
      } else {
        setScanning(false);
      }
    }
  };

  const libs = data?.libraries || [];
  const locked = Boolean(data?.lockedByEnv);

  // Library order is the order Popcorn shows them in: navigation, home and every client.
  const moveLibrary = async (index: number, delta: number) => {
    const ids = libs.map((l) => l.id);
    const target = index + delta;
    if (target < 0 || target >= ids.length) return;
    [ids[index], ids[target]] = [ids[target], ids[index]];
    setSaving(true);
    try {
      const next = await api<AdminLibrariesResponse>("/api/admin/libraries/reorder", {
        method: "POST",
        body: { ids },
      });
      onUpdated(next);
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="font-display text-base font-bold text-ink flex items-center gap-2">
            Media Libraries
            <EnvLockBadge locked={locked} />
          </h2>
          <p className="text-xs text-ink-3">
            Changes apply immediately across Cinnamon, Cinnamon Studio, and the background scanner. Use the arrows to
            set the order libraries appear in.
          </p>
        </div>
        <Button size="sm" variant="secondary" loading={scanning} onClick={() => void triggerScan()}>
          <RefreshCw className="h-3.5 w-3.5" />
          Scan all libraries
        </Button>
      </div>

      {/* Existing libraries table */}
      <div className="rounded-lg border border-line bg-surface overflow-hidden">
        {libs.length > 0 && (
          <div
            className="hidden xl:grid items-center gap-3 border-b border-line bg-rail px-4 py-2 text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 select-none"
            style={{ gridTemplateColumns: "minmax(150px,1.1fr) 88px minmax(180px,1.6fr) 76px 90px 224px" }}
          >
            <div>Library</div>
            <div>Type</div>
            <div>Folder Path</div>
            <div className="text-right">Indexed</div>
            <div>Status</div>
            <div className="text-right">Actions</div>
          </div>
        )}
        <div className="divide-y divide-line">
          {libs.length === 0 ? (
            <div className="p-6 text-center text-xs text-ink-3">No libraries configured yet. Add one below.</div>
          ) : (
            libs.map((lib, index) => {
              const isEditing = editingId === lib.id;
              return (
                <div key={lib.id} className="px-4 py-2.5">
                  {isEditing ? (
                    <div className="grid grid-cols-1 sm:grid-cols-12 gap-2 items-end py-1">
                      <label className="sm:col-span-3 flex flex-col gap-1">
                        <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Name</span>
                        <input
                          value={editForm.name}
                          onChange={(e) => setEditForm((p) => ({ ...p, name: e.target.value }))}
                          className={inputCls}
                        />
                      </label>
                      <label className="sm:col-span-2 flex flex-col gap-1">
                        <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Type</span>
                        <select
                          value={editForm.type}
                          onChange={(e) => setEditForm((p) => ({ ...p, type: e.target.value }))}
                          className={inputCls}
                        >
                          <option value="movies">Movies</option>
                          <option value="tv">TV Shows</option>
                        </select>
                      </label>
                      <label className="sm:col-span-5 flex flex-col gap-1">
                        <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Folder path</span>
                        <div className="flex gap-1.5">
                          <input
                            value={editForm.path}
                            onChange={(e) => setEditForm((p) => ({ ...p, path: e.target.value }))}
                            className={cx(inputCls, "font-mono")}
                          />
                          <Button size="xs" variant="secondary" onClick={() => void openBrowser("edit", editForm.path)}>
                            <FolderOpen className="h-3.5 w-3.5" />
                          </Button>
                        </div>
                      </label>
                      <div className="sm:col-span-2 flex items-center justify-end gap-1.5">
                        <Button size="xs" variant="ghost" onClick={() => setEditingId(null)}>
                          Cancel
                        </Button>
                        <Button size="xs" variant="primary" loading={saving} onClick={() => void saveEdit(lib.id)}>
                          Save
                        </Button>
                      </div>
                      <label className="sm:col-span-12 flex items-center gap-2 text-xs text-ink-2">
                        <input type="checkbox" checked={editForm.pauseNfoExports}
                          onChange={e => setEditForm(p => ({ ...p, pauseNfoExports: e.target.checked }))} />
                        Pause NFO exports. Edits stay in popcornd until you resume. New imports can still create files.
                      </label>
                    </div>
                  ) : (
                    <div
                      className="grid grid-cols-1 xl:grid-cols-[minmax(150px,1.1fr)_88px_minmax(180px,1.6fr)_76px_90px_224px] items-center gap-2 md:gap-3"
                    >
                      <div className="min-w-0">
                        <div className="truncate font-semibold text-[13px] text-ink">{lib.name}</div>
                        <div className="font-mono text-[11px] text-ink-3 truncate">{lib.id}</div>
                        {lib.pauseNfoExports && <div className="text-xs text-ink-2">NFO exports paused</div>}
                      </div>
                      <div>
                        <span className="inline-flex rounded border border-line bg-panel px-1.5 py-0.5 text-[11px] font-semibold uppercase text-ink-2">
                          {lib.type === "tv" ? "TV Shows" : "Movies"}
                        </span>
                      </div>
                      <div className="truncate font-mono text-[12px] text-ink-2" title={lib.path}>
                        {lib.path}
                      </div>
                      <div className="md:text-right text-[12.5px] text-ink-2 tabular-nums">
                        {(lib.itemCount || 0).toLocaleString()}
                      </div>
                      <div>
                        <span
                          className={cx(
                            "inline-flex rounded px-1.5 py-0.5 text-[11px] font-medium",
                            lib.exists ? "bg-ok/12 text-ok" : "bg-danger/15 text-danger",
                          )}
                        >
                          {lib.exists ? "Online" : "Missing"}
                        </span>
                      </div>
                      <div className="flex items-center md:justify-end gap-1 shrink-0">
                        <Button
                          size="xs"
                          variant="ghost"
                          loading={scanningLibId === lib.id}
                          onClick={() => void triggerScan(lib)}
                          title={`Scan ${lib.name}`}
                        >
                          <RefreshCw className="h-3 w-3" />
                          Scan
                        </Button>
                        {!locked && libs.length > 1 && (
                          <>
                            <Button
                              size="xs"
                              variant="ghost"
                              disabled={saving || index === 0}
                              onClick={() => void moveLibrary(index, -1)}
                              title={`Move ${lib.name} up`}
                              aria-label={`Move ${lib.name} up`}
                            >
                              <ArrowUp className="h-3 w-3" />
                            </Button>
                            <Button
                              size="xs"
                              variant="ghost"
                              disabled={saving || index === libs.length - 1}
                              onClick={() => void moveLibrary(index, 1)}
                              title={`Move ${lib.name} down`}
                              aria-label={`Move ${lib.name} down`}
                            >
                              <ArrowDown className="h-3 w-3" />
                            </Button>
                          </>
                        )}
                        {!locked && (
                          <>
                            <Button
                              size="xs"
                              variant="secondary"
                              onClick={() => {
                                setEditingId(lib.id);
                                setEditForm({ name: lib.name, path: lib.path, type: lib.type, pauseNfoExports: !!lib.pauseNfoExports });
                              }}
                            >
                              Edit
                            </Button>
                            <Button size="xs" variant="danger" onClick={() => void removeLibrary(lib)} title={`Remove ${lib.name}`}>
                              <Trash2 className="h-3 w-3" />
                            </Button>
                          </>
                        )}
                      </div>
                    </div>
                  )}
                </div>
              );
            })
          )}
        </div>
      </div>

      {/* Add Library Panel */}
      {!locked && (
        <div className="rounded-lg border border-line bg-surface overflow-hidden">
          <div className="border-b border-line bg-rail px-4 py-2 text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
            <Plus className="h-3.5 w-3.5 text-accent" />
            Add Library
          </div>
          <div className="p-4 flex flex-col gap-3">
            <div className="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-end">
              <label className="sm:col-span-3 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Display Name</span>
                <input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g. Kids Movies"
                  className={inputCls}
                />
              </label>
              <label className="sm:col-span-2 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">ID (optional)</span>
                <input
                  value={id}
                  onChange={(e) => setId(e.target.value)}
                  placeholder="auto"
                  className={cx(inputCls, "font-mono")}
                />
              </label>
              <label className="sm:col-span-2 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Type</span>
                <select
                  value={type}
                  onChange={(e) => setType(e.target.value as "movies" | "tv")}
                  className={inputCls}
                >
                  <option value="movies">Movies</option>
                  <option value="tv">TV Shows</option>
                </select>
              </label>
              <label className="sm:col-span-5 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Server Folder Path</span>
                <div className="flex gap-1.5">
                  <input
                    value={path}
                    onChange={(e) => setPath(e.target.value)}
                    placeholder="/mnt/nas/Videos/Kids"
                    className={cx(inputCls, "font-mono")}
                  />
                  <Button size="xs" variant="secondary" onClick={() => void openBrowser("new", path)}>
                    <FolderOpen className="h-3.5 w-3.5" />
                    Browse
                  </Button>
                </div>
              </label>
            </div>
            <div className="flex justify-end">
              <Button size="sm" variant="primary" loading={saving} onClick={() => void addLibrary()}>
                <Plus className="h-3.5 w-3.5" />
                Add Library
              </Button>
            </div>
          </div>
        </div>
      )}

      {/* Shared Actors Folder */}
      {settings && (
        <div className="rounded-lg border border-line bg-surface overflow-hidden">
          <div className="border-b border-line bg-rail px-4 py-2 text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
            Shared Actor Portraits Folder
            <EnvLockBadge locked={settings.lockedByEnv?.actorsDir} />
          </div>
          <div className="p-4 flex flex-col gap-2.5">
            <p className="text-[12.5px] text-ink-3">
              Single shared folder for actor portraits across all Movies &amp; TV Shows (e.g.{" "}
              <span className="font-mono">/mnt/nas/Videos/.actors</span>). Leave empty to use{" "}
              <span className="font-mono">{settings.effectiveActorsDir || "actors/"}</span>.
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <input
                disabled={settings.lockedByEnv?.actorsDir}
                value={actorsDir}
                onChange={(e) => setActorsDir(e.target.value)}
                placeholder={settings.effectiveActorsDir || "/mnt/nas/Videos/.actors"}
                className={cx(inputCls, "font-mono flex-1 min-w-[220px]")}
              />
              <Button
                size="xs"
                variant="secondary"
                disabled={settings.lockedByEnv?.actorsDir}
                onClick={() => void openBrowser("actors", actorsDir || settings.effectiveActorsDir)}
              >
                <FolderOpen className="h-3.5 w-3.5" />
                Browse
              </Button>
              <Button
                size="sm"
                variant="primary"
                disabled={settings.lockedByEnv?.actorsDir}
                loading={savingActorsDir}
                onClick={() => void saveActorsDir()}
              >
                <Save className="h-3.5 w-3.5" />
                Save
              </Button>
            </div>
          </div>
        </div>
      )}

      {/* NFO & Metadata Language */}
      {settings && (
        <div className="rounded-lg border border-line bg-surface overflow-hidden">
          <div className="border-b border-line bg-rail px-4 py-2 text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
            NFO &amp; Metadata Language
            <EnvLockBadge locked={settings.lockedByEnv?.nfoLanguage || settings.lockedByEnv?.nfoFallbackLanguage} />
          </div>
          <div className="p-4 flex flex-col gap-3">
            <p className="text-[12.5px] text-ink-3">
              Language used when creating or re-scraping movie, TV show, and episode{" "}
              <span className="font-mono">.nfo</span> files (titles, synopses, taglines, certifications, and trailers).
              Missing fields automatically fall back to the fallback language.
            </p>
            <div className="grid grid-cols-1 sm:grid-cols-12 gap-2.5 items-end">
              <label className="sm:col-span-5 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                  Primary Language
                  <EnvLockBadge locked={settings.lockedByEnv?.nfoLanguage} />
                </span>
                <select
                  disabled={settings.lockedByEnv?.nfoLanguage}
                  value={nfoLanguage}
                  onChange={(e) => {
                    const nextPrimary = e.target.value;
                    setNfoLanguage(nextPrimary);
                    if (nfoFallbackLanguage === nextPrimary) {
                      setNfoFallbackLanguage("");
                    }
                  }}
                  className={inputCls}
                >
                  {!NFO_LANGUAGE_OPTIONS.some((o) => o.code === nfoLanguage) && nfoLanguage && (
                    <option value={nfoLanguage}>{nfoLanguage}</option>
                  )}
                  {NFO_LANGUAGE_OPTIONS.map((o) => (
                    <option key={o.code} value={o.code}>
                      {o.label}
                    </option>
                  ))}
                </select>
              </label>
              <label className="sm:col-span-5 flex flex-col gap-1">
                <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                  Fallback Language
                  <EnvLockBadge locked={settings.lockedByEnv?.nfoFallbackLanguage} />
                </span>
                <select
                  disabled={settings.lockedByEnv?.nfoFallbackLanguage}
                  value={nfoFallbackLanguage}
                  onChange={(e) => setNfoFallbackLanguage(e.target.value)}
                  className={inputCls}
                >
                  <option value="">None (primary only)</option>
                  {!NFO_LANGUAGE_OPTIONS.some((o) => o.code === nfoFallbackLanguage) && nfoFallbackLanguage && (
                    <option value={nfoFallbackLanguage}>{nfoFallbackLanguage}</option>
                  )}
                  {NFO_LANGUAGE_OPTIONS.filter((o) => o.code !== nfoLanguage).map((o) => (
                    <option key={o.code} value={o.code}>
                      {o.label}
                    </option>
                  ))}
                </select>
              </label>
              <div className="sm:col-span-2 flex justify-end">
                <Button
                  size="sm"
                  variant="primary"
                  disabled={settings.lockedByEnv?.nfoLanguage && settings.lockedByEnv?.nfoFallbackLanguage}
                  loading={savingNfoLang}
                  onClick={() => void saveNfoLanguages()}
                >
                  <Save className="h-3.5 w-3.5" />
                  Save
                </Button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* Inline Folder Browser modal */}
      {browseTarget && browseData && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
          <div className="w-full max-w-xl rounded-xl border border-line-strong bg-surface shadow-2xl overflow-hidden flex flex-col max-h-[80vh]">
            <div className="flex items-center justify-between border-b border-line bg-panel px-4 py-2.5">
              <div className="min-w-0">
                <div className="text-xs font-semibold text-ink">Choose server folder</div>
                <div className="font-mono text-[12.5px] text-ink-3 truncate">{browseData.path}</div>
              </div>
              <div className="flex items-center gap-2 shrink-0">
                {browseData.parent && (
                  <Button
                    size="xs"
                    variant="secondary"
                    loading={browsing}
                    onClick={() => void openBrowser(browseTarget, browseData.parent!)}
                  >
                    Up
                  </Button>
                )}
                <Button
                  size="xs"
                  variant="primary"
                  onClick={() => {
                    if (browseTarget === "new") setPath(browseData.path);
                    else if (browseTarget === "actors") setActorsDir(browseData.path);
                    else setEditForm((p) => ({ ...p, path: browseData.path }));
                    setBrowseTarget(null);
                  }}
                >
                  Use this folder
                </Button>
                <Button size="xs" variant="ghost" onClick={() => setBrowseTarget(null)}>
                  Close
                </Button>
              </div>
            </div>
            {(browseData.roots?.length || 0) > 0 && (
              <div className="flex flex-wrap items-center gap-1.5 border-b border-line bg-panel/60 px-3 py-1.5">
                {Array.from(new Set([...(browseData.roots || []), "/"])).map((root) => (
                  <button
                    key={root}
                    type="button"
                    onClick={() => void openBrowser(browseTarget, root)}
                    className={cx(
                      "rounded border px-2 py-0.5 font-mono text-[11.5px] cursor-pointer",
                      browseData.path === root
                        ? "border-accent bg-accent-soft text-accent"
                        : "border-line bg-surface text-ink-2 hover:text-ink",
                    )}
                  >
                    {root}
                  </button>
                ))}
              </div>
            )}
            <div className="overflow-y-auto divide-y divide-line p-1">
              {browseData.entries
                .filter((e) => e.dir)
                .map((e) => (
                  <button
                    key={e.path}
                    type="button"
                    onClick={() => void openBrowser(browseTarget, e.path)}
                    className="flex w-full items-center gap-2 rounded-md px-3 py-2 text-left text-xs text-ink hover:bg-surface-2 cursor-pointer"
                  >
                    <Folder className="h-3.5 w-3.5 text-accent shrink-0" />
                    <span className="truncate">{e.name}</span>
                  </button>
                ))}
              {(browseData.entries || []).filter((e) => e.dir).length === 0 && (
                <div className="p-4 text-center text-xs text-ink-3">No subfolders here.</div>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

/* =========================== 2. Integrations =========================== */

function IntegrationsPanel({
  settings,
  onUpdated,
}: {
  settings: AdminSettings;
  onUpdated: (next: AdminSettings) => void;
}) {
  const { toast } = useToast();
  const [tmdbApiKey, setTmdbApiKey] = useState("");
  const [tmdbReadToken, setTmdbReadToken] = useState("");
  const [fanartApiKey, setFanartApiKey] = useState("");
  const [omdbApiKey, setOmdbApiKey] = useState("");
  const [tvdbApiKey, setTvdbApiKey] = useState("");
  const [traktClientId, setTraktClientId] = useState(settings.integrations.traktClientId);
  const [traktClientSecret, setTraktClientSecret] = useState("");
  const [traktApiUrl, setTraktApiUrl] = useState(settings.integrations.traktApiUrl);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState<string>("");
  const [results, setResults] = useState<Record<string, { ok: boolean; detail: string }>>({});

  useEffect(() => {
    setTraktClientId(settings.integrations.traktClientId);
    setTraktApiUrl(settings.integrations.traktApiUrl);
  }, [settings]);

  const save = async (extra: Record<string, unknown> = {}) => {
    setSaving(true);
    try {
      const next = await api<AdminSettings>("/api/admin/settings", {
        method: "PUT",
        body: {
          integrations: {
            ...(tmdbApiKey.trim() ? { tmdbApiKey: tmdbApiKey.trim() } : {}),
            ...(tmdbReadToken.trim() ? { tmdbReadAccessToken: tmdbReadToken.trim() } : {}),
            ...(fanartApiKey.trim() ? { fanartApiKey: fanartApiKey.trim() } : {}),
            ...(omdbApiKey.trim() ? { omdbApiKey: omdbApiKey.trim() } : {}),
            ...(tvdbApiKey.trim() ? { tvdbApiKey: tvdbApiKey.trim() } : {}),
            traktClientId: traktClientId.trim(),
            ...(traktClientSecret.trim() ? { traktClientSecret: traktClientSecret.trim() } : {}),
            traktApiUrl: traktApiUrl.trim(),
            ...extra,
          },
        },
      });
      onUpdated(next);
      setTmdbApiKey("");
      setTmdbReadToken("");
      setFanartApiKey("");
      setOmdbApiKey("");
      setTvdbApiKey("");
      setTraktClientSecret("");
      toast("Integration keys saved and applied live", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const test = async (target: string, value?: string, token?: string) => {
    setTesting(target);
    try {
      const res = await api<{ ok: boolean; detail: string }>("/api/admin/settings/test", {
        method: "POST",
        body: { target, value: value?.trim() || "", token: token?.trim() || "" },
      });
      setResults((p) => ({ ...p, [target]: res }));
    } catch (e) {
      setResults((p) => ({ ...p, [target]: { ok: false, detail: (e as Error).message } }));
    } finally {
      setTesting("");
    }
  };

  const locked = settings.lockedByEnv || {};
  const integ = settings.integrations;

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="font-display text-base font-bold text-ink">Metadata & Trakt Integrations</h2>
        <p className="text-xs text-ink-3">
          Secret keys are stored masked. Leave a key blank to keep the current saved value.
        </p>
      </div>

      {/* TMDb */}
      <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-3">
        <div className="flex items-center justify-between">
          <div>
            <div className="text-xs font-semibold text-ink">The Movie Database (TMDb)</div>
            <div className="text-[12.5px] text-ink-3">
              Powers metadata scraping, artwork picker, trailer lookup, cast, and recommendations.
            </div>
          </div>
          <Button
            size="xs"
            variant="secondary"
            loading={testing === "tmdb"}
            onClick={() => void test("tmdb", tmdbApiKey, tmdbReadToken)}
          >
            Test TMDb
          </Button>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <div className="flex flex-col gap-1">
            <div className="flex items-center justify-between">
              <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                API Key (v3)
                <EnvLockBadge locked={locked.tmdbApiKey} />
              </span>
              {integ.tmdbApiKeySet && !locked.tmdbApiKey && (
                <button
                  type="button"
                  onClick={() => void save({ clearTmdbApiKey: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
            </div>
            <input
              type="password"
              disabled={locked.tmdbApiKey}
              value={tmdbApiKey}
              onChange={(e) => setTmdbApiKey(e.target.value)}
              placeholder={integ.tmdbApiKeySet ? `Configured (${integ.tmdbApiKeyPreview})` : "Paste v3 API key"}
              className={cx(inputCls, "font-mono")}
            />
          </div>
          <div className="flex flex-col gap-1">
            <div className="flex items-center justify-between">
              <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                Read Access Token (v4 Bearer)
                <EnvLockBadge locked={locked.tmdbReadAccessToken} />
              </span>
              {integ.tmdbReadAccessTokenSet && !locked.tmdbReadAccessToken && (
                <button
                  type="button"
                  onClick={() => void save({ clearTmdbReadAccessToken: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
            </div>
            <input
              type="password"
              disabled={locked.tmdbReadAccessToken}
              value={tmdbReadToken}
              onChange={(e) => setTmdbReadToken(e.target.value)}
              placeholder={
                integ.tmdbReadAccessTokenSet
                  ? `Configured (${integ.tmdbReadAccessTokenPreview})`
                  : "Optional v4 Read Access Token"
              }
              className={cx(inputCls, "font-mono")}
            />
          </div>
        </div>
        <TestResultChip result={results.tmdb} />
      </div>

      {/* Fanart & OMDb */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-2.5">
          <div className="flex items-center justify-between">
            <span className="text-xs font-semibold text-ink flex items-center gap-1.5">
              Fanart.tv
              <EnvLockBadge locked={locked.fanartApiKey} />
            </span>
            <div className="flex items-center gap-2">
              {integ.fanartApiKeySet && !locked.fanartApiKey && (
                <button
                  type="button"
                  onClick={() => void save({ clearFanartApiKey: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
              <Button
                size="xs"
                variant="secondary"
                loading={testing === "fanart"}
                onClick={() => void test("fanart", fanartApiKey)}
              >
                Test
              </Button>
            </div>
          </div>
          <p className="text-[12.5px] text-ink-3">HD clearlogos, clearart, and fallback posters/backdrops.</p>
          <input
            type="password"
            disabled={locked.fanartApiKey}
            value={fanartApiKey}
            onChange={(e) => setFanartApiKey(e.target.value)}
            placeholder={integ.fanartApiKeySet ? `Configured (${integ.fanartApiKeyPreview})` : "Paste Fanart.tv API key"}
            className={cx(inputCls, "font-mono")}
          />
          <TestResultChip result={results.fanart} />
        </div>

        <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-2.5">
          <div className="flex items-center justify-between">
            <span className="text-xs font-semibold text-ink flex items-center gap-1.5">
              OMDb
              <EnvLockBadge locked={locked.omdbApiKey} />
            </span>
            <div className="flex items-center gap-2">
              {integ.omdbApiKeySet && !locked.omdbApiKey && (
                <button
                  type="button"
                  onClick={() => void save({ clearOmdbApiKey: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
              <Button
                size="xs"
                variant="secondary"
                loading={testing === "omdb"}
                onClick={() => void test("omdb", omdbApiKey)}
              >
                Test
              </Button>
            </div>
          </div>
          <p className="text-[12.5px] text-ink-3">Rotten Tomatoes and Metacritic scores on detail pages.</p>
          <input
            type="password"
            disabled={locked.omdbApiKey}
            value={omdbApiKey}
            onChange={(e) => setOmdbApiKey(e.target.value)}
            placeholder={integ.omdbApiKeySet ? `Configured (${integ.omdbApiKeyPreview})` : "Paste OMDb API key"}
            className={cx(inputCls, "font-mono")}
          />
          <TestResultChip result={results.omdb} />
        </div>

        <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-2.5 sm:col-span-2">
          <div className="flex items-center justify-between">
            <span className="text-xs font-semibold text-ink flex items-center gap-1.5">
              TheTVDB (v4)
              <EnvLockBadge locked={locked.tvdbApiKey} />
            </span>
            <div className="flex items-center gap-2">
              {integ.tvdbApiKeySet && !locked.tvdbApiKey && (
                <button
                  type="button"
                  onClick={() => void save({ clearTvdbApiKey: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
              <Button
                size="xs"
                variant="secondary"
                loading={testing === "tvdb"}
                onClick={() => void test("tvdb", tvdbApiKey)}
              >
                Test
              </Button>
            </div>
          </div>
          <p className="text-[12.5px] text-ink-3">
            Optional fallback for TV shows missing or deleted from TMDb (e.g. fan series, specials, or TVDb-only shows).
            Used for NFO metadata, episodes, and artwork when TMDb returns 404.
          </p>
          <input
            type="password"
            disabled={locked.tvdbApiKey}
            value={tvdbApiKey}
            onChange={(e) => setTvdbApiKey(e.target.value)}
            placeholder={integ.tvdbApiKeySet ? `Configured (${integ.tvdbApiKeyPreview})` : "Paste TheTVDB v4 API key"}
            className={cx(inputCls, "font-mono")}
          />
          <TestResultChip result={results.tvdb} />
        </div>
      </div>

      {/* Trakt */}
      <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-3">
        <div>
          <div className="text-xs font-semibold text-ink">Trakt App Credentials</div>
          <div className="text-[12.5px] text-ink-3">
            Create an app at trakt.tv/oauth/applications and enter its Client ID. Client Secret is deprecated on Trakt — leave it blank for new PKCE / secret-less apps, or fill it only for legacy apps.
          </div>
        </div>
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Client ID
              <EnvLockBadge locked={locked.traktClientId} />
            </span>
            <input
              disabled={locked.traktClientId}
              value={traktClientId}
              onChange={(e) => setTraktClientId(e.target.value)}
              placeholder="Paste Trakt Client ID"
              className={cx(inputCls, "font-mono")}
            />
          </label>
          <div className="flex flex-col gap-1">
            <div className="flex items-center justify-between">
              <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                Client Secret (optional / legacy)
                <EnvLockBadge locked={locked.traktClientSecret} />
              </span>
              {integ.traktClientSecretSet && !locked.traktClientSecret && (
                <button
                  type="button"
                  onClick={() => void save({ clearTraktClientSecret: true })}
                  className="text-[11.5px] text-danger hover:underline cursor-pointer"
                >
                  Clear
                </button>
              )}
            </div>
            <input
              type="password"
              disabled={locked.traktClientSecret}
              value={traktClientSecret}
              onChange={(e) => setTraktClientSecret(e.target.value)}
              placeholder={integ.traktClientSecretSet ? `Configured (${integ.traktClientSecretPreview})` : "Paste Trakt Client Secret"}
              className={cx(inputCls, "font-mono")}
            />
          </div>
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              API URL
              <EnvLockBadge locked={locked.traktApiUrl} />
            </span>
            <input
              disabled={locked.traktApiUrl}
              value={traktApiUrl}
              onChange={(e) => setTraktApiUrl(e.target.value)}
              className={cx(inputCls, "font-mono")}
            />
          </label>
        </div>
      </div>

      <div className="flex justify-end">
        <Button size="sm" variant="primary" loading={saving} onClick={() => void save()}>
          <Save className="h-3.5 w-3.5" />
          Save Integrations
        </Button>
      </div>
    </div>
  );
}

/* =========================== 3. Transcoding & Tools =========================== */

function TranscodePanel({
  settings,
  onUpdated,
}: {
  settings: AdminSettings;
  onUpdated: (next: AdminSettings) => void;
}) {
  const { toast } = useToast();
  const [hwAccel, setHwAccel] = useState(settings.transcode.hwAccel);
  const [hwDevice, setHwDevice] = useState(settings.transcode.hwDevice);
  const [ffmpegPath, setFfmpegPath] = useState(settings.transcode.ffmpegPath);
  const [ffprobePath, setFfprobePath] = useState(settings.transcode.ffprobePath);
  const [ytDlpPath, setYtDlpPath] = useState(settings.transcode.ytDlpPath);
  const [ytDlpCookiesPath, setYtDlpCookiesPath] = useState(settings.transcode.ytDlpCookiesPath);
  const [downloadTrailers, setDownloadTrailers] = useState(settings.transcode.downloadTrailers ?? true);
  const [downloadThemes, setDownloadThemes] = useState(settings.transcode.downloadThemes ?? true);
  const [cookiesText, setCookiesText] = useState("");
  const [savingCookies, setSavingCookies] = useState(false);
  const cookiesFileRef = useRef<HTMLInputElement>(null);
  const [logLevel, setLogLevel] = useState(settings.logLevel);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState("");
  const [results, setResults] = useState<Record<string, { ok: boolean; detail: string }>>({});

  useEffect(() => {
    setHwAccel(settings.transcode.hwAccel);
    setHwDevice(settings.transcode.hwDevice);
    setFfmpegPath(settings.transcode.ffmpegPath);
    setFfprobePath(settings.transcode.ffprobePath);
    setYtDlpPath(settings.transcode.ytDlpPath);
    setYtDlpCookiesPath(settings.transcode.ytDlpCookiesPath);
    setDownloadTrailers(settings.transcode.downloadTrailers ?? true);
    setDownloadThemes(settings.transcode.downloadThemes ?? true);
    setLogLevel(settings.logLevel);
  }, [settings]);

  const save = async () => {
    setSaving(true);
    try {
      const next = await api<AdminSettings>("/api/admin/settings", {
        method: "PUT",
        body: {
          logLevel,
          transcode: {
            hwAccel,
            hwDevice,
            ffmpegPath,
            ffprobePath,
            ytDlpPath,
            ytDlpCookiesPath,
            downloadTrailers,
            downloadThemes,
          },
        },
      });
      onUpdated(next);
      toast("Transcoding & tool settings saved", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const test = async (target: string, value: string) => {
    setTesting(target);
    try {
      const res = await api<{ ok: boolean; detail: string }>("/api/admin/settings/test", {
        method: "POST",
        body: { target, value },
      });
      setResults((p) => ({ ...p, [target]: res }));
    } catch (e) {
      setResults((p) => ({ ...p, [target]: { ok: false, detail: (e as Error).message } }));
    } finally {
      setTesting("");
    }
  };

  const savePastedCookies = async () => {
    if (!cookiesText.trim()) {
      toast("Paste Netscape cookies.txt content first", "error");
      return;
    }
    setSavingCookies(true);
    try {
      const next = await api<AdminSettings>("/api/admin/settings/ytdlp-cookies", {
        method: "POST",
        body: { content: cookiesText },
      });
      onUpdated(next);
      setCookiesText("");
      toast("YouTube cookies saved — verifying…", "ok");
      void test("ytdlpCookies", next.transcode.ytDlpCookiesPath);
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSavingCookies(false);
    }
  };

  const uploadCookiesFile = async (file: File) => {
    setSavingCookies(true);
    try {
      const form = new FormData();
      form.append("file", file);
      const next = await api<AdminSettings>("/api/admin/settings/ytdlp-cookies", {
        method: "POST",
        body: form,
      });
      onUpdated(next);
      toast("YouTube cookies uploaded — verifying…", "ok");
      void test("ytdlpCookies", next.transcode.ytDlpCookiesPath);
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSavingCookies(false);
      if (cookiesFileRef.current) cookiesFileRef.current.value = "";
    }
  };

  const locked = settings.lockedByEnv || {};

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="font-display text-base font-bold text-ink">Transcoding, Tools & Logging</h2>
        <p className="text-xs text-ink-3">Applied live to new transcodes, media probes, trailer/theme downloads, and logs.</p>
      </div>

      <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-3">
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Hardware Acceleration
              <EnvLockBadge locked={locked.hwAccel} />
            </span>
            <select
              disabled={locked.hwAccel}
              value={hwAccel}
              onChange={(e) => setHwAccel(e.target.value)}
              className={inputCls}
            >
              <option value="auto">Auto</option>
              <option value="vaapi">VAAPI (Intel / AMD Linux)</option>
              <option value="qsv">Intel Quick Sync (QSV)</option>
              <option value="nvenc">NVIDIA NVENC</option>
              <option value="videotoolbox">Apple VideoToolbox</option>
              <option value="none">Software only (CPU)</option>
            </select>
          </label>
          <div className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              GPU Render Device
              <EnvLockBadge locked={locked.hwDevice} />
            </span>
            <div className="flex gap-1.5">
              <input
                disabled={locked.hwDevice}
                value={hwDevice}
                onChange={(e) => setHwDevice(e.target.value)}
                className={cx(inputCls, "font-mono")}
              />
              <Button
                size="xs"
                variant="secondary"
                loading={testing === "hwDevice"}
                onClick={() => void test("hwDevice", hwDevice)}
              >
                Test
              </Button>
            </div>
            <TestResultChip result={results.hwDevice} />
          </div>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 pt-2 border-t border-line">
          {(
            [
              ["ffmpeg", "ffmpegPath", "FFmpeg Binary", ffmpegPath, setFfmpegPath],
              ["ffprobe", "ffprobePath", "FFprobe Binary", ffprobePath, setFfprobePath],
              ["ytdlp", "ytDlpPath", "yt-dlp Binary", ytDlpPath, setYtDlpPath],
            ] as const
          ).map(([target, envKey, label, val, setter]) => (
            <div key={target} className="flex flex-col gap-1">
              <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
                {label}
                <EnvLockBadge locked={locked[envKey]} />
              </span>
              <div className="flex gap-1.5">
                <input
                  disabled={locked[envKey]}
                  value={val}
                  onChange={(e) => setter(e.target.value)}
                  className={cx(inputCls, "font-mono")}
                />
                <Button
                  size="xs"
                  variant="secondary"
                  loading={testing === target}
                  onClick={() => void test(target, val)}
                >
                  Test
                </Button>
              </div>
              <TestResultChip result={results[target]} />
            </div>
          ))}
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 pt-2 border-t border-line">
          <label className="flex items-start gap-2.5 rounded-lg border border-line bg-panel p-3 cursor-pointer hover:border-line-strong transition-colors">
            <input
              type="checkbox"
              checked={downloadTrailers}
              onChange={(e) => setDownloadTrailers(e.target.checked)}
              className="mt-0.5 h-4 w-4 accent-accent cursor-pointer"
            />
            <span className="flex flex-col gap-0.5">
              <span className="text-[13px] font-semibold text-ink">Download movie trailers</span>
              <span className="text-[12px] text-ink-3">
                Fetch <span className="font-mono">trailer.mp4</span> via <span className="font-mono">yt-dlp</span> on import and Fill Missing.
              </span>
            </span>
          </label>
          <label className="flex items-start gap-2.5 rounded-lg border border-line bg-panel p-3 cursor-pointer hover:border-line-strong transition-colors">
            <input
              type="checkbox"
              checked={downloadThemes}
              onChange={(e) => setDownloadThemes(e.target.checked)}
              className="mt-0.5 h-4 w-4 accent-accent cursor-pointer"
            />
            <span className="flex flex-col gap-0.5">
              <span className="text-[13px] font-semibold text-ink">Download TV theme songs</span>
              <span className="text-[12px] text-ink-3">
                Fetch <span className="font-mono">theme.mp3</span> via ThemerrDB &amp; <span className="font-mono">yt-dlp</span> on import and Fill Missing.
              </span>
            </span>
          </label>
        </div>

        <div className="flex flex-col gap-2 pt-2 border-t border-line">
          <div className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              yt-dlp Cookies File (YouTube trailers &amp; themes)
              <EnvLockBadge locked={locked.ytDlpCookiesPath} />
            </span>
            <p className="text-[12.5px] text-ink-3">
              Optional Netscape <span className="font-mono">cookies.txt</span> used by <span className="font-mono">yt-dlp</span> to avoid YouTube bot checks and age-gate errors. Copy from a browser extension (e.g. <em>Get cookies.txt LOCALLY</em>) and paste below, or point to a file on the server.
            </p>
            <div className="flex gap-1.5 mt-1">
              <input
                disabled={locked.ytDlpCookiesPath}
                value={ytDlpCookiesPath}
                onChange={(e) => setYtDlpCookiesPath(e.target.value)}
                placeholder="~/.config/popcorn/youtube-cookies.txt"
                className={cx(inputCls, "font-mono")}
              />
              <Button
                size="xs"
                variant="secondary"
                loading={testing === "ytdlpCookies"}
                onClick={() => void test("ytdlpCookies", ytDlpCookiesPath)}
              >
                Test
              </Button>
            </div>
            <TestResultChip result={results.ytdlpCookies} />
          </div>
          {!locked.ytDlpCookiesPath && (
            <div className="flex flex-col gap-1.5 rounded-lg border border-line bg-panel p-2.5">
              <textarea
                rows={4}
                value={cookiesText}
                onChange={(e) => setCookiesText(e.target.value)}
                placeholder="# Netscape HTTP Cookie File — paste exported YouTube cookies here…"
                spellCheck={false}
                className="w-full rounded-md border border-line-strong bg-surface p-2 font-mono text-[12.5px] text-ink outline-none focus:border-accent resize-y"
              />
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-[11.5px] text-ink-3">
                  Saved with mode <span className="font-mono">0600</span> and immediately verified against YouTube.
                </span>
                <div className="flex items-center gap-1.5">
                  <input
                    ref={cookiesFileRef}
                    type="file"
                    accept=".txt,text/plain"
                    className="hidden"
                    onChange={(e) => {
                      const f = e.target.files?.[0];
                      if (f) void uploadCookiesFile(f);
                    }}
                  />
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={savingCookies}
                    onClick={() => cookiesFileRef.current?.click()}
                  >
                    <Upload className="h-3 w-3" />
                    Upload file…
                  </Button>
                  <Button
                    size="xs"
                    variant="primary"
                    loading={savingCookies}
                    disabled={!cookiesText.trim()}
                    onClick={() => void savePastedCookies()}
                  >
                    Save &amp; verify pasted cookies
                  </Button>
                </div>
              </div>
            </div>
          )}
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 pt-2 border-t border-line">
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Server Log Level (live)
              <EnvLockBadge locked={locked.logLevel} />
            </span>
            <select
              disabled={locked.logLevel}
              value={logLevel}
              onChange={(e) => setLogLevel(e.target.value)}
              className={inputCls}
            >
              <option value="debug">debug</option>
              <option value="info">info</option>
              <option value="warn">warn</option>
              <option value="error">error</option>
            </select>
          </label>
        </div>
      </div>

      {/* Bootstrap read-only info */}
      <div className="rounded-lg border border-line bg-panel p-3.5 text-[12.5px] text-ink-3 grid grid-cols-1 sm:grid-cols-3 gap-2">
        <div>
          <div className="text-[11.5px] uppercase tracking-wider text-ink-3">Listen Address</div>
          <div className="font-mono text-ink-2 mt-0.5">{settings.listen}</div>
        </div>
        <div>
          <div className="text-[11.5px] uppercase tracking-wider text-ink-3">SQLite Database</div>
          <div className="font-mono text-ink-2 mt-0.5 truncate" title={settings.databasePath}>
            {settings.databasePath}
          </div>
        </div>
        <div>
          <div className="text-[11.5px] uppercase tracking-wider text-ink-3">Config File</div>
          <div className="font-mono text-ink-2 mt-0.5 truncate" title={settings.configPath || "None"}>
            {settings.configPath || "Environment / defaults only"}
          </div>
        </div>
      </div>

      <div className="flex justify-end">
        <Button size="sm" variant="primary" loading={saving} onClick={() => void save()}>
          <Save className="h-3.5 w-3.5" />
          Save Transcoding & Tools
        </Button>
      </div>
    </div>
  );
}

/* =========================== 4. Scanner =========================== */

function ScannerPanel({
  settings,
  onUpdated,
}: {
  settings: AdminSettings;
  onUpdated: (next: AdminSettings) => void;
}) {
  const { toast } = useToast();
  const [scanOnStart, setScanOnStart] = useState(settings.scanner.scanOnStart);
  const [autoScan, setAutoScan] = useState(settings.scanner.autoScan);
  const [fillNewTitles, setFillNewTitles] = useState(settings.scanner.fillNewTitles);
  const [autoScanInterval, setAutoScanInterval] = useState(settings.scanner.autoScanInterval);
  const [reconcileInterval, setReconcileInterval] = useState(settings.scanner.reconcileInterval);
  const [scanTimeout, setScanTimeout] = useState(settings.scanner.scanTimeout);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setScanOnStart(settings.scanner.scanOnStart);
    setAutoScan(settings.scanner.autoScan);
    setFillNewTitles(settings.scanner.fillNewTitles);
    setAutoScanInterval(settings.scanner.autoScanInterval);
    setReconcileInterval(settings.scanner.reconcileInterval);
    setScanTimeout(settings.scanner.scanTimeout);
  }, [settings]);

  const save = async () => {
    setSaving(true);
    try {
      const next = await api<AdminSettings>("/api/admin/settings", {
        method: "PUT",
        body: {
          scanner: { scanOnStart, autoScan, fillNewTitles, autoScanInterval, reconcileInterval, scanTimeout },
        },
      });
      onUpdated(next);
      toast("Scanner schedule updated live", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const locked = settings.lockedByEnv || {};

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="font-display text-base font-bold text-ink">Library Scanner Schedule</h2>
        <p className="text-xs text-ink-3">
          Changes reload the background scanner loop immediately without restarting popcornd.
        </p>
      </div>

      <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-4">
        <div className="flex flex-col gap-3">
          <label className="flex items-start gap-2.5 cursor-pointer">
            <input
              type="checkbox"
              disabled={locked.scanOnStart}
              checked={scanOnStart}
              onChange={(e) => setScanOnStart(e.target.checked)}
              className="mt-0.5 accent-accent"
            />
            <div>
              <div className="text-xs font-semibold text-ink flex items-center gap-1.5">
                Full scan on server startup
                <EnvLockBadge locked={locked.scanOnStart} />
              </div>
              <div className="text-[12.5px] text-ink-3">
                Walk all libraries when popcornd boots. Turn off if you use popcorn-watch or Studio Inbox.
              </div>
            </div>
          </label>

          <label className="flex items-start gap-2.5 cursor-pointer">
            <input
              type="checkbox"
              disabled={locked.autoScan}
              checked={autoScan}
              onChange={(e) => setAutoScan(e.target.checked)}
              className="mt-0.5 accent-accent"
            />
            <div>
              <div className="text-xs font-semibold text-ink flex items-center gap-1.5">
                Periodic auto-scan
                <EnvLockBadge locked={locked.autoScan} />
              </div>
              <div className="text-[12.5px] text-ink-3">
                Check library folders for modified directories at the interval below.
              </div>
            </div>
          </label>

          <label className="flex items-start gap-2.5 cursor-pointer">
            <input
              type="checkbox"
              checked={fillNewTitles}
              onChange={(e) => setFillNewTitles(e.target.checked)}
              className="mt-0.5 accent-accent"
            />
            <div>
              <div className="text-xs font-semibold text-ink">Fill in new unmatched titles</div>
              <div className="text-[12.5px] text-ink-3">
                Run Fill Missing on titles a scan adds without an NFO or provider IDs. Only confident TMDb matches
                are written; the rest stay in Maintenance for Identify.
              </div>
            </div>
          </label>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3 pt-3 border-t border-line">
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Auto-scan Interval
              <EnvLockBadge locked={locked.autoScanInterval} />
            </span>
            <input
              disabled={locked.autoScanInterval}
              value={autoScanInterval}
              onChange={(e) => setAutoScanInterval(e.target.value)}
              placeholder="e.g. 15m or 6h"
              className={cx(inputCls, "font-mono")}
            />
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Reconciliation Sweep (when auto-scan off)
              <EnvLockBadge locked={locked.reconcileInterval} />
            </span>
            <input
              disabled={locked.reconcileInterval}
              value={reconcileInterval}
              onChange={(e) => setReconcileInterval(e.target.value)}
              placeholder="e.g. 1h (0s to disable)"
              className={cx(inputCls, "font-mono")}
            />
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center gap-1.5">
              Scan Timeout
              <EnvLockBadge locked={locked.scanTimeout} />
            </span>
            <input
              disabled={locked.scanTimeout}
              value={scanTimeout}
              onChange={(e) => setScanTimeout(e.target.value)}
              placeholder="e.g. 30m"
              className={cx(inputCls, "font-mono")}
            />
          </label>
        </div>
      </div>

      <div className="flex justify-end">
        <Button size="sm" variant="primary" loading={saving} onClick={() => void save()}>
          <Save className="h-3.5 w-3.5" />
          Save Scanner Settings
        </Button>
      </div>
    </div>
  );
}

/* =========================== 5. Users & Library Access =========================== */

function UsersPanel({
  me,
  users,
  libraries,
  onReload,
}: {
  me: User;
  users: User[];
  libraries: AdminLibrary[];
  onReload: () => Promise<void>;
}) {
  const { toast } = useToast();
  const [selected, setSelected] = useState<number | "new">(me.id);
  const current = selected === "new" ? null : users.find((u) => u.id === selected) || users[0] || null;

  // Edit user state
  const [displayName, setDisplayName] = useState("");
  const [password, setPassword] = useState("");
  const [isAdmin, setIsAdmin] = useState(false);
  const [disabled, setDisabled] = useState(false);
  const [restrictLibs, setRestrictLibs] = useState(false);
  const [allowedLibs, setAllowedLibs] = useState<string[]>([]);

  // New user state
  const [newUsername, setNewUsername] = useState("");
  const [newDisplay, setNewDisplay] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [newIsAdmin, setNewIsAdmin] = useState(false);
  const [newRestrict, setNewRestrict] = useState(false);
  const [newAllowed, setNewAllowed] = useState<string[]>([]);

  const [saving, setSaving] = useState(false);
  const [uploadingAvatar, setUploadingAvatar] = useState(false);
  const [traktStatus, setTraktStatus] = useState<{ configured?: boolean; connected?: boolean; expiresAt?: string } | null>(null);
  const [importingTrakt, setImportingTrakt] = useState(false);
  const avatarInputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (!current) {
      setTraktStatus(null);
      return;
    }
    setDisplayName(current.displayName || "");
    setPassword("");
    setIsAdmin(Boolean(current.isAdmin));
    setDisabled(Boolean(current.disabled));
    setRestrictLibs(Boolean(current.restrictLibraries));
    setAllowedLibs(current.allowedLibraries ? [...current.allowedLibraries] : libraries.map((l) => l.id));
    setTraktStatus(null);
    api<{ configured?: boolean; connected?: boolean; expiresAt?: string }>(`/api/users/${current.id}/trakt`)
      .then((res) => setTraktStatus(res))
      .catch(() => setTraktStatus(null));
  }, [current, libraries]);

  const uploadAvatar = async (file: File) => {
    if (!current) return;
    setUploadingAvatar(true);
    try {
      const fd = new FormData();
      fd.append("avatar", file);
      await api(`/api/users/${current.id}/avatar`, { method: "POST", body: fd });
      await onReload();
      toast("Avatar updated", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setUploadingAvatar(false);
    }
  };

  const removeAvatar = async () => {
    if (!current) return;
    setUploadingAvatar(true);
    try {
      await api(`/api/users/${current.id}/avatar`, { method: "DELETE" });
      await onReload();
      toast("Avatar removed", "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setUploadingAvatar(false);
    }
  };

  const importUserTrakt = async () => {
    if (!current) return;
    setImportingTrakt(true);
    try {
      const s = await api<{ itemsMarked?: number; moviesMatched?: number; episodesMatched?: number }>(
        `/api/users/${current.id}/trakt/import-watched`,
        { method: "POST" },
      );
      toast(
        `Imported watched status (${s.itemsMarked || 0} marked · ${s.moviesMatched || 0} movies, ${s.episodesMatched || 0} episodes)`,
        "ok",
      );
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setImportingTrakt(false);
    }
  };

  const toggleLib = (list: string[], setter: (v: string[]) => void, id: string) => {
    setter(list.includes(id) ? list.filter((x) => x !== id) : [...list, id]);
  };

  const saveUser = async () => {
    if (!current) return;
    setSaving(true);
    try {
      await api(`/api/users/${current.id}`, {
        method: "PUT",
        body: {
          displayName,
          password,
          isAdmin,
          disabled: current.id === me.id ? false : disabled,
          restrictLibraries: isAdmin ? false : restrictLibs,
          allowedLibraries: isAdmin || !restrictLibs ? [] : allowedLibs,
        },
      });
      setPassword("");
      await onReload();
      toast(`Saved ${current.username}`, "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const createUser = async () => {
    if (!newUsername.trim() || newPassword.length < 6) {
      toast("Username and password (min 6 chars) are required", "error");
      return;
    }
    setSaving(true);
    try {
      const created = await api<User>("/api/users", {
        method: "POST",
        body: {
          username: newUsername.trim(),
          displayName: newDisplay.trim(),
          password: newPassword,
          isAdmin: newIsAdmin,
          restrictLibraries: newIsAdmin ? false : newRestrict,
          allowedLibraries: newIsAdmin || !newRestrict ? [] : newAllowed,
        },
      });
      setNewUsername("");
      setNewDisplay("");
      setNewPassword("");
      setNewIsAdmin(false);
      setNewRestrict(false);
      setNewAllowed([]);
      await onReload();
      setSelected(created.id);
      toast(`Created user ${created.username}`, "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="font-display text-base font-bold text-ink">Users & Library Access</h2>
        <p className="text-xs text-ink-3">
          Create accounts, toggle admin access, or restrict non-admin users to specific libraries.
        </p>
      </div>

      <div className="grid grid-cols-1 md:grid-cols-12 gap-4">
        {/* User list */}
        <div className="md:col-span-4 rounded-lg border border-line bg-surface overflow-hidden self-start">
          <div className="border-b border-line bg-rail px-3.5 py-2 text-[11.5px] font-semibold uppercase tracking-wider text-ink-3 flex items-center justify-between">
            <span>Accounts ({users.length})</span>
            <button
              type="button"
              onClick={() => {
                setSelected("new");
                setNewAllowed(libraries.map((l) => l.id));
              }}
              className="inline-flex items-center gap-1 text-accent hover:underline font-medium normal-case tracking-normal cursor-pointer"
            >
              <Plus className="h-3 w-3" />
              New
            </button>
          </div>
          <div className="divide-y divide-line/60">
            {users.map((u) => (
              <button
                key={u.id}
                type="button"
                onClick={() => setSelected(u.id)}
                className={cx(
                  "flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors cursor-pointer",
                  selected === u.id
                    ? "bg-accent-soft/80 text-accent shadow-[inset_2px_0_0_0_var(--color-accent)]"
                    : "text-ink hover:bg-surface-2/60",
                )}
              >
                <div className="flex items-center gap-2.5 min-w-0">
                  <span className="inline-flex h-7 w-7 shrink-0 items-center justify-center overflow-hidden rounded-full bg-surface-2 text-[12px] font-bold text-ink-2">
                    {u.avatar ? (
                      <img
                        src={`/api/users/${u.id}/avatar?v=${encodeURIComponent(u.avatar)}`}
                        alt=""
                        className="h-full w-full object-cover"
                      />
                    ) : (
                      (u.displayName || u.username || "?").slice(0, 1).toUpperCase()
                    )}
                  </span>
                  <div className="min-w-0">
                    <div className="text-xs font-semibold truncate">{u.displayName || u.username}</div>
                    <div className="text-[11.5px] text-ink-3 truncate">
                      {u.username} · {u.isAdmin ? "Admin" : u.restrictLibraries ? `${u.allowedLibraries?.length || 0} libs` : "All libs"}
                      {u.disabled ? " · Disabled" : ""}
                    </div>
                  </div>
                </div>
                {u.id === me.id && (
                  <span className="rounded border border-line bg-panel px-1.5 py-0 text-[11px] font-semibold text-ink-2">You</span>
                )}
              </button>
            ))}
          </div>
        </div>

        {/* User form */}
        <div className="md:col-span-8 rounded-lg border border-line bg-surface p-4 flex flex-col gap-4">
          {selected === "new" ? (
            <>
              <div className="text-sm font-semibold text-ink">Create New User</div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="flex flex-col gap-1">
                  <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Username</span>
                  <input value={newUsername} onChange={(e) => setNewUsername(e.target.value)} className={inputCls} />
                </label>
                <label className="flex flex-col gap-1">
                  <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Display Name</span>
                  <input value={newDisplay} onChange={(e) => setNewDisplay(e.target.value)} className={inputCls} />
                </label>
                <label className="sm:col-span-2 flex flex-col gap-1">
                  <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Password (min 6 chars)</span>
                  <input
                    type="password"
                    value={newPassword}
                    onChange={(e) => setNewPassword(e.target.value)}
                    className={inputCls}
                  />
                </label>
              </div>
              <label className="inline-flex items-center gap-2 text-xs text-ink cursor-pointer">
                <input
                  type="checkbox"
                  checked={newIsAdmin}
                  onChange={(e) => setNewIsAdmin(e.target.checked)}
                  className="accent-accent"
                />
                Administrator (full access to all libraries & Cinnamon Studio)
              </label>
              {!newIsAdmin && (
                <div className="rounded-lg border border-line bg-panel p-3 flex flex-col gap-2.5">
                  <label className="inline-flex items-center gap-2 text-xs font-medium text-ink cursor-pointer">
                    <input
                      type="checkbox"
                      checked={newRestrict}
                      onChange={(e) => setNewRestrict(e.target.checked)}
                      className="accent-accent"
                    />
                    Restrict access to specific libraries
                  </label>
                  {newRestrict && (
                    <div className="flex flex-wrap gap-2 pl-5">
                      {libraries.map((lib) => (
                        <label
                          key={lib.id}
                          className="inline-flex items-center gap-1.5 rounded-md border border-line bg-surface px-2.5 py-1 text-xs text-ink cursor-pointer"
                        >
                          <input
                            type="checkbox"
                            checked={newAllowed.includes(lib.id)}
                            onChange={() => toggleLib(newAllowed, setNewAllowed, lib.id)}
                            className="accent-accent"
                          />
                          {lib.name}
                        </label>
                      ))}
                    </div>
                  )}
                </div>
              )}
              <div className="flex justify-end">
                <Button size="sm" variant="primary" loading={saving} onClick={() => void createUser()}>
                  <Plus className="h-3.5 w-3.5" />
                  Create User
                </Button>
              </div>
            </>
          ) : current ? (
            <>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3">
                  <span className="inline-flex h-11 w-11 shrink-0 items-center justify-center overflow-hidden rounded-full bg-surface-2 text-sm font-bold text-ink-2">
                    {current.avatar ? (
                      <img
                        src={`/api/users/${current.id}/avatar?v=${encodeURIComponent(current.avatar)}`}
                        alt=""
                        className="h-full w-full object-cover"
                      />
                    ) : (
                      (current.displayName || current.username || "?").slice(0, 1).toUpperCase()
                    )}
                  </span>
                  <div>
                    <div className="text-sm font-semibold text-ink">{current.displayName || current.username}</div>
                    <div className="text-[12.5px] text-ink-3 font-mono">@{current.username}</div>
                  </div>
                </div>
                <div className="flex items-center gap-1.5">
                  <input
                    ref={avatarInputRef}
                    type="file"
                    hidden
                    accept="image/jpeg,image/png,image/gif,image/webp"
                    onChange={(e) => {
                      const f = e.target.files?.[0];
                      if (f) void uploadAvatar(f);
                      e.target.value = "";
                    }}
                  />
                  <Button
                    size="xs"
                    variant="secondary"
                    loading={uploadingAvatar}
                    onClick={() => avatarInputRef.current?.click()}
                  >
                    {current.avatar ? "Change avatar" : "Upload avatar"}
                  </Button>
                  {current.avatar && (
                    <Button size="xs" variant="ghost" disabled={uploadingAvatar} onClick={() => void removeAvatar()}>
                      Remove
                    </Button>
                  )}
                </div>
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <label className="flex flex-col gap-1">
                  <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">Display Name</span>
                  <input value={displayName} onChange={(e) => setDisplayName(e.target.value)} className={inputCls} />
                </label>
                <label className="flex flex-col gap-1">
                  <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">New Password</span>
                  <input
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="Leave blank to keep unchanged"
                    className={inputCls}
                  />
                </label>
              </div>

              <div className="flex flex-wrap gap-4">
                <label className="inline-flex items-center gap-2 text-xs text-ink cursor-pointer">
                  <input
                    type="checkbox"
                    checked={isAdmin}
                    onChange={(e) => setIsAdmin(e.target.checked)}
                    className="accent-accent"
                  />
                  Administrator
                </label>
                <label className="inline-flex items-center gap-2 text-xs text-ink cursor-pointer">
                  <input
                    type="checkbox"
                    disabled={current.id === me.id}
                    checked={disabled}
                    onChange={(e) => setDisabled(e.target.checked)}
                    className="accent-accent"
                  />
                  Disabled {current.id === me.id ? "(cannot disable yourself)" : ""}
                </label>
              </div>

              {/* Per-user library access */}
              <div className="rounded-lg border border-line bg-panel p-3.5 flex flex-col gap-2.5">
                <div className="text-xs font-semibold text-ink">Library Access</div>
                {isAdmin ? (
                  <div className="text-[12.5px] text-ink-3">
                    Administrators always have unrestricted access to every library.
                  </div>
                ) : (
                  <>
                    <label className="inline-flex items-center gap-2 text-xs text-ink cursor-pointer">
                      <input
                        type="checkbox"
                        checked={restrictLibs}
                        onChange={(e) => setRestrictLibs(e.target.checked)}
                        className="accent-accent"
                      />
                      Restrict to selected libraries only
                    </label>
                    {restrictLibs ? (
                      <div className="flex flex-wrap gap-2 pl-5">
                        {libraries.map((lib) => (
                          <label
                            key={lib.id}
                            className="inline-flex items-center gap-1.5 rounded-md border border-line bg-surface px-2.5 py-1.5 text-xs text-ink cursor-pointer"
                          >
                            <input
                              type="checkbox"
                              checked={allowedLibs.includes(lib.id)}
                              onChange={() => toggleLib(allowedLibs, setAllowedLibs, lib.id)}
                              className="accent-accent"
                            />
                            <span>{lib.name}</span>
                            <span className="text-[11.5px] text-ink-3">({lib.type})</span>
                          </label>
                        ))}
                        {allowedLibs.length === 0 && (
                          <div className="w-full text-[12.5px] text-warn">
                            No libraries selected — this user will see an empty library until you enable at least one.
                          </div>
                        )}
                      </div>
                    ) : (
                      <div className="pl-5 text-[12.5px] text-ink-3">
                        This user can browse and watch all configured libraries.
                      </div>
                    )}
                  </>
                )}
              </div>

              {/* Per-user Trakt status */}
              <div className="rounded-lg border border-line bg-panel p-3 flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-xs font-semibold text-ink">Trakt</div>
                  <div className="text-[12.5px] text-ink-3">
                    {!traktStatus
                      ? "Checking…"
                      : !traktStatus.configured
                        ? "Trakt is not configured on this server."
                        : !traktStatus.connected
                          ? "Not linked — users link their own account in Cinnamon Settings → Trakt."
                          : `Linked${traktStatus.expiresAt ? ` · valid until ${new Date(traktStatus.expiresAt).toLocaleDateString()}` : ""}`}
                  </div>
                </div>
                {traktStatus?.connected && (
                  <Button size="xs" variant="secondary" loading={importingTrakt} onClick={() => void importUserTrakt()}>
                    Import watched
                  </Button>
                )}
              </div>

              <div className="flex justify-end">
                <Button size="sm" variant="primary" loading={saving} onClick={() => void saveUser()}>
                  <Save className="h-3.5 w-3.5" />
                  Save Changes
                </Button>
              </div>
            </>
          ) : null}
        </div>
      </div>
    </div>
  );
}

/* =========================== 6. App Builds =========================== */

function AppsPanel({
  apps,
  onReload,
}: {
  apps: AppBuildsResponse | null;
  onReload: () => Promise<void>;
}) {
  return (
    <div className="flex flex-col gap-4">
      <div>
        <h2 className="font-display text-base font-bold text-ink">Android App Builds</h2>
        <p className="text-xs text-ink-3">
          Uploaded APKs are stored in SQLite and served directly to Cinnamon Android TV & Companion devices without touching config.toml.
        </p>
      </div>
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <AppBuildCard title="Android TV" appKey="tv" info={apps?.tv} onReload={onReload} />
        <AppBuildCard title="Phone Companion" appKey="companion" info={apps?.companion} onReload={onReload} />
      </div>
    </div>
  );
}

function AppBuildCard({
  title,
  appKey,
  info,
  onReload,
}: {
  title: string;
  appKey: "tv" | "companion";
  info?: AppBuildInfo;
  onReload: () => Promise<void>;
}) {
  const { toast } = useToast();
  const [file, setFile] = useState<File | null>(null);
  const [notes, setNotes] = useState("");
  const [versionCode, setVersionCode] = useState("");
  const [versionName, setVersionName] = useState("");
  const [uploading, setUploading] = useState(false);

  const upload = async () => {
    if (!file) {
      toast("Select an APK file first", "error");
      return;
    }
    setUploading(true);
    try {
      const fd = new FormData();
      fd.append("apk", file);
      if (notes.trim()) fd.append("notes", notes.trim());
      if (versionCode.trim()) fd.append("versionCode", versionCode.trim());
      if (versionName.trim()) fd.append("versionName", versionName.trim());
      await api(`/api/app/${appKey}/upload`, { method: "POST", body: fd });
      setFile(null);
      setNotes("");
      setVersionCode("");
      setVersionName("");
      await onReload();
      toast(`Uploaded ${title} APK`, "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setUploading(false);
    }
  };

  const remove = async () => {
    if (!window.confirm(`Remove the uploaded ${title} APK?`)) return;
    setUploading(true);
    try {
      await api(`/api/app/${appKey}/update`, { method: "DELETE" });
      await onReload();
      toast(`Cleared uploaded ${title} APK`, "ok");
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setUploading(false);
    }
  };

  return (
    <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-3">
      <div className="flex items-start justify-between gap-2">
        <div>
          <div className="text-sm font-semibold text-ink">{title}</div>
          <div className="text-xs text-ink-3 mt-0.5">
            {info?.configured
              ? `v${info.versionName || "?"} (code ${info.versionCode || "?"})${info.sizeBytes ? ` · ${formatBytes(info.sizeBytes)}` : ""}`
              : "No build uploaded yet"}
          </div>
          {info?.error && <div className="text-[12.5px] text-danger mt-0.5">{info.error}</div>}
        </div>
        {info?.configured && info.source === "upload" && (
          <Button size="xs" variant="danger" loading={uploading} onClick={() => void remove()}>
            <Trash2 className="h-3 w-3" />
          </Button>
        )}
      </div>

      <div className="flex flex-col gap-2 pt-2 border-t border-line">
        <input
          type="file"
          accept=".apk,application/vnd.android.package-archive"
          onChange={(e) => setFile(e.target.files?.[0] || null)}
          className="text-xs text-ink-2 file:mr-2 file:rounded file:border-0 file:bg-surface-2 file:px-2.5 file:py-1 file:text-xs file:font-medium file:text-ink hover:file:bg-surface-hover"
        />
        <input
          value={notes}
          onChange={(e) => setNotes(e.target.value)}
          placeholder="Release notes (optional)"
          className={inputCls}
        />
        <details className="text-[12.5px] text-ink-3">
          <summary className="cursor-pointer hover:text-ink-2">Version override (optional)</summary>
          <div className="mt-2 grid grid-cols-2 gap-2">
            <input
              type="number"
              min={1}
              value={versionCode}
              onChange={(e) => setVersionCode(e.target.value)}
              placeholder="Version code"
              className={cx(inputCls, "font-mono")}
            />
            <input
              value={versionName}
              onChange={(e) => setVersionName(e.target.value)}
              placeholder="Version name"
              className={cx(inputCls, "font-mono")}
            />
          </div>
        </details>
        <div className="flex justify-end">
          <Button size="xs" variant="primary" disabled={!file} loading={uploading} onClick={() => void upload()}>
            <Upload className="h-3 w-3" />
            Upload APK
          </Button>
        </div>
      </div>
    </div>
  );
}

type ArrOptions = { profiles: { id: number; name: string }[]; roots: { path: string }[] };
const emptyEndpoint: ArrEndpoint = { url: "", qualityProfileId: 0, rootFolder: "" };

function ArrSettings({ service, value, onChange }: {
  service: "sonarr" | "radarr";
  value: ArrEndpoint;
  onChange: (patch: Partial<ArrEndpoint>) => void;
}) {
  const name = service === "sonarr" ? "Sonarr" : "Radarr";
  const [enabled, setEnabled] = useState(Boolean(value.url));
  const [options, setOptions] = useState<ArrOptions>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const connect = async () => {
    setBusy(true);
    setError("");
    try {
      const result = await api<ArrOptions>("/api/admin/acquisition/options", {
        method: "POST", body: { service, url: value.url, apiKey: value.apiKey },
      });
      setOptions(result);
      onChange({
        qualityProfileId: result.profiles.some(p => p.id === value.qualityProfileId) ? value.qualityProfileId : 0,
        rootFolder: result.roots.some(r => r.path === value.rootFolder) ? value.rootFolder : "",
      });
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <fieldset disabled={busy} className="flex flex-col gap-3 rounded-lg border border-line p-3 text-xs">
      <label className="flex items-center gap-2 font-semibold text-ink">
        <input type="checkbox" className="accent-accent" checked={enabled} onChange={e => {
          setEnabled(e.target.checked);
          if (!e.target.checked) {
            onChange({ ...emptyEndpoint, apiKey: "", keySet: false });
            setOptions(undefined);
            setError("");
          }
        }} />
        {name} · {service === "sonarr" ? "TV shows" : "Movies"}
      </label>
      {enabled && <>
        <label className="flex flex-col gap-1">Base URL
          <input className={inputCls} placeholder={service === "sonarr" ? "http://localhost:8989" : "http://localhost:7878"}
            value={value.url} onChange={e => {
              setOptions(undefined);
              setError("");
              onChange({ ...emptyEndpoint, url: e.target.value, apiKey: "", keySet: false });
            }} />
        </label>
        <label className="flex flex-col gap-1">API key
          <input type="password" autoComplete="new-password" className={inputCls} placeholder={value.keySet ? "Saved · Leave blank to keep" : "Paste API key"}
            value={value.apiKey || ""} onChange={e => {
              setOptions(undefined);
              setError("");
              onChange({ apiKey: e.target.value, rootFolder: "", qualityProfileId: 0 });
            }} />
        </label>
        <Button size="sm" loading={busy} disabled={!value.url || (!value.apiKey && !value.keySet)} onClick={() => void connect()}>
          Test and load profiles
        </Button>
        {error && <span role="alert" className="text-warn">{error}</span>}
        {options ? <>
          <span role="status" className="text-ok">Connected to {name}</span>
          <label className="flex flex-col gap-1">Quality profile
            <select className={inputCls} value={value.qualityProfileId} onChange={e => onChange({ qualityProfileId: Number(e.target.value) })}>
              <option value={0}>Choose profile</option>
              {options.profiles.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
          </label>
          <label className="flex flex-col gap-1">Root folder
            <select className={inputCls} value={value.rootFolder} onChange={e => onChange({ rootFolder: e.target.value })}>
              <option value="">Choose folder</option>
              {options.roots.map(r => <option key={r.path}>{r.path}</option>)}
            </select>
          </label>
        </> : value.rootFolder && <span className="break-all text-ink-2">Profile #{value.qualityProfileId} · {value.rootFolder}</span>}
      </>}
    </fieldset>
  );
}

function AcquisitionPanel({ users }: { users: User[] }) {
  const { toast } = useToast();
  const [cfg, setCfg] = useState<AcquisitionConfig | null>(null);
  const [webhookUrl, setWebhookUrl] = useState("");
  const [tokenInput, setTokenInput] = useState("");
  const [revealedToken, setRevealedToken] = useState("");
  const [autoMode, setAutoMode] = useState<"admin" | "all" | "users">("admin");
  const [autoUsers, setAutoUsers] = useState<number[]>([]);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState<{ ok: boolean; detail: string } | undefined>(undefined);

  const load = useCallback(async () => {
    try {
      const res = await api<AcquisitionConfig>("/api/admin/acquisition");
      setCfg(res);
      setWebhookUrl(res.webhookUrl || "");
      setAutoMode(res.autoApproveMode || "admin");
      setAutoUsers(res.autoApproveUsers || []);
    } catch (e) {
      toast(`Could not load acquisition settings: ${(e as Error).message}`, "error");
    }
  }, [toast]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = async (extra?: { generateToken?: boolean; clearToken?: boolean }) => {
    setSaving(true);
    try {
      const res = await api<AcquisitionConfig>("/api/admin/acquisition", {
        method: "PUT",
        body: {
          providers: cfg?.providers,
          webhookUrl: bridge ? webhookUrl : undefined,
          apiToken: bridge ? tokenInput.trim() || undefined : undefined,
          generateToken: extra?.generateToken || false,
          clearToken: extra?.clearToken || false,
          autoApproveMode: autoMode,
          autoApproveUsers: autoUsers,
        },
      });
      setCfg(res);
      setTokenInput("");
      if (res.apiToken) {
        setRevealedToken(res.apiToken);
        toast("Generated new shared API token — copy it now", "ok");
      } else if (extra?.clearToken) {
        setRevealedToken("");
        toast("API token cleared");
      } else {
        toast("Acquisition settings saved", "ok");
      }
    } catch (e) {
      toast((e as Error).message, "error");
    } finally {
      setSaving(false);
    }
  };

  const testWebhook = async () => {
    setTesting(true);
    setTestResult(undefined);
    try {
      const res = await api<{ ok: boolean; status?: number; error?: string; latencyMs: number }>(
        "/api/admin/acquisition/test",
        { method: "POST" },
      );
      setTestResult({
        ok: res.ok,
        detail: res.ok
          ? `HTTP ${res.status} · ${res.latencyMs} ms`
          : res.error || `HTTP ${res.status} (${res.latencyMs} ms)`,
      });
    } catch (e) {
      setTestResult({ ok: false, detail: (e as Error).message });
    } finally {
      setTesting(false);
    }
  };

  const toggleAutoUser = (id: number) => {
    setAutoUsers((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  };

  const provider = cfg?.providers.provider;
  const bridge = provider === "fetch" || provider === "bridge";
  const nonAdminUsers = users.filter((u) => !u.isAdmin);

  return (
    <div className="flex flex-col gap-5">
      <div>
        <h2 className="text-sm font-semibold text-ink">Acquisition</h2>
        <p className="mt-0.5 text-xs text-ink-3">
          Choose how popcornd handles approved requests.
        </p>
      </div>


      <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-4">
        {cfg && <label className="flex flex-col gap-1 text-xs font-medium">Acquisition provider
          <select className={inputCls} value={provider} onChange={e => {
            const next = e.target.value as AcquisitionConfig["providers"]["provider"];
            setCfg({ ...cfg, providers: { ...cfg.providers, provider: next } });
            setTestResult(undefined);
          }}>
            <option value="disabled">Disabled</option>
            <option value="fetch">popcorn-fetch</option>
            <option value="arr">Sonarr / Radarr</option>
            <option value="bridge">Custom bridge</option>
          </select>
        </label>}
        {provider === "disabled" && <p className="text-xs text-ink-2">Requests stay in popcornd for manual handling.</p>}
        {cfg && provider === "arr" && <>
          <p className="text-xs text-ink-2">
            Saving sends approved requests to each enabled service. Choose folders that popcornd scans.
            Sonarr and Radarr import directly into their libraries. Stop any previous downloader first.
          </p>
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-start">
            {(["sonarr", "radarr"] as const).map(service => (
              <ArrSettings key={service} service={service} value={cfg.providers[service]} onChange={patch =>
                setCfg(prev => prev && ({ ...prev, providers: { ...prev.providers, [service]: { ...prev.providers[service], ...patch } } }))
              } />
            ))}
          </div>
          {cfg.providers.sonarr.url && <label className="flex items-start gap-2 text-xs">
            <input type="checkbox" className="accent-accent" checked={cfg.providers.syncMonitored}
              onChange={e => setCfg({ ...cfg, providers: { ...cfg.providers, syncMonitored: e.target.checked } })} />
            Add monitored shows missing from Sonarr for future episodes. Existing Sonarr settings stay unchanged.
          </label>}
        </>}
        {bridge && <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          <div className="flex flex-col gap-1.5">
            <label className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">
              Outbound Webhook URL
            </label>
            <input
              value={webhookUrl}
              onChange={(e) => setWebhookUrl(e.target.value)}
              placeholder="http://127.0.0.1:8190/webhook"
              className={cx(inputCls, "font-mono")}
            />
            <span className="text-[11.5px] text-ink-3">
              popcornd sends <code className="font-mono">request.approved</code> and{" "}
              <code className="font-mono">show.monitored</code> events here with the shared Bearer token.
            </span>
            <div className="mt-1 flex items-center gap-2">
              <Button
                size="xs"
                variant="secondary"
                disabled={!webhookUrl.trim()}
                loading={testing}
                onClick={() => void testWebhook()}
              >
                Send test ping
              </Button>
            </div>
            <TestResultChip result={testResult} />
          </div>

          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between gap-2">
              <label className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">
                Shared API Token
              </label>
              {cfg?.apiTokenSet && (
                <span className="font-mono text-[11px] text-ok">{cfg.apiTokenPreview}</span>
              )}
            </div>
            <input
              type="password"
              value={tokenInput}
              onChange={(e) => setTokenInput(e.target.value)}
              placeholder={cfg?.apiTokenSet ? "Enter new token to replace…" : "Generate or paste a shared secret"}
              className={cx(inputCls, "font-mono")}
            />
            <div className="flex flex-wrap items-center gap-1.5 mt-1">
              <Button size="xs" variant="secondary" loading={saving} onClick={() => void save({ generateToken: true })}>
                <KeyRound className="h-3 w-3" />
                Generate token
              </Button>
              {cfg?.apiTokenSet && (
                <Button size="xs" variant="ghost" loading={saving} onClick={() => void save({ clearToken: true })}>
                  Clear
                </Button>
              )}
            </div>
            {revealedToken && (
              <div className="mt-1.5 flex items-center gap-2 rounded-md border border-ok/35 bg-ok/10 px-2.5 py-1.5 text-[11.5px] text-ok">
                <code className="min-w-0 flex-1 truncate font-mono">{revealedToken}</code>
                <button
                  type="button"
                  onClick={() => {
                    void navigator.clipboard.writeText(revealedToken);
                    toast("Token copied to clipboard", "ok");
                  }}
                  className="inline-flex items-center gap-1 rounded border border-ok/40 px-1.5 py-0.5 text-[11px] hover:bg-ok/20 cursor-pointer"
                >
                  <Copy className="h-3 w-3" />
                  Copy
                </button>
              </div>
            )}
          </div>
        </div>}

        {/* Auto-approve policy */}
        <div className="pt-3 border-t border-line flex flex-col gap-2">
          <span className="text-[11.5px] font-semibold uppercase tracking-wider text-ink-3">
            Request Auto-Approval Policy
          </span>
          <div className="flex flex-wrap items-center gap-3 text-xs text-ink">
            {(
              [
                ["admin", "Admins only (non-admin requests wait in Pending)"],
                ["all", "Auto-approve all users"],
                ["users", "Selected users"],
              ] as const
            ).map(([mode, label]) => (
              <label key={mode} className="inline-flex items-center gap-1.5 cursor-pointer">
                <input
                  type="radio"
                  name="autoApproveMode"
                  checked={autoMode === mode}
                  onChange={() => setAutoMode(mode)}
                  className="accent-accent"
                />
                <span>{label}</span>
              </label>
            ))}
          </div>

          {autoMode === "users" && (
            <div className="mt-1 flex flex-wrap gap-2">
              {nonAdminUsers.length === 0 ? (
                <span className="text-[11.5px] text-ink-3">No non-admin users yet (admins always auto-approve).</span>
              ) : (
                nonAdminUsers.map((u) => (
                  <label
                    key={u.id}
                    className="inline-flex items-center gap-1.5 rounded-md border border-line bg-panel px-2.5 py-1 text-xs text-ink cursor-pointer"
                  >
                    <input
                      type="checkbox"
                      checked={autoUsers.includes(u.id)}
                      onChange={() => toggleAutoUser(u.id)}
                      className="accent-accent"
                    />
                    <span>{u.username}</span>
                  </label>
                ))
              )}
            </div>
          )}
        </div>

        <div className="flex justify-end pt-2 border-t border-line">
          <Button size="sm" variant="primary" disabled={!cfg} loading={saving} onClick={() => void save()}>
            <Save className="h-3.5 w-3.5" />
            Save settings
          </Button>
        </div>
      </div>

      {bridge && <div className="rounded-lg border border-line bg-surface p-4 flex flex-col gap-2.5 text-xs">
        <div className="font-semibold text-ink">Bridge API Endpoints</div>
        <p className="text-ink-3">
          Authenticate external service requests with <code className="font-mono text-ink-2">Authorization: Bearer &lt;token&gt;</code> or{" "}
          <code className="font-mono text-ink-2">X-Api-Key: &lt;token&gt;</code>.
        </p>
        <div className="divide-y divide-line rounded-md border border-line bg-panel font-mono text-[11.5px]">
          <div className="px-3 py-2 flex flex-col gap-0.5">
            <div className="text-ink">
              <span className="text-ok font-semibold mr-2">GET</span>/api/acquisition/wanted
            </div>
            <div className="font-sans text-ink-3">
              Returns approved/active requests + enabled monitored shows with their existing <code className="font-mono">haveEpisodes</code>.
            </div>
          </div>
          <div className="px-3 py-2 flex flex-col gap-0.5">
            <div className="text-ink">
              <span className="text-accent font-semibold mr-2">POST</span>/api/acquisition/status
            </div>
            <div className="font-sans text-ink-3">
              Push progress: <code className="font-mono">{`{ requestId, status, progress, message, externalId }`}</code> (searching, downloading, copying, importing, available, failed).
            </div>
          </div>
          <div className="px-3 py-2 flex flex-col gap-0.5">
            <div className="text-ink">
              <span className="text-accent font-semibold mr-2">POST</span>/api/acquisition/arrived
            </div>
            <div className="font-sans text-ink-3">
              Notify popcornd when copied into Inbox: <code className="font-mono">{`{ path, requestId, kind, tmdbId, libraryId, autoImport }`}</code>.
            </div>
          </div>
        </div>
      </div>}
    </div>
  );
}
