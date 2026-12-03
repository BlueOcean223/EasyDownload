// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import BilibiliView from './Bilibili.vue'
import type { BilibiliVideo } from '@/types'

const mocks = vi.hoisted(() => ({
  message: {
    info: vi.fn(),
    warning: vi.fn(),
    success: vi.fn(),
    error: vi.fn()
  },
  app: {
    GetBilibiliVideoInfo: vi.fn(),
    GetBilibiliVideoInfoWithAllParts: vi.fn(),
    DownloadBilibiliVideo: vi.fn(),
    DownloadBilibiliPart: vi.fn(),
    GetBilibiliUserInfo: vi.fn(),
    HasBilibiliSessData: vi.fn()
  }
}))

vi.mock('../../wailsjs/go/main/App', () => mocks.app)

vi.mock('naive-ui', async () => {
  const actual = await vi.importActual<typeof import('naive-ui')>('naive-ui')
  return {
    ...actual,
    useMessage: () => mocks.message
  }
})

const PartSelectorStub = defineComponent({
  name: 'PartSelector',
  props: ['show', 'parts', 'videoTitle', 'streams', 'isBangumi', 'contentType', 'currentPartIndex', 'selectedQuality'],
  emits: ['update:show', 'update:selectedQuality', 'select'],
  setup(props, { emit }) {
    return () => h('div', {
      class: 'part-selector-stub',
      'data-show': String(props.show),
      'data-content-type': props.contentType ?? '',
      'data-count': String((props.parts || []).length)
    }, [
      h('button', {
        class: 'trigger-select-part',
        onClick: () => emit('select', [1])
      }, 'select-part-1')
    ])
  }
})

function mountBilibili() {
  setActivePinia(createPinia())
  return mount(BilibiliView, {
    global: {
      stubs: {
        PartSelector: PartSelectorStub,
        ProxiedImage: true,
        BilibiliLogin: true
      }
    }
  })
}

async function parseInput(wrapper: ReturnType<typeof mountBilibili>, rawUrl: string) {
  const input = wrapper.find('input')
  await input.setValue(rawUrl)
  const parseBtn = wrapper.findAll('button').find(b => b.text().trim() === '解析')
  expect(parseBtn).toBeDefined()
  await parseBtn!.trigger('click')
  await flushPromises()
}

describe('Bilibili.vue extended content types', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mocks.app.HasBilibiliSessData.mockResolvedValue(false)
    mocks.app.DownloadBilibiliVideo.mockResolvedValue('task-1')
    mocks.app.DownloadBilibiliPart.mockResolvedValue('task-2')
  })

  it('supports gongfang order archive download and single-file selection without quality', async () => {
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
        { cid: 0, page: 2, partName: 'track.mp3', duration: 0, fileId: '1002', fileExt: 'mp3', badge: 'MP3' }
      ]
    }
    mocks.app.GetBilibiliVideoInfo.mockResolvedValue(gongfang)

    const wrapper = mountBilibili()
    await flushPromises()
    await parseInput(wrapper, 'https://gf.bilibili.com/order/hyg-download/9001')

    expect(wrapper.text()).toContain('工坊')
    expect(wrapper.text()).toContain('打包下载全部 (ZIP)')
    expect(wrapper.text()).not.toContain('暂无可用清晰度')

    const downloadAllBtn = wrapper.findAll('button').find(b => b.text().includes('打包下载全部 (ZIP)'))
    expect(downloadAllBtn).toBeDefined()
    await downloadAllBtn!.trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadBilibiliVideo).toHaveBeenCalledWith('https://gf.bilibili.com/order/hyg-download/9001', 0)

    const expandBtn = wrapper.findAll('button').find(b => b.text().includes('选择文件下载'))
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

  it('keeps collection and cheese lazy when expanding items and preserves auto quality fallback', async () => {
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
        { cid: 0, page: 2, partName: '第2课', duration: 120, epId: 200, badge: '付费' }
      ]
    }
    mocks.app.GetBilibiliVideoInfo.mockResolvedValue(cheese)

    const wrapper = mountBilibili()
    await flushPromises()
    await parseInput(wrapper, 'https://www.bilibili.com/cheese/play/ep200')

    expect(wrapper.text()).toContain('课堂')
    expect(wrapper.text()).toContain('下载当前课时')
    expect(wrapper.text()).toContain('展开全部 2 课')
    expect(wrapper.text()).toContain('暂无可用清晰度')

    const expandBtn = wrapper.findAll('button').find(b => b.text().includes('展开全部 2 课'))
    expect(expandBtn).toBeDefined()
    await expandBtn!.trigger('click')
    await flushPromises()

    expect(mocks.app.GetBilibiliVideoInfoWithAllParts).not.toHaveBeenCalled()
    expect(wrapper.find('.part-selector-stub').attributes('data-content-type')).toBe('cheese')

    await wrapper.find('.trigger-select-part').trigger('click')
    await flushPromises()
    expect(mocks.app.DownloadBilibiliPart).toHaveBeenCalledWith('https://www.bilibili.com/cheese/play/ep200', 1, 127)
  })
})
