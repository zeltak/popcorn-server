export interface User {
  id: number;
  username: string;
  displayName?: string;
  isAdmin: boolean;
  disabled?: boolean;
  avatar?: string;
  restrictLibraries?: boolean;
  allowedLibraries?: string[];
}

export interface StudioLib {
  id: string;
  name: string;
  type: string;
  path: string;
}

export interface StudioTitle {
  id: string;
  kind: "movie" | "tv";
  libraryId: string;
  itemId: number;
  title: string;
  sortTitle?: string;
  originalTitle?: string;
  year?: number;
  rating?: number;
  officialRating?: string;
  genres?: string[];
  tmdbId?: number;
  imdbId?: string;
  tvdbId?: number;
  width?: number;
  height?: number;
  videoCodec?: string;
  audioCodec?: string;
  container?: string;
  sizeBytes: number;
  episodeCount?: number;
  seasonCount?: number;
  dir: string;
  relDir: string;
  flat?: boolean;
  hasNfo: boolean;
  hasPoster: boolean;
  hasFanart: boolean;
  hasLogo: boolean;
  hasTheme: boolean;
  hasTrailer?: boolean;
  missingActors?: number;
  missingSeasons?: number;
  missingStills?: number;
  missing?: MissingCounts;
  unavailable?: MissingCounts;
  unmatched?: boolean;
  posterV?: number;
  backdropV?: number;
  mtime?: number;
}

export interface StudioCatalog {
  titles: StudioTitle[];
  libraries: StudioLib[];
  tmdb: boolean;
  fanart: boolean;
  audited: boolean;
  probing?: boolean;
}

export interface StudioRating {
  name: string;
  value: number;
  votes: number;
  max?: number;
  default?: boolean;
}

export interface StudioActor {
  name: string;
  role?: string;
  thumb?: string;
  order?: number;
  hasLocal: boolean;
}

export interface StudioNFO {
  title: string;
  originalTitle: string;
  sortTitle: string;
  year: number;
  premiered: string;
  runtime: number;
  tagline: string;
  plot: string;
  officialRating: string;
  set: string;
  status?: string;
  tmdbId: string;
  imdbId: string;
  tvdbId?: string;
  genres: string[];
  studios: string[];
  countries: string[];
  directors: string[];
  writers: string[];
  ratings?: StudioRating[];
  actors?: StudioActor[];
}

export interface StudioAssetStatus {
  present: boolean;
  file?: string;
  size?: number;
  mtime?: number;
}

export interface StudioFile {
  name: string;
  relPath: string;
  size: number;
  kind: "video" | "nfo" | "image" | "subtitle" | "audio" | "other";
  mtime: number;
}

export interface StudioEpisode {
  exportState?: "pending" | "synced" | "conflict" | "paused";
  exportError?: string;
  id: number;
  season: number;
  episode: number;
  title: string;
  file: string;
  relPath: string;
  hasNfo: boolean;
  hasThumb: boolean;
  width?: number;
  height?: number;
  videoCodec?: string;
  sizeBytes: number;
}

export interface StudioSeason {
  number: number;
  folder: string;
  hasPoster: boolean;
  posterV?: number;
  episodes: StudioEpisode[];
}

export interface MissingCounts {
  nfo?: number;
  poster?: number;
  fanart?: number;
  logo?: number;
  theme?: number;
  trailer?: number;
  actors?: number;
  seasons?: number;
  stills?: number;
}

export interface StudioRescrapeFieldDiff {
  field: string;
  before?: string;
  after?: string;
  action: "add" | "change" | "create";
}

export interface StudioRescrapeEpisodeDiff {
  season: number;
  episode: number;
  file: string;
  newNfo?: boolean;
  changes: StudioRescrapeFieldDiff[];
}

export interface StudioRescrapePreviewResult {
  id: string;
  tmdbId: number;
  matchedTitle: string;
  matchedYear?: number;
  newNfo?: boolean;
  showChanges: StudioRescrapeFieldDiff[];
  episodeChanges?: StudioRescrapeEpisodeDiff[];
  totalChanges: number;
  unchangedFields: number;
  unchangedEpisodes?: number;
}

