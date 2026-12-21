// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import YuanbaoLogin from './YuanbaoLogin.vue'
import AccountHubModal from './AccountHubModal.vue'
import { useAccountsStore } from '@/stores/accounts'
import type { YuanbaoQRSession } from '@/types'

const mocks = vi.hoisted(() => ({
  message: {
    info: vi.fn(),
    warning: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
  app: {
    GetYuanbaoAccountStatus: vi.fn(),
    StartYuanbaoQRLogin: vi.fn(),
    PollYuanbaoQRLogin: vi.fn(),
    CancelYuanbaoQRLogin: vi.fn(),
    SaveYuanbaoCookie: vi.fn(),
    LogoutYuanbao: vi.fn(),
    HasBilibiliSessData: vi.fn(),
    GetBilibiliUserInfo: vi.fn(),
    GetDouyinCLIStatus: vi.fn(),
  },
}))

vi.mock('../../wailsjs/go/main/App', () => mocks.app)

vi.mock('naive-ui', async () => {
  const actual = await vi.importActual<typeof import('naive-ui')>('naive-ui')
  return {
    ...actual,
    useMessage: () => mocks.message,
  }
})

describe('YuanbaoLogin.vue', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.innerHTML = ''
    mocks.app.CancelYuanbaoQRLogin.mockResolvedValue(undefined)
    mocks.app.SaveYuanbaoCookie.mockResolvedValue(undefined)
    mocks.app.LogoutYuanbao.mockResolvedValue(undefined)
    mocks.app.HasBilibiliSessData.mockResolvedValue(false)
  })

  afterEach(() => {
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  it('uses adaptive polling (400ms loading/syncing, 1000ms ready/scanned), shows stages & live countdown, and cancels on unmount', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-21T12:00:00Z'))

    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    mocks.app.StartYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_1234',
      status: 'loading',
      stage: 'launching',
      message: '正在启动本地浏览器...',
    })

    const expiresAtSec = Math.floor(Date.now() / 1000) + 120
    mocks.app.PollYuanbaoQRLogin
      .mockResolvedValueOnce({
        sessionId: 'ybqr_1234',
        status: 'loading',
        stage: 'fetching_qr',
        message: '正在获取微信登录二维码...',
      })
      .mockResolvedValueOnce({
        sessionId: 'ybqr_1234',
        status: 'ready',
        stage: 'ready',
        qrDataUrl: 'data:image/png;base64,AAAA',
        expiresAt: expiresAtSec,
      })
      .mockResolvedValueOnce({
        sessionId: 'ybqr_1234',
        status: 'scanned',
        stage: 'scanned',
        qrDataUrl: 'data:image/png;base64,AAAA',
      })
      .mockResolvedValueOnce({
        sessionId: 'ybqr_1234',
        status: 'scanned',
        stage: 'syncing',
        qrDataUrl: 'data:image/png;base64,AAAA',
      })
      .mockResolvedValue({
        sessionId: 'ybqr_1234',
        status: 'scanned',
        stage: 'syncing',
        qrDataUrl: 'data:image/png;base64,AAAA',
      })

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    expect(mocks.app.StartYuanbaoQRLogin).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('仅限使用个人腾讯元宝账号')
    expect(document.body.textContent).toContain('正在启动本地浏览器...')
    expect(document.body.textContent).toContain('仍无法扫码？切换 Cookie / cURL')

    // Fast 400ms polling during loading stage
    await vi.advanceTimersByTimeAsync(399)
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(0)
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(1)
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_1234')
    expect(document.body.textContent).toContain('正在获取微信登录二维码...')

    // Second 400ms poll transitions to ready with countdown
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(2)
    expect(document.body.textContent).toContain('剩余 120 秒')
    expect(document.body.textContent).toContain('仍无法扫码？切换 Cookie / cURL')

    // Ready switches to 1000ms polling; 999ms must not poll yet
    await vi.advanceTimersByTimeAsync(999)
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(2)

    // At 1000ms, 3rd poll transitions to scanned
    await vi.advanceTimersByTimeAsync(1)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(3)
    expect(document.body.textContent).toContain('已扫码，请在微信手机端确认')

    // Scanned stays at 1000ms; 4th poll transitions to syncing
    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(4)
    expect(document.body.textContent).toContain('手机已确认，正在同步登录态...')

    // Syncing speeds back up to 400ms
    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(5)

    wrapper.unmount()
    expect(mocks.app.CancelYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_1234')
  })

  it('ticks down QR remaining seconds and displays expired overlay with refresh button', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-21T12:00:00Z'))

    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    const expiresAtSec = Math.floor(Date.now() / 1000) + 65
    mocks.app.StartYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_exp',
      status: 'ready',
      stage: 'ready',
      qrDataUrl: 'data:image/png;base64,AAAA',
      expiresAt: expiresAtSec,
    })
    mocks.app.PollYuanbaoQRLogin
      .mockResolvedValueOnce({
        sessionId: 'ybqr_exp',
        status: 'ready',
        stage: 'ready',
        qrDataUrl: 'data:image/png;base64,AAAA',
        expiresAt: expiresAtSec,
      })
      .mockResolvedValueOnce({
        sessionId: 'ybqr_exp',
        status: 'expired',
        stage: 'expired',
        message: '二维码已过期',
      })

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    expect(document.body.textContent).toContain('剩余 65 秒')

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(document.body.textContent).toContain('剩余 64 秒')

    await vi.advanceTimersByTimeAsync(1000)
    await flushPromises()
    expect(document.body.textContent).toContain('二维码已过期')
    expect(document.body.textContent).toContain('刷新二维码')

    wrapper.unmount()
  })

  it('bypasses logged-in summary and opens directly into QR/Cookie tabs when forceRelogin is true', async () => {
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: true,
      hasCookie: true,
      maskedUserId: '***8899',
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    mocks.app.StartYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_relogin',
      status: 'loading',
      stage: 'launching',
    })

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true, forceRelogin: true },
    })
    await flushPromises()

    expect(document.body.textContent).not.toContain('已连接腾讯元宝')
    expect(mocks.app.StartYuanbaoQRLogin).toHaveBeenCalledTimes(1)
    wrapper.unmount()
    expect(mocks.app.CancelYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_relogin')
  })

  it('displays maskedUserId when logged in inside YuanbaoLogin and AccountHubModal', async () => {
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: true,
      hasCookie: true,
      maskedUserId: '***4321',
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })

    const loginWrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    expect(document.body.textContent).toContain('已连接腾讯元宝')
    expect(document.body.textContent).toContain('账号 ***4321')
    loginWrapper.unmount()

    setActivePinia(createPinia())
    const accounts = useAccountsStore()
    accounts.setYuanbaoStatus({
      loggedIn: true,
      hasCookie: true,
      maskedUserId: '***4321',
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })

    const hubWrapper = mount(AccountHubModal, {
      attachTo: document.body,
      props: { show: true },
      global: {
        stubs: {
          ProxiedImage: true,
          BilibiliLogin: true,
          DouyinLogin: true,
          YuanbaoLogin: true,
        },
      },
    })
    await flushPromises()

    expect(document.body.textContent).toContain('账号 ***4321')
    hubWrapper.unmount()
  })

  it('cancels an in-flight StartYuanbaoQRLogin session when switching to the Cookie tab', async () => {
    vi.useFakeTimers()
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })

    let resolveStart!: (session: YuanbaoQRSession) => void
    mocks.app.StartYuanbaoQRLogin.mockImplementationOnce(
      () =>
        new Promise<YuanbaoQRSession>((resolve) => {
          resolveStart = resolve
        })
    )

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()
    expect(mocks.app.StartYuanbaoQRLogin).toHaveBeenCalledTimes(1)

    // Switch from QR tab to Cookie tab while StartYuanbaoQRLogin is still in flight
    const switchBtn = Array.from(document.body.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('仍无法扫码？切换 Cookie / cURL')
    )
    expect(switchBtn).toBeDefined()
    switchBtn!.click()
    await flushPromises()

    // Late resolution must cancel immediately and never start background polling
    resolveStart({
      sessionId: 'ybqr_late',
      status: 'ready',
      stage: 'ready',
      qrDataUrl: 'data:image/png;base64,BBBB',
    })
    await flushPromises()

    expect(mocks.app.CancelYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_late')
    await vi.advanceTimersByTimeAsync(3000)
    expect(mocks.app.PollYuanbaoQRLogin).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('cancels the backend QR session after 3 consecutive poll errors', async () => {
    vi.useFakeTimers()
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    mocks.app.StartYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_fail3',
      status: 'loading',
      stage: 'launching',
    })
    mocks.app.PollYuanbaoQRLogin.mockRejectedValue(new Error('network timeout'))

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(mocks.app.CancelYuanbaoQRLogin).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(mocks.app.CancelYuanbaoQRLogin).not.toHaveBeenCalled()

    await vi.advanceTimersByTimeAsync(400)
    await flushPromises()
    expect(mocks.app.CancelYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_fail3')
    expect(document.body.textContent).toContain('获取二维码失败')

    // No further polling after failure teardown
    await vi.advanceTimersByTimeAsync(2000)
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledTimes(3)
    wrapper.unmount()
  })

  it('defaults to Cookie / cURL tab when Chrome is unavailable and saves pasted cookie', async () => {
    mocks.app.GetYuanbaoAccountStatus
      .mockResolvedValueOnce({
        loggedIn: false,
        hasCookie: false,
        chromeAvailable: false,
        chromePath: '',
      })
      .mockResolvedValueOnce({
        loggedIn: true,
        hasCookie: true,
        maskedUserId: '***7788',
        chromeAvailable: false,
        chromePath: '',
      })

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    expect(mocks.app.StartYuanbaoQRLogin).not.toHaveBeenCalled()

    const textarea = document.body.querySelector('textarea')
    expect(textarea).not.toBeNull()
    textarea!.value = 'hy_user=test_u; hy_token=test_t'
    textarea!.dispatchEvent(new Event('input', { bubbles: true }))
    await flushPromises()

    const saveBtn = Array.from(document.body.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('保存凭据')
    )
    expect(saveBtn).toBeDefined()
    saveBtn!.click()
    await flushPromises()

    expect(mocks.app.SaveYuanbaoCookie).toHaveBeenCalledWith('hy_user=test_u; hy_token=test_t')
    expect(wrapper.emitted('login')).toHaveLength(1)
    wrapper.unmount()
  })
})
