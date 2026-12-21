import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'

export type SupportedLinkPlatform = 'bilibili' | 'douyin' | 'xiaohongshu' | 'wechat'

export interface PlatformDetection {
  platform: SupportedLinkPlatform | null
  label: string
  hint: string
}

const URL_EXTRACT_RE = /https?:\/\/[^\s<>'"`，。；、）)】]+/gi
const BILI_HOST_RE = /(?:^|\.)(?:bilibili\.com|b23\.tv)$/i
const DOUYIN_HOST_RE = /(?:^|\.)(?:douyin\.com|iesdouyin\.com)$/i
const XHS_HOST_RE = /(?:^|\.)(?:xiaohongshu\.com|xhslink\.com|xhslink\.cn)$/i

const BILI_BARE_ID_RE = /^(?:BV[a-zA-Z0-9]{6,}|av\d+|ep\d+|ss\d+|md\d+)$/i
const BILI_INLINE_BV_RE = /\bBV[a-zA-Z0-9]{10}\b/
const DOUYIN_BARE_ID_RE = /^[0-9]{10,30}$/
const XHS_BARE_ID_RE = /^[0-9a-f]{24}$/i
const WECHAT_SPH_PATH_RE = /^\/sph\/([A-Za-z0-9_-]{4,128})\/?$/i
const WECHAT_PREVIEW_PATH_RE = /^\/finder-preview\/pages\/sph\/?$/i
const WECHAT_SHORT_ID_RE = /^[A-Za-z0-9_-]{4,128}$/
const WECHAT_BARE_SPH_RE = /(?:^|[^a-z0-9.-])weixin\.qq\.com\/sph\/[A-Za-z0-9_-]{4,128}/i
const WECHAT_BARE_PREVIEW_RE = /(?:^|[^a-z0-9.-])channels\.weixin\.qq\.com\/finder-preview\/pages\/sph(?:\?[^\s]*\bid=[A-Za-z0-9_-]{4,128}|$)/i

function extractUrls(raw: string): string[] {
  const matches = raw.match(URL_EXTRACT_RE) || []
  return matches.map((candidate) =>
    candidate.replace(/^[\s"'<>[\]{}()（）,，.。!！?？;；:：【]+|[\s"'<>[\]{}()（）,，.。!！?？;；:：】]+$/g, '')
  )
}

function isWechatShareUrl(rawCandidate: string): boolean {
  if (!WECHAT_YUANBAO_LINK_ENABLED) return false
  const asciiPart = rawCandidate
    .replace(/[^\x20-\x7e].*$/, '')
    .replace(/[.,!?;:'"`>~)\]}]+$/, '')
  try {
    const parsed = new URL(asciiPart)
    const host = parsed.hostname.trim().toLowerCase()
    if (host === 'weixin.qq.com') {
      return WECHAT_SPH_PATH_RE.test(parsed.pathname)
    }
    if (host === 'channels.weixin.qq.com' && WECHAT_PREVIEW_PATH_RE.test(parsed.pathname)) {
      const id = parsed.searchParams.get('id')?.trim() || ''
      return WECHAT_SHORT_ID_RE.test(id)
    }
  } catch {
    return false
  }
  return false
}

function classifyHostname(hostname: string): SupportedLinkPlatform | null {
  const host = hostname.trim().toLowerCase()
  if (!host) return null
  if (BILI_HOST_RE.test(host)) return 'bilibili'
  if (DOUYIN_HOST_RE.test(host)) return 'douyin'
  if (XHS_HOST_RE.test(host)) return 'xiaohongshu'
  return null
}

export function detectLinkPlatform(rawInput: string): PlatformDetection {
  const trimmed = rawInput.trim()
  if (!trimmed) {
    const platforms = DOUYIN_CLI_COMMENTS_ENABLED
      ? WECHAT_YUANBAO_LINK_ENABLED
        ? 'B站、抖音（含评论区原图）、小红书、视频号'
        : 'B站、抖音（含评论区原图）、小红书'
      : WECHAT_YUANBAO_LINK_ENABLED
        ? 'B站、抖音、小红书、视频号'
        : 'B站、抖音、小红书'
    return {
      platform: null,
      label: '自动识别',
      hint: `支持 ${platforms}链接与分享口令`,
    }
  }

  // 1. Inspect explicit URLs embedded in share text or direct links first
  for (const candidate of extractUrls(trimmed)) {
    if (isWechatShareUrl(candidate)) {
      return describePlatform('wechat')
    }
    try {
      const parsed = new URL(candidate)
      const matched = classifyHostname(parsed.hostname)
      if (matched) {
        return describePlatform(matched)
      }
    } catch {
      // Ignore malformed URL fragment and keep inspecting
    }
  }

  // 2. Match bare identifiers mirroring backend parsers
  if (BILI_BARE_ID_RE.test(trimmed)) {
    return describePlatform('bilibili')
  }
  if (DOUYIN_BARE_ID_RE.test(trimmed)) {
    return describePlatform('douyin')
  }
  if (XHS_BARE_ID_RE.test(trimmed)) {
    return describePlatform('xiaohongshu')
  }

  // 3. Fallback heuristics for bare hostnames without scheme or share text with BV ID
  const lower = trimmed.toLowerCase()
  if (
    WECHAT_YUANBAO_LINK_ENABLED &&
    (WECHAT_BARE_SPH_RE.test(trimmed) || WECHAT_BARE_PREVIEW_RE.test(trimmed))
  ) {
    return describePlatform('wechat')
  }
  if (lower.includes('bilibili.com') || lower.includes('b23.tv') || BILI_INLINE_BV_RE.test(trimmed)) {
    return describePlatform('bilibili')
  }
  if (lower.includes('douyin.com') || lower.includes('iesdouyin.com')) {
    return describePlatform('douyin')
  }
  if (lower.includes('xiaohongshu.com') || lower.includes('xhslink.com') || lower.includes('xhslink.cn')) {
    return describePlatform('xiaohongshu')
  }

  return {
    platform: null,
    label: '未识别',
    hint: WECHAT_YUANBAO_LINK_ENABLED
      ? '未能识别该链接所属平台，请检查是否包含 B站、抖音、小红书或视频号分享链接/ID'
      : '未能识别该链接所属平台，请检查是否包含 B站、抖音或小红书链接/ID',
  }
}

export function describePlatform(platform: SupportedLinkPlatform): PlatformDetection {
  switch (platform) {
    case 'bilibili':
      return {
        platform: 'bilibili',
        label: 'B站',
        hint: '支持视频/多P、b23短链、番剧、合集/播单、课堂与工坊订单',
      }
    case 'douyin':
      return {
        platform: 'douyin',
        label: '抖音',
        hint: DOUYIN_CLI_COMMENTS_ENABLED
          ? '支持分享口令、短链、视频/图集与评论区无水印原图'
          : '支持分享口令、短链与视频/图集下载',
      }
    case 'xiaohongshu':
      return {
        platform: 'xiaohongshu',
        label: '小红书',
        hint: '支持分享口令、xhslink短链、高清图文与视频笔记',
      }
    case 'wechat':
      return {
        platform: 'wechat',
        label: '视频号',
        hint: '支持视频号分享短链 (weixin.qq.com/sph/...)，免证书直下视频/图集/BGM',
      }
  }
}
