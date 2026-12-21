// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const scriptFiles = [
  '01_bootstrap.js',
  '02_pending_and_gating.js',
  '03_dom_meta.js',
  '04_network_hooks.js',
  '05_ui_and_video.js',
]

function buildInjectedRuntimeBundle(): string {
  const scriptsDir = resolve(process.cwd(), '../internal/proxy/scripts')
  const parts = scriptFiles.map((file) => readFileSync(resolve(scriptsDir, file), 'utf8'))
  return `(function() {\n${parts.join('\n')}\n})();`
}

type EasyDownloadWindow = Window & {
  __easydownload_injected__?: boolean
  __easydownload_debug__?: boolean
  __easydownload_token__?: string
  __easydownload_trace__?: (eventName: string, data?: unknown) => void
  __easydownload_trace_gate__?: (reason: string, data?: unknown) => void
  __easydownload_store__?: Record<string, unknown>
  __easydownload_updateVideo__?: (objectDesc: unknown, contact?: unknown, meta?: unknown) => void
  __ed_pendingVideos__?: Map<string, { info: Record<string, unknown>; captureTs: number; presented: boolean }>
  __easydownload_fetch_hooked__?: boolean
  __easydownload_xhr_hooked__?: boolean
  __easydownload_worker_hooked__?: boolean
}

function resetInjectedGlobals() {
  const win = window as EasyDownloadWindow
  delete win.__easydownload_injected__
  delete win.__easydownload_debug__
  delete win.__easydownload_token__
  delete win.__easydownload_trace__
  delete win.__easydownload_trace_gate__
  delete win.__easydownload_store__
  delete win.__easydownload_updateVideo__
  delete win.__ed_pendingVideos__
  delete win.__easydownload_fetch_hooked__
  delete win.__easydownload_xhr_hooked__
  delete win.__easydownload_worker_hooked__
}

