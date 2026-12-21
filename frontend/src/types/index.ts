export interface DetectedResource {
  id: string
  label: string
  mimeType?: string
  quality?: string
  fileFormat?: string
  width?: number
  height?: number
  durationMs?: number
  sizeBytes?: number
  encrypted?: boolean
  default?: boolean
}

export type DetectionChangeType = 'inserted' | 'updated' | 'removed' | 'cleared'

// Backend-owned detected-media domain model. Identity and merge semantics live
// in internal/detection; the frontend only renders authoritative snapshots.
export interface DetectedVideo {
  id: string
  source: string
  platform: string
  title: string
  author?: string
  pageUrl?: string
  coverUrl?: string
  candidates: DetectedResource[]
  detectedAt: string
  lastSeenAt: string
  authorAvatar?: string
  durationMs?: number
  width?: number
  height?: number
  isCurrent?: boolean
}

export interface DetectionSnapshot {
  revision: number
  videos: DetectedVideo[]
}

export interface DetectionChange {
  type: DetectionChangeType
  changedId?: string
  snapshot: DetectionSnapshot
}

// Download task status
export type DownloadStatus = 'pending' | 'running' | 'paused' | 'completed' | 'failed' | 'canceled'

export interface OutputPolicy {
  directory: string
  plannedFilename: string
  plannedFinalPath: string
  conflictStrategy: 'auto_rename'
}

export interface TaskProgressSummary {
  percent: number
  bytesLoaded?: number
  bytesTotal?: number
  currentStage?: string
  stageLabel?: string
  itemsDone?: number
  itemsTotal?: number
}

export interface TaskArtifact {
  id?: string
  kind: 'final' | 'temporary'
  path: string
  fileName?: string
  mediaType?: string
  size?: number
  primary?: boolean
  createdAt?: number
  cleanupFailed?: boolean
}

export interface TaskError {
  code: string
  category: 'transport' | 'platform' | 'output' | 'canceled' | 'unexpected'
  message: string
  retryable: boolean
  userAction?: string
  cause?: string
  metadata?: Record<string, string>
}

// Secret-free task projection returned by the backend. Platform execution
// inputs (URLs, headers, credentials, decode keys and checkpoints) never cross
// the Wails boundary.
export interface DownloadTask {
  id: string
  instance: number
  generation: number
  revision: number
  platformId?: string
  title: string
  cover: string
  displaySource?: string
  outputPolicy: OutputPolicy
  progressSummary: TaskProgressSummary
  artifacts?: TaskArtifact[]
  speed: number
  status: DownloadStatus
  error: string
  lastError?: string
  lastErrorDetail?: TaskError
  createdAt: number
  completedAt: number
  executionState?: 'running' | 'publishing' | 'stopping' | 'finished' | string
}

export type DownloadStopReason = 'pause' | 'cancel' | 'shutdown' | 'failure' | 'task_removal'

export interface DownloadStopReceipt {
  accepted: boolean
  operationId: string
  taskId: string
  requestedReason: DownloadStopReason
  effectiveReason: DownloadStopReason
  executionState: string
  revision: number
  taskInstance: number
  taskGeneration: number
  taskRevision: number
  error?: TaskError
}

export interface DownloadLifecycleEvent {
  operationId: string
  taskId: string
  phase: 'stopping' | 'completed' | 'failed'
  effectiveReason: DownloadStopReason
  resultStatus?: DownloadStatus
  removed?: boolean
  error?: TaskError
  revision: number
  taskInstance: number
  taskGeneration: number
  taskRevision: number
  task?: DownloadTask
  occurredAt: number
}

export interface LegacyDownloadNotice {
  code: string
  legacyPath: string
  v2Path: string
  imported: boolean
  preserved: boolean
  rollbackAvailable: boolean
  message: string
}

// Bilibili video stream
export interface BilibiliStream {
  quality: number
  qualityName: string
  format: string
  size: number
  videoUrl: string
  audioUrl: string
  drmKey?: string
  drmTechType?: number
  kid?: string
  biliDrmUri?: string
}

