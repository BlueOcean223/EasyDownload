// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import HomeView from './Home.vue'
import { useAccountsStore } from '@/stores/accounts'
import type {
  BilibiliVideo,
  DouyinCLIStatus,
  DouyinCommentScanResult,
  DouyinItem,
  WechatShareInfo,
  XHSItem,
} from '@/types'

const mocks = vi.hoisted(() => {
  const listeners = new Map<string, Array<(...args: any[]) => void>>()
  return {
    listeners,
    routerPush: vi.fn(),
    message: {
      info: vi.fn(),
      warning: vi.fn(),
      success: vi.fn(),
      error: vi.fn(),
    },
    app: {
      GetBilibiliVideoInfo: vi.fn(),
      GetBilibiliVideoInfoWithAllParts: vi.fn(),
      DownloadBilibiliVideo: vi.fn(),
      DownloadBilibiliPart: vi.fn(),
      GetBilibiliUserInfo: vi.fn(),
      HasBilibiliSessData: vi.fn(),
      GetDouyinVideoInfo: vi.fn(),
      DownloadDouyinVideo: vi.fn(),
      DownloadDouyinAlbumPartial: vi.fn(),
      GetDouyinCLIStatus: vi.fn(),
      ScanDouyinCommentImages: vi.fn(),
      CancelDouyinCommentScan: vi.fn(),
      DownloadDouyinCommentImages: vi.fn(),
      GetXHSNoteInfo: vi.fn(),
      DownloadXHSNote: vi.fn(),
      ParseWechatShareLink: vi.fn(),
      DownloadWechatShareMedia: vi.fn(),
      GetYuanbaoAccountStatus: vi.fn(),
    },
    runtime: {
      ClipboardGetText: vi.fn().mockResolvedValue(''),
      EventsOn: vi.fn((eventName: string, callback: (...args: any[]) => void) => {
        const list = listeners.get(eventName) ?? []
        list.push(callback)
        listeners.set(eventName, list)
        return vi.fn()
      }),
    },
  }
})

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

const PartSelectorStub = defineComponent({
  name: 'PartSelector',
  props: ['show', 'parts', 'videoTitle', 'streams', 'isBangumi', 'contentType', 'currentPartIndex', 'selectedQuality'],
  emits: ['update:show', 'update:selectedQuality', 'select'],
  setup(props, { emit }) {
    return () =>
      h(
        'div',
        {
          class: 'part-selector-stub',
          'data-show': String(props.show),
          'data-content-type': props.contentType ?? '',
          'data-count': String((props.parts || []).length),
        },
        [
          h(
            'button',
            {
              class: 'trigger-select-part',
              onClick: () => emit('select', [1]),
            },
            'select-part-1'
          ),
        ]
      )
  },
})

const DouyinLoginStub = defineComponent({
  name: 'DouyinLogin',
  props: ['show'],
  emits: ['update:show', 'login', 'logout'],
  setup(props) {
    return () =>
      h('div', {
        class: 'douyin-login-stub',
        'data-show': String(props.show),
      })
  },
})

const YuanbaoLoginStub = defineComponent({
  name: 'YuanbaoLogin',
  props: ['show', 'forceRelogin'],
  emits: ['update:show', 'login', 'logout'],
  setup(props, { emit }) {
    return () =>
      h(
        'div',
        {
          class: 'yuanbao-login-stub',
          'data-show': String(props.show),
          'data-force-relogin': String(Boolean(props.forceRelogin)),
        },
        [
          h(
            'button',
            {
              class: 'trigger-yuanbao-login',
              onClick: () =>
                emit('login', {
                  loggedIn: true,
                  hasCookie: true,
                  chromeAvailable: true,
                  chromePath: '/Applications/Google Chrome.app',
                }),
            },
            'complete-yuanbao-login'
          ),
        ]
      )
  },
})

const ImageSelectorStub = defineComponent({
  name: 'ImageSelector',
  props: ['show', 'images', 'title'],
  emits: ['update:show', 'select'],
  setup(props, { emit }) {
    return () =>
      h(
        'div',
        {
          class: 'image-selector-stub',
          'data-show': String(props.show),
          'data-count': String((props.images || []).length),
        },
        [
          h(
            'button',
            {
              class: 'trigger-select-image',
              onClick: () => emit('select', [0]),
            },
            'select-first'
          ),
        ]
      )
  },
})

