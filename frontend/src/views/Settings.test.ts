// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import SettingsView from './Settings.vue'
import { useAppStore } from '@/stores/app'

const mocks = vi.hoisted(() => ({
  message: {
    info: vi.fn(),
    warning: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
  dialog: {
    warning: vi.fn(),
  },
  app: {
    BilibiliLogout: vi.fn(),
    CanRestartAsAdmin: vi.fn(),
    ClearLogs: vi.fn(),
    GetBilibiliUserInfo: vi.fn(),
    GetCertStatus: vi.fn(),
    GetDouyinCLIStatus: vi.fn(),
    GetLogDir: vi.fn(),
    GetLogSize: vi.fn(),
    GetUpdateState: vi.fn(),
    GetYuanbaoAccountStatus: vi.fn(),
    HasBilibiliSessData: vi.fn(),
    InstallCert: vi.fn(),
    IsAdmin: vi.fn(),
    OpenCertDir: vi.fn(),
    OpenLogDir: vi.fn(),
    RestartAsAdmin: vi.fn(),
    SetBilibiliSessData: vi.fn(),
    UninstallCert: vi.fn(),
    UpdateSettings: vi.fn(),
  },
  runtime: {
    Environment: vi.fn(),
    EventsOn: vi.fn(() => vi.fn()),
    BrowserOpenURL: vi.fn(),
  },
}))

vi.mock('../../wailsjs/go/main/App', () => mocks.app)
vi.mock('../../wailsjs/runtime/runtime', () => mocks.runtime)

vi.mock('naive-ui', async () => {
  const actual = await vi.importActual<typeof import('naive-ui')>('naive-ui')
  return {
    ...actual,
    useMessage: () => mocks.message,
    useDialog: () => mocks.dialog,
  }
})

describe('Settings.vue proxy mode and orphan certificate cleanup', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.runtime.Environment.mockResolvedValue({ platform: 'darwin', arch: 'arm64', buildType: 'dev' })
    mocks.app.GetLogDir.mockResolvedValue('/tmp/logs')
    mocks.app.GetLogSize.mockResolvedValue(1024)
    mocks.app.HasBilibiliSessData.mockResolvedValue(false)
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    mocks.app.OpenCertDir.mockResolvedValue(undefined)
    mocks.app.UninstallCert.mockResolvedValue(undefined)
  })

  it('shows orphan cert warning tag and enables cleanup button when hasOrphan is true', async () => {
    mocks.app.GetCertStatus.mockResolvedValue({
      installed: false,
      hasOrphan: true,
      trustDomain: '',
      certPath: '/tmp/certs/ca.crt',
    })

    setActivePinia(createPinia())
    const store = useAppStore()
    store.certInstalled = false
    store.proxyRunning = false
    store.settings = {
      proxyPort: 8899,
      proxyMode: 'global',
      apiPort: 18899,
      downloadDir: '/tmp/downloads',
      maxConcurrent: 3,
      minimizeToTray: true,
      showNotification: true,
      firstRunComplete: true,
      closeAction: '',
      dontAskOnClose: false,
      theme: 'dark',
      language: 'zh-CN',
      upstreamProxy: '',
      useUpstreamProxy: false,
      proxyDebug: false,
      dontRemindCertWizard: false,
      autoCheckUpdate: true,
      ignoredUpdateVersion: '',
    }

    const wrapper = mount(SettingsView, {
      global: {
        stubs: {
          BilibiliLogin: true,
          DouyinLogin: true,
          YuanbaoLogin: true,
        },
      },
    })
    await flushPromises()

    // Switch to "视频号代理与证书" tab
    const proxyNavBtn = wrapper.findAll('button').find((b) => b.text().includes('视频号代理与证书'))
    expect(proxyNavBtn).toBeDefined()
    await proxyNavBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('检测到未信任残留证书')
    expect(wrapper.text()).toContain('代理接管模式')

    const openCertDirBtn = wrapper.findAll('button').find((b) => b.text().includes('打开证书目录'))
    expect(openCertDirBtn).toBeDefined()
    await openCertDirBtn!.trigger('click')
    expect(mocks.app.OpenCertDir).toHaveBeenCalledTimes(1)

    const cleanupBtn = wrapper.findAll('button').find((b) => b.text().includes('清理残留证书'))
    expect(cleanupBtn).toBeDefined()
    expect(cleanupBtn!.attributes('disabled')).toBeUndefined()

    mocks.app.GetCertStatus.mockResolvedValueOnce({
      installed: false,
      hasOrphan: false,
      trustDomain: '',
      certPath: '/tmp/certs/ca.crt',
    })
    await cleanupBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.UninstallCert).toHaveBeenCalledTimes(1)
    expect(mocks.message.success).toHaveBeenCalledWith('残留证书已清理')
  })

  it('shows trust domain badge when certificate is installed in user keychain', async () => {
    mocks.app.GetCertStatus.mockResolvedValue({
      installed: true,
      hasOrphan: false,
      trustDomain: 'user',
      certPath: '/tmp/certs/ca.crt',
    })

    setActivePinia(createPinia())
    const store = useAppStore()
    store.certInstalled = true
    store.proxyRunning = false

    const wrapper = mount(SettingsView, {
      global: {
        stubs: {
          BilibiliLogin: true,
          DouyinLogin: true,
          YuanbaoLogin: true,
        },
      },
    })
    await flushPromises()

    const proxyNavBtn = wrapper.findAll('button').find((b) => b.text().includes('视频号代理与证书'))
    await proxyNavBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('用户钥匙串')
    expect(wrapper.text()).toContain('卸载证书')
  })
})