// Bilibili QR code for login
export interface BilibiliQRCode {
  url: string
  qrcodeKey: string
}

// Bilibili login status
export interface BilibiliLoginStatus {
  code: number    // 0=success, 86038=expired, 86090=scanned waiting, 86101=not scanned
  message: string
}

// Bilibili user info
export interface BilibiliUserInfo {
  isLogin: boolean
  uid: number
  username: string
  face: string      // Avatar URL
  isVip: boolean    // Is active 大会员 (type > 0 AND status == 1)
  vipType: number   // 0=无, 1=月度, 2=年度
  vipStatus: number // 0=无效/过期, 1=有效
}

// Bilibili video part (分P / 剧集 / 合集项 / 课时 / 工坊文件)
export type BilibiliContentType =
  | 'video'
  | 'bangumi'
  | 'collection'
  | 'series'
  | 'medialist'
  | 'cheese'
  | 'gongfang'

export interface BilibiliPart {
  cid: number
  page: number
  partName: string
  duration: number
  streams?: BilibiliStream[]  // Stream info for this part (optional, loaded on demand)
  bv?: string
  aid?: number
  epId?: number
  badge?: string
  badgeType?: number
  sectionType?: number
  cover?: string
  fileId?: string
  fileExt?: string
}

// Bilibili video info
export interface BilibiliVideo {
  bv: string
  av: string
  title: string
  cover: string
  author: string
  duration: number
  desc: string
  parts: BilibiliPart[]
  streams: BilibiliStream[]
  seasonId?: number
  mediaId?: number
  epId?: number
  badge?: string
  seasonType?: number
  isBangumi?: boolean
  totalEps?: number
  currentPartIndex?: number
  contentType?: BilibiliContentType | string
  orderId?: string
}

// Runtime metadata. User settings are intentionally not duplicated here.
export interface AppRuntimeInfo {
  version: string
  apiPort: number
  apiToken?: string
  ffmpegPath?: string
  douyinCliPath?: string
  certPath?: string
  certInstalled: boolean
  ffmpegAvailable: boolean
  douyinCliAvailable: boolean
}

export type ProxyMode = 'global' | 'pac' | 'manual'

export type CertTrustDomain = 'user' | 'admin' | 'system' | ''

export interface CertStatus {
  installed: boolean
  hasOrphan: boolean
  trustDomain: CertTrustDomain
  certPath: string
}

export interface ProxyDiagnostics {
  running: boolean
  proxyMode: ProxyMode
  proxyPort: number
  effectiveUpstream: string
  autoChainedUpstream: string
  connectTotal: number
  mitmDomainsSeen: number
  tlsHandshakeErrors: number
  htmlRewritten: number
  jsInjected: number
  pingsReceived: number
  lastPingAt: string
  liveSkippedCount: number
}

export interface YuanbaoAccountStatus {
  loggedIn: boolean
  hasCookie: boolean
  maskedUserId?: string
  chromeAvailable: boolean
  chromePath: string
}

export type YuanbaoQRStatus = 'loading' | 'ready' | 'scanned' | 'confirmed' | 'expired' | 'error'

export type YuanbaoQRStage =
  | 'launching'
  | 'loading_page'
  | 'fetching_qr'
  | 'ready'
  | 'scanned'
  | 'syncing'
  | 'confirmed'
  | 'expired'
  | 'error'

export interface YuanbaoQRSession {
  sessionId: string
  status: YuanbaoQRStatus | string
  stage?: YuanbaoQRStage | string
  qrDataUrl?: string
  expiresAt?: number
  message?: string
}

export interface WechatShareVideoOption {
  id: string
  label: string
  codec: string
  url: string
  width: number
  height: number
  durationMs: number
  sizeBytes: number
}

export interface WechatShareImage {
  index: number
  url: string
  width: number
  height: number
}

export interface WechatShareBGM {
  title: string
  author: string
  url: string
}