describe('WeChat proxy injected runtime scripts (01_bootstrap..05_ui_and_video)', () => {
  const bundleSource = buildInjectedRuntimeBundle()
  const originalFetch = window.fetch
  let fetchMock: ReturnType<typeof vi.fn>

  beforeEach(() => {
    vi.useFakeTimers()
    resetInjectedGlobals()
    document.body.innerHTML = ''
    fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      headers: new Headers(),
      clone: () => ({
        json: async () => ({}),
        text: async () => '',
      }),
    })
    window.fetch = fetchMock as unknown as typeof window.fetch
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
    resetInjectedGlobals()
    window.fetch = originalFetch
    globalThis.fetch = originalFetch
    document.body.innerHTML = ''
  })

  it('emits ZERO trace fetch calls when window.__easydownload_debug__ is false', () => {
    const win = window as EasyDownloadWindow
    win.__easydownload_debug__ = false
    win.__easydownload_token__ = 'session-tok-1'

    window.eval(bundleSource)

    // Bootstrap emits an initial diagnostic ping on load; clear it before testing trace helpers.
    const pingCalls = fetchMock.mock.calls.filter(([url]) =>
      String(url).includes('/res-downloader/wechat?type=ping')
    )
    expect(pingCalls.length).toBe(1)
    fetchMock.mockClear()

    win.__easydownload_trace__?.('video:accept', { id: 'v1' })
    win.__easydownload_trace_gate__?.('home_outside_play', { id: 'v2' })

    expect(fetchMock).not.toHaveBeenCalled()

    // Enabling debug mode permits trace POSTs with the per-session token header.
    win.__easydownload_debug__ = true
    win.__easydownload_trace__?.('video:accept', { id: 'v1' })

    const traceCalls = fetchMock.mock.calls.filter(([url]) =>
      String(url).includes('/res-downloader/wechat?type=trace')
    )
    expect(traceCalls.length).toBe(1)
    const init = traceCalls[0][1] as RequestInit
    expect((init.headers as Record<string, string>)['X-EasyDownload-WeChat-Token']).toBe('session-tok-1')
  })

  it('does not suppress __ed_onPlayConfirmed after upward wheel scroll (macOS Natural Scrolling)', () => {
    const win = window as EasyDownloadWindow
    win.__easydownload_debug__ = false
    win.__easydownload_token__ = 'session-tok-2'

    window.eval(bundleSource)
    fetchMock.mockClear()

    const descEl = document.createElement('div')
    descEl.className = 'feed-desc'
    descEl.textContent = '向上回滑测试视频标题'
    document.body.appendChild(descEl)

    const videoEl = document.createElement('video')
    Object.defineProperty(videoEl, 'readyState', { value: 3, configurable: true })
    Object.defineProperty(videoEl, 'currentTime', { value: 1.2, configurable: true })
    Object.defineProperty(videoEl, 'paused', { value: false, configurable: true })
    document.body.appendChild(videoEl)

    // Enqueue a pending video entry as captured by network/media hooks.
    win.__ed_pendingVideos__?.set('encfilekey:test-upward-key', {
      info: {
        id: 'vid-upward-1',
        description: '向上回滑测试视频标题',
        media: [{ url: 'https://finder.video.qq.com/251/20302/stodownload?encfilekey=test-upward-key' }],
      },
      captureTs: Date.now(),
      presented: false,
    })

    // Simulate macOS Natural Scrolling / upward wheel gesture (negative deltaY).
    window.dispatchEvent(new WheelEvent('wheel', { deltaY: -120 }))

    // Playback timeupdate must still confirm and POST the video to /res-downloader/wechat?type=1.
    videoEl.dispatchEvent(new Event('timeupdate', { bubbles: false }))

    const reportCalls = fetchMock.mock.calls.filter(([url]) =>
      String(url).includes('/res-downloader/wechat?type=1')
    )
    expect(reportCalls.length).toBe(1)
    const init = reportCalls[0][1] as RequestInit
    expect((init.headers as Record<string, string>)['X-EasyDownload-WeChat-Token']).toBe('session-tok-2')
    expect(JSON.parse(String(init.body)).id).toBe('vid-upward-1')
  })

  it('allows a rich spec[] follow-up to overwrite empty worker specs and preserves rich specs on later empty updates', () => {
    const win = window as EasyDownloadWindow
    win.__easydownload_debug__ = false
    win.__easydownload_token__ = 'session-tok-3'

    window.eval(bundleSource)
    fetchMock.mockClear()

    const descEl = document.createElement('div')
    descEl.className = 'feed-desc'
    descEl.textContent = '多清晰度规格合并测试视频'
    document.body.appendChild(descEl)

    const videoEl = document.createElement('video')
    Object.defineProperty(videoEl, 'readyState', { value: 3, configurable: true })
    Object.defineProperty(videoEl, 'currentTime', { value: 1.5, configurable: true })
    Object.defineProperty(videoEl, 'paused', { value: false, configurable: true })
    document.body.appendChild(videoEl)

    // Establish recent focus & playback window before update calls
    window.dispatchEvent(new WheelEvent('wheel', { deltaY: 120 }))
    videoEl.dispatchEvent(new Event('play', { bubbles: false }))
    fetchMock.mockClear()

    const baseMedia = {
      url: 'https://finder.video.qq.com/251/20302/stodownload?encfilekey=rich-spec-key-1',
      urlToken: '',
      decodeKey: '99887766',
      coverUrl: 'https://mmbiz.qpic.cn/cover.jpg',
      fileSize: 0,
      mediaType: 4,
      spec: [] as Array<Record<string, unknown>>,
    }

    // 1. Worker reports first with empty spec[]
    win.__easydownload_updateVideo__?.(
      {
        id: 'feed-spec-merge-1',
        description: '多清晰度规格合并测试视频',
        media: [{ ...baseMedia, spec: [] }],
      },
      null,
      { source: 'worker' }
    )

    const getReports = () =>
      fetchMock.mock.calls
        .filter(([url]) => String(url).includes('/res-downloader/wechat?type=1'))
        .map(([, init]) => JSON.parse(String((init as RequestInit).body)))

    expect(getReports()).toHaveLength(1)
    expect(getReports()[0].media[0].spec).toEqual([])

    // 2. Follow-up API payload arrives for the same video with rich spec[]
    const richSpecs = [
      { fileFormat: 'xWT111', width: 720, height: 1280, durationMs: 20000, fileSize: 3200000 },
      { fileFormat: 'xWT158', width: 1080, height: 1920, durationMs: 20000, fileSize: 8400000 },
    ]
    win.__easydownload_updateVideo__?.(
      {
        id: 'feed-spec-merge-1',
        description: '多清晰度规格合并测试视频',
        media: [{ ...baseMedia, fileSize: 8400000, spec: richSpecs }],
      },
      { nickname: '视频作者' },
      { source: 'fetch' }
    )

    expect(getReports()).toHaveLength(2)
    expect(getReports()[1].media[0].spec).toHaveLength(2)
    expect(getReports()[1].media[0].spec.map((s: { fileFormat: string }) => s.fileFormat)).toEqual([
      'xWT111',
      'xWT158',
    ])

    // 3. Subsequent DOM/title-improved update with empty spec[] must NOT clobber rich specs
    win.__easydownload_updateVideo__?.(
      {
        id: 'feed-spec-merge-1',
        description: '多清晰度规格合并测试视频（完整扩展标题）',
        media: [{ ...baseMedia, spec: [] }],
      },
      null,
      { source: 'payload' }
    )

    expect(getReports()).toHaveLength(3)
    expect(getReports()[2].media[0].spec).toHaveLength(2)
    expect(getReports()[2].media[0].spec.map((s: { fileFormat: string }) => s.fileFormat)).toEqual([
      'xWT111',
      'xWT158',
    ])
  })
})
