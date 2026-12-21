// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAppStore } from './app'
import { useUpdaterStore } from './updater'

const mocks = vi.hoisted(() => {
  const listeners = new Map<string, Array<(...args: unknown[]) => void>>()
  return {
    listeners,
    app: {
      GetUpdateState: vi.fn(),
      CheckForUpdates: vi.fn(),
      DownloadUpdate: vi.fn(),
      CancelUpdateDownload: vi.fn(),
      ApplyUpdate: vi.fn(),
      OpenDownloadedUpdate: vi.fn(),
      UpdateSettings: vi.fn(),
      GetSettings: vi.fn(),
      GetAppInfo: vi.fn(),
    },
    runtime: {
      EventsOn: vi.fn((eventName: string, callback: (...args: unknown[]) => void) => {
        const list = listeners.get(eventName) ?? []
        list.push(callback)
        listeners.set(eventName, list)
        return vi.fn()
      }),
      BrowserOpenURL: vi.fn(),
    },
  }
})

vi.mock('../../wailsjs/go/main/App', () => mocks.app)
vi.mock('../../wailsjs/runtime/runtime', () => mocks.runtime)

function emit(eventName: string, payload: unknown) {
  for (const listener of mocks.listeners.get(eventName) ?? []) {
    listener(payload)
  }
}

describe('useUpdaterStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mocks.listeners.clear()
    vi.clearAllMocks()
  })

  it('fences out-of-order update:state events by revision', async () => {
    mocks.app.GetUpdateState.mockResolvedValue({
      status: 'available',
      currentVersion: '2.0.1',
      revision: 5,
      update: {
        version: '2.1.0',
        tag: 'v2.1.0',
        currentVersion: '2.0.1',
        canAutoInstall: true,
        installMode: 'macos_bundle',
        signatureVerified: true,
      },
    })

    const updater = useUpdaterStore()
    await updater.init()
    expect(updater.state.revision).toBe(5)
    expect(updater.state.status).toBe('available')

    // Older event must be ignored.
    emit('update:state', {
      status: 'checking',
      currentVersion: '2.0.1',
      revision: 3,
    })
    expect(updater.state.revision).toBe(5)
    expect(updater.state.status).toBe('available')

    // Newer event advances state.
    emit('update:state', {
      status: 'downloading',
      currentVersion: '2.0.1',
      revision: 6,
      update: updater.state.update,
      progress: { bytesLoaded: 500, bytesTotal: 1000, percent: 50, speed: 250 },
    })
    expect(updater.state.revision).toBe(6)
    expect(updater.state.status).toBe('downloading')
    expect(updater.state.progress?.percent).toBe(50)
  })

  it('hides header indicator for ignored version unless actively downloading or ready', async () => {
    const appStore = useAppStore()
    const updater = useUpdaterStore()

    mocks.app.CheckForUpdates.mockResolvedValue({
      status: 'available',
      currentVersion: '2.0.1',
      revision: 2,
      update: {
        version: '2.1.0',
        tag: 'v2.1.0',
        currentVersion: '2.0.1',
        releaseUrl: 'https://github.com/BlueOcean223/EasyDownload/releases/tag/v2.1.0',
        canAutoInstall: true,
        installMode: 'windows_nsis',
        signatureVerified: true,
      },
    })

    await updater.checkForUpdates()
    expect(updater.showHeaderIndicator).toBe(true)

    appStore.ignoredUpdateVersion = '2.1.0'
    expect(updater.isIgnored).toBe(true)
    expect(updater.showHeaderIndicator).toBe(false)

    // Ready state still surfaces indicator even if version was previously ignored.
    mocks.app.DownloadUpdate.mockResolvedValue({
      status: 'ready',
      currentVersion: '2.0.1',
      revision: 4,
      update: updater.state.update,
      downloadedPath: '/tmp/setup.exe',
    })
    await updater.downloadUpdate()
    expect(updater.showHeaderIndicator).toBe(true)
  })

  it('persists ignored version and opens release page via Wails BrowserOpenURL', async () => {
    mocks.app.UpdateSettings.mockResolvedValue({
      settings: {
        proxyPort: 8899,
        proxyMode: 'global',
        apiPort: 18899,
        downloadDir: '/tmp/dl',
        maxConcurrent: 3,
        minimizeToTray: true,
        showNotification: true,
        firstRunComplete: false,
        closeAction: '',
        dontAskOnClose: false,
        theme: 'dark',
        language: 'zh-CN',
        upstreamProxy: '',
        useUpstreamProxy: false,
        proxyDebug: false,
        dontRemindCertWizard: false,
        autoCheckUpdate: true,
        ignoredUpdateVersion: '2.1.0',
      },
      restartRequired: false,
    })

    const updater = useUpdaterStore()
    updater.state = {
      status: 'available',
      currentVersion: '2.0.1',
      revision: 2,
      update: {
        version: '2.1.0',
        tag: 'v2.1.0',
        currentVersion: '2.0.1',
        releaseUrl: 'https://github.com/BlueOcean223/EasyDownload/releases/tag/v2.1.0',
        canAutoInstall: true,
        installMode: 'macos_bundle',
        signatureVerified: true,
      },
    }
    updater.showModal = true

    updater.openReleasePage()
    expect(mocks.runtime.BrowserOpenURL).toHaveBeenCalledWith(
      'https://github.com/BlueOcean223/EasyDownload/releases/tag/v2.1.0'
    )

    await updater.ignoreCurrentUpdate()
    expect(mocks.app.UpdateSettings).toHaveBeenCalledWith({ ignoredUpdateVersion: '2.1.0' })
    expect(updater.showModal).toBe(false)
  })
})