export interface StudioTitleDetail {
  multiEpisode?: boolean;
  revision?: number;
  exportState?: "pending" | "synced" | "conflict" | "paused";
  exportError?: string;
  title: StudioTitle;
  nfoPath: string;
  hasNfo: boolean;
  nfo: StudioNFO;
  assets: Record<string, StudioAssetStatus>;
  files: StudioFile[];
  seasons?: StudioSeason[];
  missing: MissingCounts;
  unavailable: MissingCounts;
}

export interface StudioArtworkCandidate {
  id: string;
  source: "tmdb" | "fanart";
  previewUrl: string;
  fullUrl: string;
  width?: number;
  height?: number;
  language: string;
  vote?: number;
  votes?: number;
}

export interface StudioArtworkResponse {
  kind: string;
  season?: number;
  current: StudioAssetStatus;
  candidates: StudioArtworkCandidate[];
  tmdbId?: number;
  warning?: string;
}

export interface Candidate {
  kind: "movie" | "tv";
  id: number;
  title: string;
  originalTitle?: string;
  year?: number;
  poster?: string;
  overview?: string;
  score?: number;
}

export interface Match extends Candidate {
  confident: boolean;
  chosen?: boolean;
}

export interface InboxSummary {
  id: string;
  entry: string;
  kind: string;
  reason?: string;
  title: string;
  year?: number;
  seasons?: number[];
  episodeLabel?: string;
  quality?: string;
  fileCount: number;
  archived?: boolean;
  manual?: boolean;
  incoming?: boolean;
  problems?: string[];
  size: number;
  modTime: number;
  match?: Match;
  status: string;
  statusText?: string;
}

export interface JobView {
  id: number;
  releaseId: string;
  title: string;
  status: string;
  stage?: string;
  done?: number;
  total?: number;
  target?: string;
  warnings?: string[];
  error?: string;
  createdAt?: string;
  finishedAt?: string;
}

export interface InboxState {
  incoming?: string;
  defaultIncoming?: string;
  incomingCustom?: boolean;
  folders: string[];
  libraries?: StudioLib[];
  tmdb: boolean;
  scanning: boolean;
  matching: boolean;
  matchDone: number;
  matchTotal: number;
  scannedAt?: string;
  error?: string;
  counts: Record<string, number>;
  releases: InboxSummary[];
  jobs: JobView[];
  upkeepCount?: number;
}

export interface PlannedFile {
  source: string;
  archive?: string;
  size?: number;
  season: number;
  episode: number;
  episodeEnd?: number;
  numbered: boolean;
  excluded?: boolean;
  target?: string;
  state: "new" | "exists" | "excluded" | "unresolved";
  note?: string;
}

export interface ReleasePlan {
  kind: string;
  libraryId?: string;
  root?: string;
  folder?: string;
  existsAs?: string;
  maybeAs?: string;
  files: PlannedFile[];
  new: number;
  existing: number;
  unresolved: number;
  ready: boolean;
  blockers?: string[];
}

export interface ReleaseDetail extends InboxSummary {
  folder: string;
  candidates?: Candidate[];
  choice?: {
    kind?: string;
    tmdbId?: number;
    libraryId?: string;
    skip?: boolean;
    files?: Record<string, { season?: number; episode?: number; episodeEnd?: number; excluded?: boolean; auto?: string }>;
  };
  plan: ReleasePlan;
  matchError?: string;
}

export interface BrowseEntry {
  name: string;
  path: string;
  dir: boolean;
  size?: number;
  video?: boolean;
}

export interface BrowseResponse {
  path: string;
  parent?: string;
  entries: BrowseEntry[];
  roots: string[];
}

export interface ReleaseInfo {
  size: number;
  files: number;
  archived?: boolean;
  sample?: string;
  note?: string;
  details?: {
    resolution?: string;
    codec?: string;
    hdr?: string;
    seconds?: number;
    bitrate?: number;
    audio?: Array<{ language?: string; codec?: string; channels?: string }>;
    subtitles?: Array<{ language?: string; forced?: boolean }>;
  };
}

export interface TitlePreviewData {
  id: number;
  kind: string;
  title: string;
  originalTitle?: string;
  year?: number;
  runtime?: number;
  rating?: number;
  genres?: string[];
  tagline?: string;
  overview?: string;
  directors?: string[];
  cast?: Array<{ name: string; character?: string; profile?: string }>;
}

