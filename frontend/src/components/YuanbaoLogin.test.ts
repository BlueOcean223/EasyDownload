// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import YuanbaoLogin from './YuanbaoLogin.vue'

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
    mocks.app.CancelYuanbaoQRLogin.mockResolvedValue(undefined)
    mocks.app.SaveYuanbaoCookie.mockResolvedValue(undefined)
    mocks.app.LogoutYuanbao.mockResolvedValue(undefined)
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('starts QR login, polls every 1.5s, and cancels active session on close/unmount', async () => {
    vi.useFakeTimers()
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    mocks.app.StartYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_1234',
      status: 'loading',
      message: '正在启动本地浏览器...',
    })
    mocks.app.PollYuanbaoQRLogin.mockResolvedValue({
      sessionId: 'ybqr_1234',
      status: 'ready',
      qrDataUrl: 'data:image/png;base64,AAAA',
    })

    const wrapper = mount(YuanbaoLogin, {
      attachTo: document.body,
      props: { show: true },
    })
    await flushPromises()

    expect(mocks.app.StartYuanbaoQRLogin).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('仅限使用个人腾讯元宝账号')

    await vi.advanceTimersByTimeAsync(1500)
    await flushPromises()
    expect(mocks.app.PollYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_1234')

    wrapper.unmount()
    expect(mocks.app.CancelYuanbaoQRLogin).toHaveBeenCalledWith('ybqr_1234')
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
