// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import WechatChannelsView from './WechatChannels.vue'
import { useAppStore } from '@/stores/app'

const mocks = vi.hoisted(() => ({
  routerPush: vi.fn(),
  message: {
    info: vi.fn(),
    warning: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
  app: {
    InstallCert: vi.fn(),
    UninstallCert: vi.fn(),
    GetCertStatus: vi.fn(),
    GetCertPath: vi.fn(),
    OpenCertDir: vi.fn(),
    GetProxyDiagnostics: vi.fn(),
    StartProxy: vi.fn(),
    StopProxy: vi.fn(),
    UpdateSettings: vi.fn(),
    ClearDetectedVideos: vi.fn(),
    StartDetectedDownload: vi.fn(),
    IsAdmin: vi.fn(),
    CanRestartAsAdmin: vi.fn(),
    RestartAsAdmin: vi.fn(),
    SelectEncryptedVideoFile: vi.fn(),
    DecryptWechatVideoFile: vi.fn(),
    OpenFile: vi.fn(),
  },
  runtime: {
    EventsOn: vi.fn(() => vi.fn()),
    ClipboardSetText: vi.fn(),
  },
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({
    push: mocks.routerPush,
  }),
}))

vi.mock('../../wailsjs/go/main/App', () => mocks.app)
vi.mock('../../wailsjs/runtime/runtime', () => mocks.runtime)

vi.mock('naive-ui', async () => {
  const actual = await vi.importActual<typeof import('naive-ui')>('naive-ui')
  return {
    ...actual,
    useMessage: () => mocks.message,
  }
})

function mountWechat(
  initial: {
    certInstalled?: boolean
    dontRemindCertWizard?: boolean
    proxyRunning?: boolean
  } = {}
) {
  setActivePinia(createPinia())
  const store = useAppStore()
  store.certInstalled = initial.certInstalled ?? false
  store.dontRemindCertWizard = initial.dontRemindCertWizard ?? false
  store.proxyRunning = initial.proxyRunning ?? false

  const wrapper = mount(WechatChannelsView, {
    attachTo: document.body,
    global: {
      stubs: {
        ProxiedImage: true,
      },
    },
  })
  return { wrapper, store }
}

describe('WechatChannels.vue on-demand MITM onboarding, diagnostics, and offline decryptor', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.app.InstallCert.mockResolvedValue(undefined)
    mocks.app.GetCertStatus.mockResolvedValue({
      installed: true,
      hasOrphan: false,
      trustDomain: 'user',
      certPath: '/tmp/easydownload/certs/ca.crt',
    })
    mocks.app.GetCertPath.mockResolvedValue('/tmp/easydownload/certs/ca.crt')
    mocks.app.OpenCertDir.mockResolvedValue(undefined)
    mocks.app.StartProxy.mockResolvedValue(undefined)
    mocks.app.StopProxy.mockResolvedValue(undefined)
    mocks.app.GetProxyDiagnostics.mockResolvedValue({
      running: true,
      proxyMode: 'global',
      proxyPort: 8899,
      effectiveUpstream: '',
      autoChainedUpstream: '',
      connectTotal: 0,
      mitmDomainsSeen: 0,
      tlsHandshakeErrors: 0,
      htmlRewritten: 0,
      jsInjected: 0,
      pingsReceived: 0,
      lastPingAt: '',
      liveSkippedCount: 0,
    })
    mocks.app.IsAdmin.mockResolvedValue(false)
    mocks.app.CanRestartAsAdmin.mockResolvedValue(false)
    mocks.runtime.ClipboardSetText.mockResolvedValue(true)
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  it('shows inline 2-step MITM onboarding on first visit when cert is not installed', async () => {
    const { wrapper, store } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })

    expect(wrapper.text()).toContain('启用微信视频号 HTTPS 嗅探')
    expect(wrapper.text()).toContain('安装本地 CA 根证书')
    expect(wrapper.text()).toContain('Touch ID')

    const installBtn = wrapper.findAll('button').find((b) => b.text().includes('安装 CA 证书'))
    expect(installBtn).toBeDefined()
    await installBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.InstallCert).toHaveBeenCalledTimes(1)
    expect(store.certInstalled).toBe(true)

    // Step 2 must remain mounted after Step 1 succeeds so user can click "立即启动视频号嗅探".
    expect(wrapper.text()).toContain('立即启动视频号嗅探')
    const startProxyBtn = wrapper.findAll('button').find((b) => b.text().includes('立即启动视频号嗅探'))
    expect(startProxyBtn).toBeDefined()
    expect(startProxyBtn!.attributes('disabled')).toBeUndefined()
    await startProxyBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.StartProxy).toHaveBeenCalledTimes(1)
    expect(store.proxyRunning).toBe(true)
    wrapper.unmount()
  })

  it('offers OpenCertDir and copy manual command buttons when cert install fails on macOS', async () => {
    vi.spyOn(window.navigator, 'platform', 'get').mockReturnValue('MacIntel')
    mocks.app.InstallCert.mockRejectedValueOnce(new Error('user canceled keychain prompt'))
    mocks.app.GetCertStatus.mockResolvedValueOnce({
      installed: false,
      hasOrphan: true,
      trustDomain: '',
      certPath: '/Users/alice/.easydownload/certs/ca.crt',
    })

    const { wrapper } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })
    const installBtn = wrapper.findAll('button').find((b) => b.text().includes('安装 CA 证书'))
    await installBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('user canceled keychain prompt')
    const openDirBtn = wrapper.findAll('button').find((b) => b.text().includes('打开证书目录'))
    const copyCmdBtn = wrapper.findAll('button').find((b) => b.text().includes('复制手动安装命令'))
    expect(openDirBtn).toBeDefined()
    expect(copyCmdBtn).toBeDefined()

    await openDirBtn!.trigger('click')
    expect(mocks.app.OpenCertDir).toHaveBeenCalledTimes(1)

    await copyCmdBtn!.trigger('click')
    await flushPromises()
    expect(mocks.runtime.ClipboardSetText).toHaveBeenCalledWith(
      'security add-trusted-cert -r trustRoot -k ~/Library/Keychains/login.keychain-db "/Users/alice/.easydownload/certs/ca.crt"'
    )
    wrapper.unmount()
  })

  it('uses ~/.easydownload/certs/ca.crt fallback path when certPath is empty on macOS', async () => {
    vi.spyOn(window.navigator, 'platform', 'get').mockReturnValue('MacIntel')
    mocks.app.InstallCert.mockRejectedValueOnce(new Error('keychain denied'))
    mocks.app.GetCertStatus.mockResolvedValueOnce({
      installed: false,
      hasOrphan: false,
      trustDomain: '',
      certPath: '',
    })
    mocks.app.GetCertPath.mockResolvedValueOnce('')

    const { wrapper } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })
    const installBtn = wrapper.findAll('button').find((b) => b.text().includes('安装 CA 证书'))
    await installBtn!.trigger('click')
    await flushPromises()

    const copyCmdBtn = wrapper.findAll('button').find((b) => b.text().includes('复制手动安装命令'))
    expect(copyCmdBtn).toBeDefined()
    await copyCmdBtn!.trigger('click')
    await flushPromises()

    expect(mocks.runtime.ClipboardSetText).toHaveBeenCalledWith(
      'security add-trusted-cert -r trustRoot -k ~/Library/Keychains/login.keychain-db "~/.easydownload/certs/ca.crt"'
    )
    wrapper.unmount()
  })

  it('hides macOS-only copy manual install command button on non-macOS platforms', async () => {
    vi.spyOn(window.navigator, 'platform', 'get').mockReturnValue('Win32')
    vi.spyOn(window.navigator, 'userAgent', 'get').mockReturnValue('Mozilla/5.0 (Windows NT 10.0; Win64; x64)')
    mocks.app.InstallCert.mockRejectedValueOnce(new Error('certutil failed'))
    mocks.app.GetCertStatus.mockResolvedValueOnce({
      installed: false,
      hasOrphan: false,
      trustDomain: '',
      certPath: 'C:/Users/alice/.easydownload/certs/ca.crt',
    })

    const { wrapper } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })
    const installBtn = wrapper.findAll('button').find((b) => b.text().includes('安装 CA 证书'))
    await installBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.findAll('button').find((b) => b.text().includes('打开证书目录'))).toBeDefined()
    expect(wrapper.findAll('button').find((b) => b.text().includes('复制手动安装命令'))).toBeUndefined()
    wrapper.unmount()
  })

  it('skips onboarding directly to sniffer view when certificate is already installed', () => {
    const { wrapper } = mountWechat({ certInstalled: true })

    expect(wrapper.text()).not.toContain('首次访问按需配置')
    expect(wrapper.text()).toContain('视频号嗅探')
    expect(wrapper.text()).toContain('启动代理')
    expect(wrapper.text()).toContain('去首页粘贴链接')
    wrapper.unmount()
  })

  it('allows skipping onboarding for the session without mutating persistent settings', async () => {
    const { wrapper } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })

    const skipBtn = wrapper.findAll('button').find((b) => b.text().includes('暂时跳过'))
    expect(skipBtn).toBeDefined()
    await skipBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.UpdateSettings).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('视频号嗅探')
    wrapper.unmount()
  })

  it('renders live 3-step proxy diagnostics strip with mode, auto-upstream, and contextual alerts', async () => {
    vi.useFakeTimers()
    mocks.app.GetProxyDiagnostics.mockResolvedValue({
      running: true,
      proxyMode: 'pac',
      proxyPort: 8899,
      effectiveUpstream: 'http://127.0.0.1:7890',
      autoChainedUpstream: 'http://127.0.0.1:7890',
      connectTotal: 5,
      mitmDomainsSeen: 2,
      tlsHandshakeErrors: 2,
      htmlRewritten: 1,
      jsInjected: 1,
      pingsReceived: 0,
      lastPingAt: '',
      liveSkippedCount: 3,
    })

    const { wrapper } = mountWechat({ certInstalled: true, proxyRunning: true })
    await flushPromises()

    const strip = wrapper.find('[data-testid="proxy-diagnostics-strip"]')
    expect(strip.exists()).toBe(true)
    expect(strip.text()).toContain('PAC 分流')
    expect(strip.text()).toContain('http://127.0.0.1:7890')
    expect(strip.text()).toContain('已跳过 3 条直播流')
    expect(strip.text()).toContain('① 代理收到流量 (5)')
    expect(strip.text()).toContain('② 页面注入成功 (1)')
    expect(strip.text()).toContain('TLS 握手失败')

    const callsBeforeUnmount = mocks.app.GetProxyDiagnostics.mock.calls.length
    wrapper.unmount()
    await vi.advanceTimersByTimeAsync(6000)
    expect(mocks.app.GetProxyDiagnostics.mock.calls.length).toBe(callsBeforeUnmount)
  })

  it('runs the offline video decryption modal flow and opens the output file', async () => {
    mocks.app.SelectEncryptedVideoFile.mockResolvedValue('/tmp/encrypted.mp4')
    mocks.app.DecryptWechatVideoFile.mockResolvedValue('/tmp/encrypted_decrypted.mp4')
    mocks.app.OpenFile.mockResolvedValue(undefined)

    const { wrapper } = mountWechat({ certInstalled: true })
    const decryptBtn = wrapper.findAll('button').find((b) => b.text().includes('本地解密'))
    expect(decryptBtn).toBeDefined()
    await decryptBtn!.trigger('click')
    await flushPromises()

    expect(document.body.textContent).toContain('微信视频号本地解密工具')

    const buttonsInBody = Array.from(document.body.querySelectorAll('button'))
    const selectBtn = buttonsInBody.find((b) => b.textContent?.includes('选择文件'))
    expect(selectBtn).toBeDefined()
    selectBtn!.click()
    await flushPromises()
    expect(mocks.app.SelectEncryptedVideoFile).toHaveBeenCalledTimes(1)

    const keyInput = Array.from(document.body.querySelectorAll('input')).find((input) =>
      input.getAttribute('placeholder')?.includes('decodeKey')
    )
    expect(keyInput).toBeDefined()
    keyInput!.value = '123456789'
    keyInput!.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()

    const startBtn = Array.from(document.body.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('开始解密')
    )
    expect(startBtn).toBeDefined()
    startBtn!.click()
    await flushPromises()

    expect(mocks.app.DecryptWechatVideoFile).toHaveBeenCalledWith('/tmp/encrypted.mp4', '123456789')
    expect(document.body.textContent).toContain('/tmp/encrypted_decrypted.mp4')

    const openFileBtn = Array.from(document.body.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('打开文件')
    )
    expect(openFileBtn).toBeDefined()
    openFileBtn!.click()
    await flushPromises()
    expect(mocks.app.OpenFile).toHaveBeenCalledWith('/tmp/encrypted_decrypted.mp4')
    wrapper.unmount()
  })
})