export interface ScanStatus {
  libraryId: string;
  startedAt?: string;
  finishedAt?: string;
  status: string; // "running" | "finished" | "failed"
  message?: string;
  filesSeen: number;
  mediaFound: number;
  itemsImported: number;
  filesSkipped: number;
  errors: number;
}

export interface UpkeepTitle {
  id: string;
  kind: "movie" | "tv";
  title: string;
  year?: number;
  unmatched?: boolean;
  missing: MissingCounts;
  unavailable: MissingCounts;
}

export interface UpkeepTask {
  id: number;
  kind: "extras" | "ratings" | "rescrape" | "season-scan";
  subject?: string;
  dry?: boolean;
  running: boolean;
  stage?: string;
  current?: string;
  done: number;
  total: number;
  added: number;
  changed: number;
  unchanged: number;
  unavailable: number;
  failed: number;
  cancelled?: boolean;
  error?: string;
  finishedAt?: string;
  issues?: Array<{ title: string; message: string }>;
}

export interface UpkeepState {
  audit: {
    auditing: boolean;
    stage?: string;
    done?: number;
    total?: number;
    current?: string;
    at?: string;
    error?: string;
    titles: number;
    totals: MissingCounts;
    unavailable: MissingCounts;
    list: UpkeepTitle[];
  };
  task?: UpkeepTask;
  history?: UpkeepTask[];
}

export interface StudioHygieneItem {
  id?: string;
  kind: "duplicate" | "unmatched" | "invalid" | "incomplete" | "inconsistent" | "missing" | "dead_thumbs" | "missing_tmdb" | "scene_nfo" | "artwork_clutter" | "legacy_actors";
  title: string;
  path: string;
  relPath: string;
  detail: string;
  count?: number;
  bytes?: number;
}

export interface StudioHygieneReport {
  fingerprint?: string;
  pending: number;
  scannedNfos: number;
  deadThumbNfos: number;
  deadThumbCount: number;
  missingTmdbNfos: number;
  sceneNfoCount: number;
  clutterCount: number;
  clutterBytes: number;
  legacyActorDirs: number;
  legacyActorFiles: number;
  legacyActorBytes: number;
  actorsDir?: string;
  items: StudioHygieneItem[];
  scannedAt: string;
}

export interface StudioHygieneResult {
  backupPath?: string;
  filesModified: number;
  thumbsReplaced: number;
  thumbsStripped: number;
  tmdbIdsAdded: number;
  sceneNfosRemoved: number;
  clutterRemoved: number;
  actorsConsolidated: number;
  actorDirsRemoved: number;
  bytesReclaimed: number;
  errors?: string[];
}

export interface StudioRenameTemplates {
  movieFolder: string;
  movieFile: string;
  showFolder: string;
  seasonFolder: string;
  episodeFile: string;
  ascii: boolean;
}

export interface StudioRenameOp {
  titleId: string;
  title: string;
  kind: "movie" | "tv";
  opType: "dir" | "file";
  libraryId: string;
  oldPath: string;
  newPath: string;
  oldRel: string;
  newRel: string;
  companions?: number;
  conflict?: string;
}

export interface StudioRenamePreviewResult {
  templates: StudioRenameTemplates;
  ops: StudioRenameOp[];
  total: number;
  conflicts: number;
  unchanged: number;
}

export interface StudioRenameApplyResult {
  renamed: number;
  skipped: number;
  errors?: string[];
  idMap?: Record<string, string>;
}

export interface AdminSettings {
  configPath: string;
  listen: string;
  databasePath: string;
  actorsDir: string;
  effectiveActorsDir: string;
  nfoLanguage: string;
  nfoFallbackLanguage: string;
  logLevel: string;
  transcode: {
    ffmpegPath: string;
    ffprobePath: string;
    ytDlpPath: string;
    ytDlpCookiesPath: string;
    downloadTrailers: boolean;
    downloadThemes: boolean;
    hwAccel: string;
    hwDevice: string;
  };
  scanner: {
    scanOnStart: boolean;
    autoScan: boolean;
    fillNewTitles: boolean;
    autoScanInterval: string;
    scanTimeout: string;
    reconcileInterval: string;
  };
  integrations: {
    tmdbApiKeySet: boolean;
    tmdbApiKeyPreview?: string;
    tmdbReadAccessTokenSet: boolean;
    tmdbReadAccessTokenPreview?: string;
    fanartApiKeySet: boolean;
    fanartApiKeyPreview?: string;
    omdbApiKeySet: boolean;
    omdbApiKeyPreview?: string;
    tvdbApiKeySet: boolean;
    tvdbApiKeyPreview?: string;
    traktClientId: string;
    traktClientSecretSet: boolean;
    traktClientSecretPreview?: string;
    traktApiUrl: string;
  };
  lockedByEnv: Record<string, boolean>;
}