function mountHome() {
  setActivePinia(createPinia())
  return mount(HomeView, {
    global: {
      stubs: {
        PartSelector: PartSelectorStub,
        ProxiedImage: true,
        LazyImageGrid: true,
        ImagePreviewModal: true,
        ImageSelector: ImageSelectorStub,
        BilibiliLogin: true,
        DouyinLogin: DouyinLoginStub,
        YuanbaoLogin: YuanbaoLoginStub,
      },
    },
  })
}

async function enterAndParse(wrapper: ReturnType<typeof mountHome>, rawUrl: string) {
  const input = wrapper.find('input')
  await input.setValue(rawUrl)
  const parseBtn = wrapper.findAll('button').find((b) => b.text().trim() === '解析')
  expect(parseBtn).toBeDefined()
  await parseBtn!.trigger('click')
  await flushPromises()
}

describe('Home.vue unified link downloader', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.listeners.clear()
    mocks.app.HasBilibiliSessData.mockResolvedValue(false)
    mocks.app.DownloadBilibiliVideo.mockResolvedValue('task-1')
    mocks.app.DownloadBilibiliPart.mockResolvedValue('task-2')
    mocks.app.DownloadDouyinCommentImages.mockResolvedValue('douyin_comments_task_1')
    mocks.app.DownloadXHSNote.mockResolvedValue('xhs_task_1')
    mocks.app.DownloadWechatShareMedia.mockResolvedValue({ id: 'wechat_task_1' })
    mocks.app.GetYuanbaoAccountStatus.mockResolvedValue({
      loggedIn: false,
      hasCookie: false,
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
  })

  it('auto-detects Bilibili gongfang order and downloads archive or selected file without quality', async () => {
    const gongfang: BilibiliVideo = {
      bv: '',
      av: '',
      title: '限定素材包',
      cover: '',
      author: 'Bilibili 工坊',
      duration: 0,
      desc: '',
      contentType: 'gongfang',
      orderId: '9001',
      totalEps: 2,
      currentPartIndex: 0,
      streams: [],
      parts: [
        { cid: 0, page: 1, partName: 'poster.png', duration: 0, fileId: '1001', fileExt: 'png', badge: 'PNG' },
        { cid: 0, page: 2, partName: 'track.mp3', duration: 0, fileId: '1002', fileExt: 'mp3', badge: 'MP3' },
      ],
    }
    mocks.app.GetBilibiliVideoInfo.mockResolvedValue(gongfang)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'https://gf.bilibili.com/order/hyg-download/9001')

    expect(wrapper.text()).toContain('工坊')
    expect(wrapper.text()).toContain('打包下载全部 (ZIP)')
    expect(wrapper.text()).not.toContain('暂无可用清晰度')

    const downloadAllBtn = wrapper.findAll('button').find((b) => b.text().includes('打包下载全部 (ZIP)'))
    expect(downloadAllBtn).toBeDefined()
    await downloadAllBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadBilibiliVideo).toHaveBeenCalledWith('https://gf.bilibili.com/order/hyg-download/9001', 0)

    const expandBtn = wrapper.findAll('button').find((b) => b.text().includes('选择文件下载'))
    expect(expandBtn).toBeDefined()
    await expandBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.GetBilibiliVideoInfoWithAllParts).not.toHaveBeenCalled()

    const selector = wrapper.find('.part-selector-stub')
    expect(selector.attributes('data-show')).toBe('true')
    expect(selector.attributes('data-content-type')).toBe('gongfang')

    await wrapper.find('.trigger-select-part').trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadBilibiliPart).toHaveBeenCalledWith('https://gf.bilibili.com/order/hyg-download/9001', 1, 0)
  })

  it('auto-detects Bilibili cheese course and keeps lazy expansion with auto quality fallback', async () => {
    const cheese: BilibiliVideo = {
      bv: '',
      av: '',
      title: 'Rust 实战课程',
      cover: '',
      author: '课程讲师',
      duration: 120,
      desc: '课程简介',
      contentType: 'cheese',
      seasonId: 55,
      epId: 200,
      totalEps: 2,
      currentPartIndex: 1,
      streams: [],
      parts: [
        { cid: 0, page: 1, partName: '第1课', duration: 60, epId: 199, badge: '试看' },
        { cid: 0, page: 2, partName: '第2课', duration: 120, epId: 200, badge: '付费' },
      ],
    }
    mocks.app.GetBilibiliVideoInfo.mockResolvedValue(cheese)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'https://www.bilibili.com/cheese/play/ep200')

    expect(wrapper.text()).toContain('课堂')
    expect(wrapper.text()).toContain('下载当前课时')
    expect(wrapper.text()).toContain('展开全部 2 课')
    expect(wrapper.text()).toContain('暂无可用清晰度')

    const expandBtn = wrapper.findAll('button').find((b) => b.text().includes('展开全部 2 课'))
    expect(expandBtn).toBeDefined()
    await expandBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.GetBilibiliVideoInfoWithAllParts).not.toHaveBeenCalled()
    expect(wrapper.find('.part-selector-stub').attributes('data-content-type')).toBe('cheese')

    await wrapper.find('.trigger-select-part').trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadBilibiliPart).toHaveBeenCalledWith('https://www.bilibili.com/cheese/play/ep200', 1, 127)
  })

  it('hides Douyin CLI comment image UI while keeping regular Douyin video parsing working', async () => {
    const douyinVideo: DouyinItem = {
      Type: 'video',
      ID: '7706837708078108415',
      Title: '谁与我生死与共',
      Cover: 'https://p11-sign.douyinpic.com/cover.jpeg',
      Author: '妹妹.',
      AuthorID: 'author_1',
      Duration: 15,
      Streams: [
        {
          QualityKey: '1080p',
          QualityName: '1080P 高清',
          Width: 1080,
          Height: 1920,
          Bitrate: 0,
          Size: 1024 * 1024,
          URL: 'https://v26-web.douyinvod.com/video.mp4',
        },
      ],
      Images: [],
    }
    mocks.app.GetDouyinVideoInfo.mockResolvedValue(douyinVideo)

    const wrapper = mountHome()
    await wrapper.find('input').setValue('https://v.douyin.com/AF0wad5ffVs/')
    // 临时短路（有待观察）：抖音官方 douyin-open-cli 移除了评论命令，前端不显示「扫评论图」入口
    expect(wrapper.findAll('button').find((b) => b.text().includes('扫评论图'))).toBeUndefined()

    const parseBtn = wrapper.findAll('button').find((b) => b.text().trim() === '解析')
    expect(parseBtn).toBeDefined()
    await parseBtn!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('谁与我生死与共')
    expect(wrapper.text()).not.toContain('评论区无水印原图')
    expect(wrapper.text()).not.toContain('授权抖音（评论图）')
    expect(wrapper.text()).not.toContain('安装抖音 CLI')
    expect(mocks.app.GetDouyinCLIStatus).not.toHaveBeenCalled()
    expect(mocks.app.ScanDouyinCommentImages).not.toHaveBeenCalled()
  })

  // 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）移除了评论与用户资料命令，
  // 评论区原图前端入口已隐藏，保留以下用例待官方恢复后重新启用。
  it.skip('auto-detects Douyin link and opens DouyinLogin when CLI is unauthorized before comment scan', async () => {
    const notReady: DouyinCLIStatus = {
      cliAvailable: true,
      loggedIn: false,
      commentsReady: false,
    }
    mocks.app.GetDouyinCLIStatus.mockResolvedValue(notReady)

    const wrapper = mountHome()
    await wrapper.find('input').setValue('https://v.douyin.com/AF0wad5ffVs/')
    const scanBtn = wrapper.findAll('button').find((b) => b.text().includes('扫评论图'))
    expect(scanBtn).toBeDefined()
    await scanBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.ScanDouyinCommentImages).not.toHaveBeenCalled()
    const visibleLoginStub = wrapper
      .findAll('.douyin-login-stub')
      .find((node) => node.attributes('data-show') === 'true')
    expect(visibleLoginStub).toBeDefined()
  })

  // 临时短路（有待观察）：同上，保留用例待 douyin-open-cli 恢复评论命令后启用。
  it.skip('auto-detects Douyin bare aweme_id, scans comment images, and queues deduplicated ZIP download', async () => {
    const ready: DouyinCLIStatus = {
      cliAvailable: true,
      cliPath: '/usr/local/bin/douyin-open-cli',
      loggedIn: true,
      commentsReady: true,
    }
    const scanResult: DouyinCommentScanResult = {
      scanId: 'dyc_1234',
      awemeId: '7706837708078108415',
      title: '谁与我生死与共',
      author: '妹妹.',
      totalComments: 348,
      scannedTop: 211,
      scannedReplies: 144,
      images: [
        {
          commentId: '101',
          isReply: true,
          isAuthor: true,
          author: '妹妹.',
          diggCount: 10,
          thumbUrl: 'https://p11-sign.douyinpic.com/thumb1.jpeg',
          URL: 'https://p5-sign.douyinpic.com/origin1.jpeg',
          Width: 2160,
          Height: 2880,
        },
        {
          commentId: '200',
          isReply: false,
          isAuthor: false,
          author: '路人',
          text: '第一',
          diggCount: 1,
          thumbUrl: 'https://p11-sign.douyinpic.com/thumb2.jpeg',
          URL: 'https://p5-sign.douyinpic.com/origin2.jpeg',
          Width: 1206,
          Height: 2622,
        },
      ],
      warnings: [],
    }
    mocks.app.GetDouyinCLIStatus.mockResolvedValue(ready)
    mocks.app.ScanDouyinCommentImages.mockResolvedValue(scanResult)

    const wrapper = mountHome()
    await wrapper.find('input').setValue('7706837708078108415')
    const scanBtn = wrapper.findAll('button').find((b) => b.text().includes('扫评论图'))
    expect(scanBtn).toBeDefined()
    await scanBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.ScanDouyinCommentImages).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('2 张')
    expect(wrapper.text()).toContain('妹妹.')
    expect(wrapper.text()).toContain('2160×2880')

    const downloadAllBtn = wrapper.findAll('button').find((b) => b.text().includes('下载全部 (ZIP)'))
    expect(downloadAllBtn).toBeDefined()
    await downloadAllBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.DownloadDouyinCommentImages).toHaveBeenCalledWith('dyc_1234', [], true)
    expect(mocks.message.success).toHaveBeenCalled()
  })

  it('auto-detects Xiaohongshu short link and queues gallery download', async () => {
    const note: XHSItem = {
      Type: 'image',
      ID: '66a9f1c2000000001e034b92',
      Title: '京都秋日极简桌面',
      Desc: '实拍分享',
      Cover: 'https://sns-webpic-qc.xhscdn.com/cover.jpg',
      Author: '木子摄影志',
      AuthorID: 'u1',
      AuthorAvatar: '',
      Timestamp: 0,
      Streams: [],
      Images: [
        { URL: 'https://sns-webpic-qc.xhscdn.com/1.jpg', Width: 1920, Height: 2560 },
        { URL: 'https://sns-webpic-qc.xhscdn.com/2.jpg', Width: 1920, Height: 2560 },
      ],
    }
    mocks.app.GetXHSNoteInfo.mockResolvedValue(note)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'http://xhslink.com/a/kY9xQ2mZ')

    expect(wrapper.text()).toContain('小红书')
    expect(wrapper.text()).toContain('京都秋日极简桌面')
    expect(wrapper.text()).toContain('2 张图片')

    const downloadBtn = wrapper.findAll('button').find((b) => b.text().includes('下载全部'))
    expect(downloadBtn).toBeDefined()
    await downloadBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.DownloadXHSNote).toHaveBeenCalledWith(note, [], '', '')
  })

  it('opens the supported platforms modal from the quiet trigger button', async () => {
    const wrapper = mountHome()
    const triggerBtn = wrapper.findAll('button').find((b) => b.text().includes('支持的平台'))
    expect(triggerBtn).toBeDefined()
    await triggerBtn!.trigger('click')
    await flushPromises()

    expect(document.body.textContent).toContain('当前支持的解析平台')
    expect(document.body.textContent).toContain('微信视频号')
    expect(document.body.textContent).not.toContain('评论区原图')
    expect(document.body.textContent).not.toContain('授权评论图')
  })

  it('keeps Bilibili PartSelector open after lazy GetBilibiliVideoInfoWithAllParts updates videoInfo', async () => {
    const initialMultiPart: BilibiliVideo = {
      bv: 'BV1multipart',
      av: '12345',
      title: '多P教程合集',
      cover: '',
      author: 'UP主',
      duration: 600,
      desc: '',
      contentType: 'video',
      streams: [{ quality: 80, qualityName: '1080P 高清', format: 'mp4', size: 1024, videoUrl: 'https://cdn.example/v.m4s', audioUrl: 'https://cdn.example/a.m4s' }],
      parts: [
        { cid: 1, page: 1, partName: '第一讲', duration: 300 },
        { cid: 2, page: 2, partName: '第二讲', duration: 300 },
      ],
    }
    const expandedMultiPart: BilibiliVideo = {
      ...initialMultiPart,
      parts: [
        { cid: 1, page: 1, partName: '第一讲', duration: 300, streams: [{ quality: 80, qualityName: '1080P 高清', format: 'mp4', size: 512, videoUrl: 'https://cdn.example/v1.m4s', audioUrl: 'https://cdn.example/a1.m4s' }] },
        { cid: 2, page: 2, partName: '第二讲', duration: 300, streams: [{ quality: 80, qualityName: '1080P 高清', format: 'mp4', size: 512, videoUrl: 'https://cdn.example/v2.m4s', audioUrl: 'https://cdn.example/a2.m4s' }] },
      ],
    }
    mocks.app.GetBilibiliVideoInfo.mockResolvedValue(initialMultiPart)
    mocks.app.GetBilibiliVideoInfoWithAllParts.mockResolvedValue(expandedMultiPart)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'https://www.bilibili.com/video/BV1multipart')

    const selectPartBtn = wrapper.findAll('button').find((b) => b.text().includes('选择分P下载'))
    expect(selectPartBtn).toBeDefined()
    await selectPartBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.GetBilibiliVideoInfoWithAllParts).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.part-selector-stub').attributes('data-show')).toBe('true')
  })

  it('auto-detects WeChat Channels share link, auto-reparses after Yuanbao login, and downloads media', async () => {
    const previewInfo: WechatShareInfo = {
      shortId: 'AbCd1234Ef',
      exportId: 'exp-1',
      title: '雪山日出航拍',
      author: '风光摄影师',
      authorAvatar: '',
      coverUrl: 'https://mmbiz.qpic.cn/cover.jpg',
      publishTime: 1700000000,
      likeCount: 120,
      commentCount: 15,
      favCount: 30,
      forwardCount: 10,
      mediaType: 4,
      requiresLogin: true,
      authExpired: false,
      videos: [],
      images: [],
    }
    const fullInfo: WechatShareInfo = {
      ...previewInfo,
      requiresLogin: false,
      videos: [
        {
          id: 'h265',
          label: '超清 H.265',
          codec: 'h265',
          url: 'https://finder.video.qq.com/clear.mp4',
          width: 1080,
          height: 1920,
          durationMs: 25000,
          sizeBytes: 8 * 1024 * 1024,
        },
      ],
      images: [
        { index: 0, url: 'https://mmbiz.qpic.cn/1.jpg', width: 1080, height: 1440 },
        { index: 1, url: 'https://mmbiz.qpic.cn/2.jpg', width: 1080, height: 1440 },
      ],
      bgm: {
        title: '晨光序曲',
        author: '原声作者',
        url: 'https://finder.video.qq.com/bgm.m4a',
      },
    }
    mocks.app.ParseWechatShareLink
      .mockResolvedValueOnce(previewInfo)
      .mockResolvedValueOnce(fullInfo)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'https://weixin.qq.com/sph/AbCd1234Ef')

    expect(mocks.app.ParseWechatShareLink).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('雪山日出航拍')
    expect(wrapper.text()).toContain('匿名预览模式')

    const loginBtn = wrapper.findAll('button').find((b) => b.text().includes('登录腾讯元宝'))
    expect(loginBtn).toBeDefined()
    await loginBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.find('.yuanbao-login-stub').attributes('data-show')).toBe('true')

    await wrapper.find('.trigger-yuanbao-login').trigger('click')
    await flushPromises()

    expect(mocks.app.ParseWechatShareLink).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('免证书直下')
    expect(wrapper.text()).toContain('晨光序曲')

    const dlVideoBtn = wrapper.findAll('button').find((b) => b.text().includes('下载视频'))
    expect(dlVideoBtn).toBeDefined()
    await dlVideoBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadWechatShareMedia).toHaveBeenCalledWith(
      expect.objectContaining({
        shortId: 'AbCd1234Ef',
        mediaKind: 'video',
        videoOptionId: 'h265',
      })
    )

    const dlBgmBtn = wrapper.findAll('button').find((b) => b.text().includes('下载 BGM'))
    expect(dlBgmBtn).toBeDefined()
    await dlBgmBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadWechatShareMedia).toHaveBeenCalledWith(
      expect.objectContaining({
        shortId: 'AbCd1234Ef',
        mediaKind: 'audio',
      })
    )
  })

  it('renders formatted WeChat engagement counts, location badge, probed video size, and hides empty zero rows', async () => {
    const richInfo: WechatShareInfo = {
      shortId: 'LiveFmt01',
      exportId: 'exp-live-1',
      title: '外滩夜景延时摄影',
      author: '城市观察',
      authorAvatar: '',
      coverUrl: 'https://mmbiz.qpic.cn/cover-live.jpg',
      location: '上海 · 外滩',
      publishTime: 1700000000,
      likeCount: 96,
      likeCountFmt: '96',
      commentCount: 12000,
      commentCountFmt: '1.2万',
      favCount: 100000,
      favCountFmt: '10万+',
      forwardCount: 42,
      forwardCountFmt: '42',
      mediaType: 4,
      requiresLogin: false,
      authExpired: false,
      videos: [
        {
          id: 'h264',
          label: 'H.264 高清 (兼容优先)',
          codec: 'h264',
          url: 'https://finder.video.qq.com/clear-h264.mp4',
          width: 0,
          height: 0,
          durationMs: 0,
          sizeBytes: Math.round(12.4 * 1024 * 1024),
        },
      ],
      images: [],
    }
    const zeroStatsInfo: WechatShareInfo = {
      ...richInfo,
      shortId: 'ZeroStat02',
      title: '无互动数据预览',
      location: '',
      likeCount: 0,
      likeCountFmt: '',
      commentCount: 0,
      commentCountFmt: '',
      favCount: 0,
      favCountFmt: '',
      forwardCount: 0,
      forwardCountFmt: '',
    }
    mocks.app.ParseWechatShareLink
      .mockResolvedValueOnce(richInfo)
      .mockResolvedValueOnce(zeroStatsInfo)

    const wrapper = mountHome()
    await enterAndParse(wrapper, 'https://weixin.qq.com/sph/LiveFmt01')

    expect(wrapper.text()).toContain('上海 · 外滩')
    expect(wrapper.text()).toContain('赞 96')
    expect(wrapper.text()).toContain('评 1.2万')
    expect(wrapper.text()).toContain('藏 10万+')
    expect(wrapper.text()).toContain('转 42')
    expect(wrapper.text()).toContain('H.264 高清 (兼容优先) · 12.4 MB')
    expect(wrapper.text()).not.toContain('0×0')
    expect(wrapper.text()).not.toContain('0:00')

    await enterAndParse(wrapper, 'https://weixin.qq.com/sph/ZeroStat02')
    expect(wrapper.text()).toContain('无互动数据预览')
    expect(wrapper.text()).not.toContain('赞 0')
    expect(wrapper.text()).not.toContain('评 0')
  })

  it('passes forceRelogin on authExpired and auto-reparses when top-bar AccountHub logs into Yuanbao', async () => {
    const expiredPreview: WechatShareInfo = {
      shortId: 'ExpLink01',
      exportId: 'exp-expired-1',
      title: '过期会话重登测试',
      author: '作者A',
      authorAvatar: '',
      coverUrl: '',
      publishTime: 0,
      likeCount: 0,
      commentCount: 0,
      favCount: 0,
      forwardCount: 0,
      mediaType: 4,
      requiresLogin: true,
      authExpired: true,
      videos: [],
      images: [],
    }
    const unlockedInfo: WechatShareInfo = {
      ...expiredPreview,
      requiresLogin: false,
      authExpired: false,
      videos: [
        {
          id: 'h264',
          label: 'H.264 高清 (兼容优先)',
          codec: 'h264',
          url: 'https://finder.video.qq.com/unlocked.mp4',
          width: 1080,
          height: 1920,
          durationMs: 12000,
          sizeBytes: 5 * 1024 * 1024,
        },
      ],
    }
    mocks.app.ParseWechatShareLink
      .mockResolvedValueOnce(expiredPreview)
      .mockResolvedValueOnce(unlockedInfo)

    const wrapper = mountHome()
    const accounts = useAccountsStore()
    await enterAndParse(wrapper, 'https://weixin.qq.com/sph/ExpLink01')

    expect(mocks.app.ParseWechatShareLink).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.yuanbao-login-stub').attributes('data-force-relogin')).toBe('true')

    // Simulate top-bar AccountHubModal completing Yuanbao login
    accounts.setYuanbaoStatus({
      loggedIn: true,
      hasCookie: true,
      maskedUserId: '***9999',
      chromeAvailable: true,
      chromePath: '/Applications/Google Chrome.app',
    })
    await flushPromises()

    expect(mocks.app.ParseWechatShareLink).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('免证书直下')
    expect(wrapper.text()).toContain('1080×1920')
  })
})
