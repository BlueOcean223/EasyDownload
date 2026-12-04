// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import WechatChannelsView from './WechatChannels.vue'
import { useAppStore } from '@/stores/app'

const mocks = vi.hoisted(() => ({
  message: {
    info: vi.fn(),
    warning: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
  app: {
    InstallCert: vi.fn(),
    StartProxy: vi.fn(),
    StopProxy: vi.fn(),
    UpdateSettings: vi.fn(),
    ClearDetectedVideos: vi.fn(),
    StartDetectedDownload: vi.fn(),
    IsAdmin: vi.fn(),
    CanRestartAsAdmin: vi.fn(),
    RestartAsAdmin: vi.fn(),
  },
  runtime: {
    EventsOn: vi.fn(() => vi.fn()),
  },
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

function mountWechat(initial: { certInstalled?: boolean; dontRemindCertWizard?: boolean; proxyRunning?: boolean } = {}) {
  setActivePinia(createPinia())
  const store = useAppStore()
  store.certInstalled = initial.certInstalled ?? false
  store.dontRemindCertWizard = initial.dontRemindCertWizard ?? false
  store.proxyRunning = initial.proxyRunning ?? false

  const wrapper = mount(WechatChannelsView, {
    global: {
      stubs: {
        ProxiedImage: true,
      },
    },
  })
  return { wrapper, store }
}

describe('WechatChannels.vue on-demand MITM onboarding', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.app.InstallCert.mockResolvedValue(undefined)
    mocks.app.StartProxy.mockResolvedValue(undefined)
  })

  it('shows inline 2-step MITM onboarding on first visit when cert is not installed', async () => {
    const { wrapper, store } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })

    expect(wrapper.text()).toContain('启用微信视频号 HTTPS 嗅探')
    expect(wrapper.text()).toContain('安装本地 CA 根证书')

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
  })

  it('skips onboarding directly to sniffer view when certificate is already installed', () => {
    const { wrapper } = mountWechat({ certInstalled: true })

    expect(wrapper.text()).not.toContain('首次访问按需配置')
    expect(wrapper.text()).toContain('视频号嗅探')
    expect(wrapper.text()).toContain('启动代理')
  })

  it('allows skipping onboarding for the session without mutating persistent settings', async () => {
    const { wrapper } = mountWechat({ certInstalled: false, dontRemindCertWizard: false })

    const skipBtn = wrapper.findAll('button').find((b) => b.text().includes('暂时跳过'))
    expect(skipBtn).toBeDefined()
    await skipBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.UpdateSettings).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('视频号嗅探')
  })
})