export interface AdminLibrary extends StudioLib {
  pauseNfoExports?: boolean;
  itemCount: number;
  exists: boolean;
}

export interface AdminLibrariesResponse {
  libraries: AdminLibrary[];
  lockedByEnv: boolean;
}

export interface AppBuildInfo {
  app: string;
  available: boolean;
  configured: boolean;
  versionCode?: number;
  versionName?: string;
  notes?: string;
  sizeBytes?: number;
  source?: string;
  error?: string;
}

export interface AppBuildsResponse {
  tv: AppBuildInfo;
  companion: AppBuildInfo;
}

export type MediaRequestStatus =
  | "pending"
  | "upcoming"
  | "approved"
  | "searching"
  | "downloading"
  | "copying"
  | "importing"
  | "available"
  | "declined"
  | "failed";

export interface MediaRequest {
  id: number;
  userId: number;
  username?: string;
  kind: "movie" | "tv";
  tmdbId: number;
  imdbId?: string;
  tvdbId?: number;
  title: string;
  year?: number;
  releaseDate?: string;
  posterUrl?: string;
  overview?: string;
  seasons?: number[];
  episode?: number;
  status: MediaRequestStatus;
  progress?: number;
  statusMessage?: string;
  externalId?: string;
  note?: string;
  approvedBy?: number;
  approvedAt?: string;
  createdAt: string;
  updatedAt: string;
}

export interface MonitoredShow {
  tmdbId: number;
  imdbId?: string;
  tvdbId?: number;
  title: string;
  year?: number;
  libraryId?: string;
  enabled: boolean;
  haveEpisodes?: Record<string, number[]>;
  createdAt?: string;
  updatedAt?: string;
}

export interface RequestSearchHit {
  kind: "movie" | "tv";
  tmdbId: number;
  title: string;
  originalTitle?: string;
  year?: number;
  releaseDate?: string;
  posterUrl?: string;
  overview?: string;
  rating?: number;
  inLibrary: boolean;
  libraryItemId?: number;
  librarySeasons?: number[];
  requestStatus?: MediaRequestStatus;
  requestId?: number;
}

export interface TraktLiveEntry {
  kind: "movie" | "show" | "episode";
  title: string;
  year?: number;
  showTitle?: string;
  season?: number;
  episode?: number;
  imdbId?: string;
  tmdbId?: number;
  showTmdbId?: number;
  tvdbId?: number;
  airedAt?: string;
  inLibrary: boolean;
  posterUrl?: string;
  overview?: string;
  rating?: number;
  imdbRating?: number;
  rottenTomatoes?: number;
  runtime?: number;
  genres?: string;
  releaseDate?: string;
  releaseType?: string;
  reason?: string;
  score?: number;
  requestStatus?: MediaRequestStatus;
  requestId?: number;
}

export interface TraktLiveList {
  entries: TraktLiveEntry[];
  fetchedAt: string;
  source: string;
  stale?: boolean;
}

export interface ClientCalendarResponse {
  traktLinked: boolean;
  days: number;
  episodes: TraktLiveEntry[];
  requests: MediaRequest[];
}

export interface ArrEndpoint {
  url: string;
  apiKey?: string;
  keySet?: boolean;
  qualityProfileId: number;
  rootFolder: string;
}

export interface AcquisitionConfig {
  providers: {
    provider: "disabled" | "fetch" | "arr" | "bridge";
    sonarr: ArrEndpoint;
    radarr: ArrEndpoint;
    syncMonitored: boolean;
  };
  webhookUrl: string;
  apiTokenSet: boolean;
  apiTokenPreview?: string;
  apiToken?: string;
  autoApproveMode: "admin" | "all" | "users";
  autoApproveUsers: number[];
}

export interface StorageJob {
  finishedAt?: string;
  id: string;
  applying: boolean;
  running: boolean;
  progress?: { stage: string; current?: string; done: number; total: number };
  report?: StudioHygieneReport;
  result?: StudioHygieneResult;
  error?: string;
}
