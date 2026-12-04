// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import DouyinView from './Douyin.vue'
import type { DouyinCLIStatus, DouyinCommentScanResult } from '@/types'

const mocks = vi.hoisted(() => {
  const listeners = new Map<string, Array<(...args: any[]) => void>>()
  return {
    listeners,
    message: {
      info: vi.fn(),
      warning: vi.fn(),
      success: vi.fn(),
      error: vi.fn()
    },
    app: {
      GetDouyinVideoInfo: vi.fn(),
      DownloadDouyinVideo: vi.fn(),
      DownloadDouyinAlbumPartial: vi.fn(),
      GetDouyinCLIStatus: vi.fn(),
      ScanDouyinCommentImages: vi.fn(),
      CancelDouyinCommentScan: vi.fn(),
      DownloadDouyinCommentImages: vi.fn()
    },
    runtime: {
      EventsOn: vi.fn((eventName: string, callback: (...args: any[]) => void) => {
        const list = listeners.get(eventName) ?? []
        list.push(callback)
        listeners.set(eventName, list)
        return vi.fn()
      })
    }
  }
})

vi.mock('../../wailsjs/go/main/App', () => mocks.app)
vi.mock('../../wailsjs/runtime/runtime', () => mocks.runtime)

vi.mock('naive-ui', async () => {
  const actual = await vi.importActual<typeof import('naive-ui')>('naive-ui')
  return {
    ...actual,
    useMessage: () => mocks.message
  }
})

const DouyinLoginStub = defineComponent({
  name: 'DouyinLogin',
  props: ['show'],
  emits: ['update:show', 'login', 'logout'],
  setup(props) {
    return () => h('div', { class: 'douyin-login-stub', 'data-show': String(props.show) })
  }
})

const ImageSelectorStub = defineComponent({
  name: 'ImageSelector',
  props: ['show', 'images', 'title'],
  emits: ['update:show', 'select'],
  setup(props, { emit }) {
    return () => h('div', {
      class: 'image-selector-stub',
      'data-show': String(props.show),
      'data-count': String((props.images || []).length)
    }, [
      h('button', {
        class: 'trigger-select-comment-image',
        onClick: () => emit('select', [0])
      }, 'select-first')
    ])
  }
})

function mountDouyin() {
  setActivePinia(createPinia())
  return mount(DouyinView, {
    global: {
      stubs: {
        ProxiedImage: true,
        LazyImageGrid: true,
        ImagePreviewModal: true,
        ImageSelector: ImageSelectorStub,
        DouyinLogin: DouyinLoginStub
      }
    }
  })
}

describe('Douyin.vue comment watermark-free images', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.listeners.clear()
    mocks.app.DownloadDouyinCommentImages.mockResolvedValue('douyin_comments_task_1')
  })

  it('opens DouyinLogin modal when CLI is not authorized before scanning comments', async () => {
    const notReady: DouyinCLIStatus = {
      cliAvailable: true,
      loggedIn: false,
      commentsReady: false
    }
    mocks.app.GetDouyinCLIStatus.mockResolvedValue(notReady)

    const wrapper = mountDouyin()
    await flushPromises()

    const input = wrapper.find('input')
    await input.setValue('https://v.douyin.com/AF0wad5ffVs/')
    const scanBtn = wrapper.findAll('button').find(b => b.text().includes('扫评论区图'))
    expect(scanBtn).toBeDefined()
    await scanBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.ScanDouyinCommentImages).not.toHaveBeenCalled()
    expect(wrapper.find('.douyin-login-stub').attributes('data-show')).toBe('true')
  })

  it('scans comment images and queues deduplicated ZIP download', async () => {
    const ready: DouyinCLIStatus = {
      cliAvailable: true,
      cliPath: '/usr/local/bin/douyin-open-cli',
      loggedIn: true,
      commentsReady: true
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
          Height: 2880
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
          Height: 2622
        }
      ],
      warnings: []
    }
    mocks.app.GetDouyinCLIStatus.mockResolvedValue(ready)
    mocks.app.ScanDouyinCommentImages.mockResolvedValue(scanResult)

    const wrapper = mountDouyin()
    await flushPromises()

    await wrapper.find('input').setValue('7706837708078108415')
    const scanBtn = wrapper.findAll('button').find(b => b.text().includes('扫评论区图'))
    await scanBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.ScanDouyinCommentImages).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('2 张')
    expect(wrapper.text()).toContain('妹妹.')
    expect(wrapper.text()).toContain('2160×2880')

    const downloadAllBtn = wrapper.findAll('button').find(b => b.text().includes('下载全部 (ZIP)'))
    expect(downloadAllBtn).toBeDefined()
    await downloadAllBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.DownloadDouyinCommentImages).toHaveBeenCalledWith('dyc_1234', [], true)
    expect(mocks.message.success).toHaveBeenCalled()
  })
})