export interface WechatShareInfo {
  shortId: string
  exportId: string
  title: string
  author: string
  authorAvatar: string
  coverUrl: string
  location?: string
  publishTime: number
  likeCount: number
  likeCountFmt?: string
  commentCount: number
  commentCountFmt?: string
  favCount: number
  favCountFmt?: string
  forwardCount: number
  forwardCountFmt?: string
  mediaType: number
  requiresLogin: boolean
  authExpired: boolean
  videos: WechatShareVideoOption[]
  images: WechatShareImage[]
  bgm?: WechatShareBGM
}

export interface WechatShareDownloadRequest {
  shortId: string
  mediaKind: 'video' | 'images' | 'audio'
  videoOptionId?: string
  imageIndices?: number[]
}

export interface SettingsSnapshot {
  proxyPort: number
  proxyMode: ProxyMode
  apiPort: number
  downloadDir: string
  maxConcurrent: number
  minimizeToTray: boolean
  showNotification: boolean
  firstRunComplete: boolean
  closeAction: '' | 'exit' | 'minimize'
  dontAskOnClose: boolean
  theme: 'dark' | 'light'
  language: 'zh-CN' | 'en-US'
  upstreamProxy: string
  useUpstreamProxy: boolean
  proxyDebug: boolean
  dontRemindCertWizard: boolean
  autoCheckUpdate: boolean
  ignoredUpdateVersion: string
}

export interface SettingsPatch {
  proxyPort?: number
  proxyMode?: ProxyMode
  apiPort?: number
  downloadDir?: string
  maxConcurrent?: number
  minimizeToTray?: boolean
  showNotification?: boolean
  firstRunComplete?: boolean
  closeAction?: '' | 'exit' | 'minimize'
  dontAskOnClose?: boolean
  theme?: 'dark' | 'light'
  language?: 'zh-CN' | 'en-US'
  upstreamProxy?: string
  useUpstreamProxy?: boolean
  proxyDebug?: boolean
  dontRemindCertWizard?: boolean
  autoCheckUpdate?: boolean
  ignoredUpdateVersion?: string
}

export interface SettingsWarning {
  code: string
  effect?: string
  message: string
}

export interface RestartRequirement {
  scope: 'app' | 'proxy'
  fields: string[]
  reason: string
}

export interface SettingsUpdateResult {
  settings: SettingsSnapshot
  warnings?: SettingsWarning[]
  restartRequired: boolean
  restartRequirements?: RestartRequirement[]
}

export interface SettingsDiagnostic {
  code: 'settings.inconsistent' | string
  message: string
  rollbackErrors?: string[]
}

// App status
export interface AppStatus {
  proxyRunning: boolean
  certInstalled: boolean
  ffmpegAvailable: boolean
}

export type UpdateStatus =
  | 'idle'
  | 'checking'
  | 'up_to_date'
  | 'available'
  | 'downloading'
  | 'verifying'
  | 'ready'
  | 'applying'
  | 'error'

export type UpdateInstallMode =
  | 'windows_nsis'
  | 'windows_portable'
  | 'macos_bundle'
  | 'manual'

export interface UpdateInfo {
  version: string
  tag: string
  currentVersion: string
  publishedAt?: string
  releaseUrl?: string
  releaseNotes?: string
  assetName?: string
  assetSize?: number
  canAutoInstall: boolean
  installMode: UpdateInstallMode
  signatureVerified: boolean
  manualReason?: string
}

export interface UpdateDownloadProgress {
  bytesLoaded: number
  bytesTotal: number
  percent: number
  speed: number
}

export interface UpdateState {
  status: UpdateStatus
  currentVersion: string
  update?: UpdateInfo
  progress?: UpdateDownloadProgress
  downloadedPath?: string
  error?: string
  checkedAt?: string
  revision: number
}

// Douyin stream (field names match Go exported struct)
export interface DouyinStream {
  QualityKey: string
  QualityName: string
  Width: number
  Height: number
  Bitrate: number
  URL: string
  Size: number // File size in bytes (estimated via HEAD request)
}

