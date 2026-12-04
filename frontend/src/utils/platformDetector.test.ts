import { describe, expect, it } from 'vitest'
import { detectLinkPlatform } from './platformDetector'

describe('detectLinkPlatform', () => {
  it('detects Bilibili URLs, short links, gongfang orders, and bare identifiers', () => {
    expect(detectLinkPlatform('https://www.bilibili.com/video/BV1xx411c7mD').platform).toBe('bilibili')
    expect(detectLinkPlatform('https://b23.tv/abc1234').platform).toBe('bilibili')
    expect(detectLinkPlatform('https://gf.bilibili.com/order/hyg-download/9001').platform).toBe('bilibili')
    expect(detectLinkPlatform('【分享】https://www.bilibili.com/cheese/play/ep200 快来一起看').platform).toBe('bilibili')
    expect(detectLinkPlatform('BV1xx411c7mD').platform).toBe('bilibili')
    expect(detectLinkPlatform('av170001').platform).toBe('bilibili')
    expect(detectLinkPlatform('ep824912').platform).toBe('bilibili')
    expect(detectLinkPlatform('ss12345').platform).toBe('bilibili')
  })

  it('detects Douyin share texts, short links, direct URLs, and bare aweme IDs', () => {
    expect(detectLinkPlatform('7.65 Ohm:/e 点击打开 https://v.douyin.com/AF0wad5ffVs/ 复制此链接').platform).toBe('douyin')
    expect(detectLinkPlatform('https://www.douyin.com/video/7706837708078108415').platform).toBe('douyin')
    expect(detectLinkPlatform('https://www.iesdouyin.com/share/slides/7706837708078108415/').platform).toBe('douyin')
    expect(detectLinkPlatform('7706837708078108415').platform).toBe('douyin')
  })

  it('detects Xiaohongshu links, short links, and 24-hex note IDs', () => {
    expect(detectLinkPlatform('快看这篇笔记 http://xhslink.com/a/kY9xQ2mZ').platform).toBe('xiaohongshu')
    expect(detectLinkPlatform('https://www.xiaohongshu.com/explore/66a9f1c2000000001e034b92').platform).toBe('xiaohongshu')
    expect(detectLinkPlatform('66a9f1c2000000001e034b92').platform).toBe('xiaohongshu')
  })

  it('returns null platform for empty or unsupported inputs', () => {
    expect(detectLinkPlatform('').platform).toBeNull()
    expect(detectLinkPlatform('   ').platform).toBeNull()
    expect(detectLinkPlatform('https://example.com/hello').platform).toBeNull()
  })
})
