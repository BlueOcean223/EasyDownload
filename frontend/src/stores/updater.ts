import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type {
  UpdateDownloadProgress,
  UpdateInfo,
  UpdateInstallMode,
  UpdateState,
  UpdateStatus,
} from '@/types'
import { useAppStore } from '@/stores/app'
import {
  ApplyUpdate,
  CancelUpdateDownload,
  CheckForUpdates,
  DownloadUpdate,
  GetUpdateState,
  OpenDownloadedUpdate,
} from '../../wailsjs/go/main/App'
import { BrowserOpenURL, EventsOn } from '../../wailsjs/runtime/runtime'

type WailsUpdateState = Awaited<ReturnType<typeof GetUpdateState>>
type WailsUpdateInfo = NonNullable<WailsUpdateState['update']>
type WailsUpdateProgress = NonNullable<WailsUpdateState['progress']>

const DEFAULT_RELEASES_URL = 'https://github.com/BlueOcean223/EasyDownload/releases'

const updateStatuses = [
  'idle',
  'checking',
  'up_to_date',
  'available',
  'downloading',
  'verifying',
  'ready',
  'applying',
  'error',
] satisfies UpdateStatus[]

const installModes = [
  'windows_nsis',
  'windows_portable',
  'macos_bundle',
  'manual',
] satisfies UpdateInstallMode[]

function normalizeStringMember<T extends string>(
  value: string,
  allowed: readonly T[],
  fallback: T
): T {
  const matched = allowed.find((item) => item === value)
  return matched ?? fallback
}

function normalizeUpdateInfo(raw: WailsUpdateInfo | undefined): UpdateInfo | undefined {
  if (!raw) return undefined
  return {
    version: raw.version,
    tag: raw.tag,
    currentVersion: raw.currentVersion,
    publishedAt: raw.publishedAt,
    releaseUrl: raw.releaseUrl,
    releaseNotes: raw.releaseNotes,
    assetName: raw.assetName,
    assetSize: raw.assetSize,
    canAutoInstall: Boolean(raw.canAutoInstall),
    installMode: normalizeStringMember(raw.installMode, installModes, 'manual'),
    signatureVerified: Boolean(raw.signatureVerified),
    manualReason: raw.manualReason,
  }
}

function normalizeProgress(raw: WailsUpdateProgress | undefined): UpdateDownloadProgress | undefined {
  if (!raw) return undefined
  return {
    bytesLoaded: raw.bytesLoaded,
    bytesTotal: raw.bytesTotal,
    percent: raw.percent,
    speed: raw.speed,
  }
}

function normalizeState(raw: WailsUpdateState): UpdateState {
  return {
    status: normalizeStringMember(raw.status, updateStatuses, 'idle'),
    currentVersion: raw.currentVersion,
    update: normalizeUpdateInfo(raw.update),
    progress: normalizeProgress(raw.progress),
    downloadedPath: raw.downloadedPath,
    error: raw.error,
    checkedAt: raw.checkedAt,
    revision: raw.revision,
  }
}

export const useUpdaterStore = defineStore('updater', () => {
  const appStore = useAppStore()

  const state = ref<UpdateState>({
    status: 'idle',
    currentVersion: '',
    revision: 0,
  })
  const showModal = ref(false)

  let initialized = false
  let unsubscribeEvent: (() => void) | null = null

  const isChecking = computed(() => state.value.status === 'checking')
  const isDownloading = computed(
    () => state.value.status === 'downloading' || state.value.status === 'verifying'
  )
  const isReady = computed(() => state.value.status === 'ready')
  const isApplying = computed(() => state.value.status === 'applying')
  const hasUpdate = computed(() => Boolean(state.value.update))

  const isIgnored = computed(() => {
    const version = state.value.update?.version
    if (!version) return false
    return appStore.ignoredUpdateVersion === version
  })

  const showHeaderIndicator = computed(() => {
    if (!state.value.update) return false
    if (
      state.value.status === 'downloading' ||
      state.value.status === 'verifying' ||
      state.value.status === 'ready' ||
      state.value.status === 'applying'
    ) {
      return true
    }
    return state.value.status === 'available' && !isIgnored.value
  })

  function applyState(raw: WailsUpdateState | null | undefined) {
    if (!raw || typeof raw !== 'object') return
    const normalized = normalizeState(raw)
    if (normalized.revision < state.value.revision) {
      return
    }
    state.value = normalized
  }

  async function init() {
    if (initialized) return
    initialized = true
    try {
      unsubscribeEvent = EventsOn('update:state', (payload: WailsUpdateState) => {
        applyState(payload)
      })
    } catch {
      // Ignore outside Wails desktop runtime
    }
    try {
      applyState(await GetUpdateState())
    } catch {
      // Ignore outside Wails desktop runtime
    }
  }

  function dispose() {
    if (unsubscribeEvent) {
      try {
        unsubscribeEvent()
      } catch {
        // Ignore teardown errors
      }
      unsubscribeEvent = null
    }
    initialized = false
  }

  async function checkForUpdates(): Promise<UpdateState> {
    const result = await CheckForUpdates()
    applyState(result)
    return state.value
  }

  async function downloadUpdate(): Promise<UpdateState> {
    const result = await DownloadUpdate()
    applyState(result)
    return state.value
  }

  async function cancelDownload(): Promise<UpdateState> {
    const result = await CancelUpdateDownload()
    applyState(result)
    return state.value
  }

  async function applyUpdate(): Promise<void> {
    await ApplyUpdate()
  }

  async function openDownloadedUpdate(): Promise<void> {
    await OpenDownloadedUpdate()
  }

  async function ignoreCurrentUpdate(): Promise<void> {
    const version = state.value.update?.version
    if (!version) return
    await appStore.setIgnoredUpdateVersion(version)
    showModal.value = false
  }

  function openReleasePage() {
    const target = state.value.update?.releaseUrl || DEFAULT_RELEASES_URL
    try {
      BrowserOpenURL(target)
    } catch {
      if (typeof window !== 'undefined') {
        window.open(target, '_blank', 'noopener,noreferrer')
      }
    }
  }

  return {
    state,
    showModal,
    isChecking,
    isDownloading,
    isReady,
    isApplying,
    hasUpdate,
    isIgnored,
    showHeaderIndicator,
    init,
    dispose,
    checkForUpdates,
    downloadUpdate,
    cancelDownload,
    applyUpdate,
    openDownloadedUpdate,
    ignoreCurrentUpdate,
    openReleasePage,
  }
})