// DisplayImage is a common interface for image display components.
// Used by ImageSelector, ImagePreviewModal, and LazyImageGrid.
export interface DisplayImage {
  URL: string
  Width: number
  Height: number
}

// Douyin image (field names match Go exported struct)
// For mixed content (aweme_type 68), items can be images or videos.
// If VideoURL is non-empty, the item is a video.
export interface DouyinImage extends DisplayImage {
  VideoURL?: string // Non-empty for video items in mixed content albums
}

// Douyin item (video or album) (field names match Go exported struct)
export interface DouyinItem {
  Type: string // 'video' | 'album'
  ID: string
  Title: string
  Cover: string
  Author: string
  AuthorID: string
  Duration: number
  Streams: DouyinStream[]
  Images: DouyinImage[]
}

export interface DouyinCLIStatus {
  cliAvailable: boolean
  cliPath?: string
  loggedIn: boolean
  commentsReady: boolean
  credentialStatus?: string
  expiresAt?: string
  openId?: string
  nickname?: string
  avatar?: string
  uniqueId?: string
  missingScopes?: string[]
}

export interface DouyinQRLoginSession {
  status: string
  loggedIn: boolean
  verificationUrl?: string
  qrImageDataUrl?: string
  expiresAt?: string
  retryAfterSeconds?: number
}

export interface DouyinLoginPollResult {
  status: string
  loggedIn: boolean
  expiresAt?: string
  message: string
}

export type DouyinCommentScanMode = 'top' | 'smart' | 'all'

export interface DouyinCommentScanOptions {
  mode: DouyinCommentScanMode
  authorOnly: boolean
  maxPages?: number
  maxReplyThreads?: number
}

export interface DouyinCommentImage extends DisplayImage {
  commentId: string
  parentCommentId?: string
  isReply: boolean
  isAuthor: boolean
  author: string
  text?: string
  diggCount: number
  createTime?: number
  uri?: string
  thumbUrl: string
  fallbackUrls?: string[]
}

export interface DouyinCommentScanProgress {
  scanId: string
  stage: 'top_comments' | 'replies' | 'done' | string
  topScanned: number
  totalHint: number
  repliesDone: number
  repliesTotal: number
  imagesFound: number
}

export interface DouyinCommentScanResult {
  scanId: string
  awemeId: string
  title: string
  author?: string
  cover?: string
  totalComments: number
  scannedTop: number
  scannedReplies: number
  images: DouyinCommentImage[]
  warnings?: string[]
}

// XHS stream
export interface XHSStream {
  QualityKey: string
  QualityName: string
  Width: number
  Height: number
  URL: string
  BackupURLs?: string[]
  Size: number
  Format?: string
  FPS?: number
  VideoCodec?: string
  VideoBitrate?: number
  AudioCodec?: string
  AudioBitrate?: number
  StreamDesc?: string
  StreamType?: number
  Weight?: number
  Duration?: number
  DefaultStream?: number
  HDRType?: number
  Rotate?: number
}

export interface XHSTag {
  ID: string
  Name: string
  Type: string
}

export interface XHSInteractInfo {
  LikedCount: string
  CollectedCount: string
  CommentCount: string
  ShareCount: string
}

// XHS image (extends DisplayImage for shared component compatibility)
export interface XHSImage extends DisplayImage {
  BackupURLs?: string[]
  TraceId?: string
  FileID?: string
  LivePhoto?: boolean
  LivePhotoURL?: string
}

// XHS item (note)
export interface XHSItem {
  Type: string // 'video' | 'image'
  ID: string
  Title: string
  Desc: string
  Cover: string
  Author: string
  AuthorID: string
  AuthorAvatar: string
  Timestamp: number
  IPLocation?: string
  Tags?: XHSTag[]
  InteractInfo?: XHSInteractInfo
  Streams: XHSStream[]
  Images: XHSImage[]
}
