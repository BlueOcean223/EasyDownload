<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { NAlert, NButton, NSpin, NTooltip, useMessage } from 'naive-ui'
import {
  ChatbubblesOutline,
  ClipboardOutline,
  CloseOutline,
  SparklesOutline,
} from '@vicons/ionicons5'
import type { BilibiliVideo, DouyinItem, XHSItem } from '@/types'
import { useAccountsStore } from '@/stores/accounts'
import {
  GetBilibiliVideoInfo,
  GetDouyinVideoInfo,
  GetXHSNoteInfo,
} from '../../wailsjs/go/main/App'
import {
  detectLinkPlatform,
  type SupportedLinkPlatform,
} from '@/utils/platformDetector'
import { getErrorMessage } from '@/utils/errors'
import BilibiliResult from '@/components/platform/BilibiliResult.vue'
import DouyinResult from '@/components/platform/DouyinResult.vue'
import XiaohongshuResult from '@/components/platform/XiaohongshuResult.vue'
import BilibiliLogin from '@/components/BilibiliLogin.vue'
import DouyinLogin from '@/components/DouyinLogin.vue'

defineOptions({ name: 'Home' })

const accounts = useAccountsStore()
const message = useMessage()

const inputText = ref('')
const parsedUrl = ref('')
const loading = ref(false)
const errorText = ref('')

const activePlatform = ref<SupportedLinkPlatform | null>(null)
const bilibiliItem = ref<BilibiliVideo | null>(null)
const douyinItem = ref<DouyinItem | null>(null)
const xhsItem = ref<XHSItem | null>(null)
const douyinResultRef = ref<InstanceType<typeof DouyinResult> | null>(null)
const douyinScanning = ref(false)

const showBiliLogin = ref(false)
const showDouyinLogin = ref(false)

let parseRequestId = 0

const detected = computed(() => detectLinkPlatform(inputText.value))

const badgePlatform = computed<SupportedLinkPlatform | null>(
  () => detected.value.platform ?? activePlatform.value
)

const showDouyinCommentAction = computed(
  () => detected.value.platform === 'douyin' || activePlatform.value === 'douyin'
)

const hasWorkspaceContent = computed(
  () =>
    loading.value ||
    Boolean(errorText.value) ||
    Boolean(bilibiliItem.value) ||
    Boolean(douyinItem.value) ||
    Boolean(xhsItem.value) ||
    activePlatform.value === 'douyin'
)

const omniboxAccentClass = computed(() => {
  switch (badgePlatform.value) {
    case 'bilibili':
      return 'focus-bilibili'
    case 'douyin':
      return 'focus-douyin'
    case 'xiaohongshu':
      return 'focus-xhs'
    default:
      return ''
  }
})

const platformPillClass = computed(() => {
  switch (detected.value.platform) {
    case 'bilibili':
      return 'ed-pill-bilibili font-semibold'
    case 'douyin':
      return 'ed-pill-douyin font-semibold'
    case 'xiaohongshu':
      return 'ed-pill-xhs font-semibold'
    default:
      return ''
  }
})

function clearResults() {
  errorText.value = ''
  bilibiliItem.value = null
  douyinItem.value = null
  xhsItem.value = null
  activePlatform.value = null
  parsedUrl.value = ''
}

function resetAll() {
  parseRequestId++
  inputText.value = ''
  loading.value = false
  clearResults()
}

async function pasteFromClipboard() {
  try {
    if (!navigator.clipboard?.readText) {
      message.warning('当前环境不支持直接读取剪贴板，请使用快捷键粘贴')
      return
    }
    const text = (await navigator.clipboard.readText()).trim()
    if (!text) {
      message.info('剪贴板为空')
      return
    }
    inputText.value = text
    const info = detectLinkPlatform(text)
    if (info.platform) {
      await parseInput()
    }
  } catch {
    message.warning('无法读取剪贴板，请直接在输入框中粘贴 (⌘V / Ctrl+V)')
  }
}

async function parseInput() {
  const raw = inputText.value.trim()
  if (!raw) {
    message.warning('请先粘贴 B站、抖音或小红书链接')
    return
  }

  const info = detectLinkPlatform(raw)
  if (!info.platform) {
    errorText.value = '暂未识别到支持的平台链接，请粘贴 B站、抖音或小红书的链接、分享口令或 ID。'
    message.warning('未识别到支持的平台链接')
    return
  }

  const requestId = ++parseRequestId
  loading.value = true
  errorText.value = ''
  bilibiliItem.value = null
  douyinItem.value = null
  xhsItem.value = null
  activePlatform.value = info.platform
  parsedUrl.value = raw

  try {
    if (info.platform === 'bilibili') {
      const res = (await GetBilibiliVideoInfo(raw)) as BilibiliVideo
      if (requestId !== parseRequestId) return
      bilibiliItem.value = res
    } else if (info.platform === 'douyin') {
      const res = (await GetDouyinVideoInfo(raw)) as DouyinItem
      if (requestId !== parseRequestId) return
      douyinItem.value = res
    } else if (info.platform === 'xiaohongshu') {
      const res = (await GetXHSNoteInfo(raw)) as XHSItem
      if (requestId !== parseRequestId) return
      xhsItem.value = res
    }
  } catch (e) {
    if (requestId !== parseRequestId) return
    errorText.value = getErrorMessage(e, `解析${info.label}内容失败`)
    message.error(errorText.value)
  } finally {
    if (requestId === parseRequestId) {
      loading.value = false
    }
  }
}

async function triggerDouyinCommentScan() {
  const raw = inputText.value.trim()
  if (!raw) {
    message.warning('请输入抖音分享链接或文本')
    return
  }
  const info = detectLinkPlatform(raw)
  if (info.platform && info.platform !== 'douyin') {
    message.warning('评论区无水印原图仅支持抖音链接')
    return
  }

  errorText.value = ''
  bilibiliItem.value = null
  xhsItem.value = null
  if (parsedUrl.value !== raw) {
    douyinItem.value = null
    parsedUrl.value = raw
  }
  activePlatform.value = 'douyin'

  await nextTick()
  await douyinResultRef.value?.scanCommentImages(raw)
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter') {
    e.preventDefault()
    void parseInput()
  } else if (e.key === 'Escape' && inputText.value) {
    e.preventDefault()
    resetAll()
  }
}
</script>

<template>
  <div class="home-page h-full flex flex-col overflow-hidden">
    <!-- Compact Sticky Omnibar when content is active -->
    <div
      v-if="hasWorkspaceContent"
      class="flex-shrink-0 px-6 py-4 bg-chrome/60 border-b border-border"
    >
      <div class="max-w-[920px] mx-auto space-y-2.5">
        <div class="omnibox flex items-center gap-2 pl-3 pr-2 py-1.5" :class="omniboxAccentClass">
          <span class="ed-pill flex-shrink-0" :class="platformPillClass">
            <SparklesOutline v-if="!detected.platform" class="w-3.5 h-3.5" />
            {{ detected.label }}
          </span>

          <input
            v-model="inputText"
            type="text"
            class="omnibox-input flex-1 min-w-0 bg-transparent border-0 outline-none text-sm text-text-primary placeholder:text-text-tertiary py-1.5"
            placeholder="粘贴 B站、抖音或小红书链接 / 分享口令 / ID，回车解析..."
            @keydown="handleKeydown"
          />

          <NTooltip v-if="inputText">
            <template #trigger>
              <button
                type="button"
                class="w-7 h-7 rounded-lg flex items-center justify-center text-text-tertiary hover:text-text-primary hover:bg-surface-2 border-0 bg-transparent cursor-pointer transition-colors"
                aria-label="清空"
                @click="resetAll"
              >
                <CloseOutline class="w-4 h-4" />
              </button>
            </template>
            清空 (Esc)
          </NTooltip>

          <NTooltip v-else>
            <template #trigger>
              <button
                type="button"
                class="h-7 px-2.5 rounded-lg inline-flex items-center gap-1 text-xs text-text-secondary hover:text-text-primary hover:bg-surface-2 border-0 bg-transparent cursor-pointer transition-colors"
                @click="pasteFromClipboard"
              >
                <ClipboardOutline class="w-3.5 h-3.5" />
                粘贴
              </button>
            </template>
            从剪贴板粘贴并自动解析
          </NTooltip>

          <NButton
            v-if="showDouyinCommentAction"
            size="medium"
            :loading="douyinScanning"
            :disabled="!inputText.trim()"
            @click="triggerDouyinCommentScan"
          >
            <template #icon>
              <ChatbubblesOutline class="w-4 h-4" />
            </template>
            扫评论图
          </NButton>

          <NButton
            type="primary"
            size="medium"
            :loading="loading"
            @click="parseInput"
          >
            解析
          </NButton>
        </div>

        <NAlert v-if="errorText" type="error" :show-icon="true" :bordered="false">
          {{ errorText }}
        </NAlert>
      </div>
    </div>

    <!-- Scrollable Main Body -->
    <div class="flex-1 min-h-0 overflow-y-auto px-6 py-6">
      <!-- Empty Hero State -->
      <div
        v-if="!hasWorkspaceContent"
        class="h-full min-h-[460px] max-w-[760px] mx-auto flex flex-col justify-center pb-10"
      >
        <div class="text-center mb-7">
          <div class="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs font-medium bg-[var(--accent-soft)] text-accent mb-4">
            <SparklesOutline class="w-3.5 h-3.5" />
            聚合链接解析 · 自动识别平台
          </div>
          <h1 class="text-[26px] font-bold tracking-tight text-text-primary mb-2">
            粘贴任意分享链接，一站式解析下载
          </h1>
          <p class="text-sm text-text-secondary">
            自动识别 B站、抖音（含评论区无水印原图）与小红书，无需手动切换页面。
          </p>
        </div>

        <!-- Spotlight Omnibox -->
        <div class="omnibox omnibox-hero flex items-center gap-2 pl-3.5 pr-2 py-2 mb-3" :class="omniboxAccentClass">
          <span class="ed-pill flex-shrink-0" :class="platformPillClass">
            <SparklesOutline v-if="!detected.platform" class="w-3.5 h-3.5" />
            {{ detected.label }}
          </span>

          <input
            v-model="inputText"
            type="text"
            class="omnibox-input flex-1 min-w-0 bg-transparent border-0 outline-none text-[14px] text-text-primary placeholder:text-text-tertiary py-1.5"
            placeholder="粘贴链接、分享口令、BV号、抖音作品ID 或 小红书笔记ID..."
            @keydown="handleKeydown"
          />

          <button
            v-if="!inputText"
            type="button"
            class="h-8 px-2.5 rounded-lg inline-flex items-center gap-1 text-xs font-medium text-text-secondary hover:text-text-primary hover:bg-surface-2 border-0 bg-transparent cursor-pointer transition-colors"
            @click="pasteFromClipboard"
          >
            <ClipboardOutline class="w-3.5 h-3.5" />
            粘贴
          </button>

          <button
            v-else
            type="button"
            class="w-7 h-7 rounded-lg flex items-center justify-center text-text-tertiary hover:text-text-primary hover:bg-surface-2 border-0 bg-transparent cursor-pointer transition-colors"
            aria-label="清空"
            @click="resetAll"
          >
            <CloseOutline class="w-4 h-4" />
          </button>

          <NButton
            v-if="showDouyinCommentAction"
            size="medium"
            :loading="douyinScanning"
            @click="triggerDouyinCommentScan"
          >
            <template #icon>
              <ChatbubblesOutline class="w-4 h-4" />
            </template>
            扫评论图
          </NButton>

          <NButton
            type="primary"
            size="medium"
            :loading="loading"
            @click="parseInput"
          >
            解析
          </NButton>
        </div>

        <div class="text-center text-xs text-text-tertiary mb-9">
          {{ detected.hint }} · 按 <kbd class="kbd-chip">Enter</kbd> 快速解析
        </div>

        <!-- Platform Capability Cards -->
        <div class="grid grid-cols-1 sm:grid-cols-3 gap-3.5">
          <div class="ed-card p-4 flex flex-col justify-between gap-3">
            <div>
              <div class="flex items-center justify-between gap-2 mb-2.5">
                <span class="ed-pill ed-pill-bilibili font-semibold">B站</span>
                <button
                  type="button"
                  class="text-[11px] font-medium bg-transparent border-0 p-0 cursor-pointer transition-colors"
                  :class="accounts.bilibiliLoggedIn ? 'text-success' : 'text-text-tertiary hover:text-text-primary'"
                  @click="showBiliLogin = true"
                >
                  {{ accounts.bilibiliUser?.isVip ? '大会员已连' : accounts.bilibiliLoggedIn ? '已登录' : '登录解锁高清 →' }}
                </button>
              </div>
              <div class="text-[13px] font-semibold text-text-primary mb-1">视频 · 番剧 · 合集 · 工坊</div>
              <p class="text-xs text-text-secondary leading-relaxed">
                支持 BV/av、b23 短链、多 P 选集、课堂课程与工坊订单打包。
              </p>
            </div>
          </div>

          <div class="ed-card p-4 flex flex-col justify-between gap-3">
            <div>
              <div class="flex items-center justify-between gap-2 mb-2.5">
                <span class="ed-pill ed-pill-douyin font-semibold">抖音</span>
                <button
                  type="button"
                  class="text-[11px] font-medium bg-transparent border-0 p-0 cursor-pointer transition-colors"
                  :class="accounts.douyinReady ? 'text-success' : 'text-text-tertiary hover:text-text-primary'"
                  @click="showDouyinLogin = true"
                >
                  {{ accounts.douyinReady ? '评论图就绪' : '授权评论图 →' }}
                </button>
              </div>
              <div class="text-[13px] font-semibold text-text-primary mb-1">无水印视频 · 图集 · 评论原图</div>
              <p class="text-xs text-text-secondary leading-relaxed">
                复用官方 douyin-open-cli 抓取评论区与楼中楼原图，自动去重跳过表情包。
              </p>
            </div>
          </div>

          <div class="ed-card p-4 flex flex-col justify-between gap-3">
            <div>
              <div class="flex items-center justify-between gap-2 mb-2.5">
                <span class="ed-pill ed-pill-xhs font-semibold">小红书</span>
                <span class="text-[11px] font-medium text-text-tertiary">免登录直连</span>
              </div>
              <div class="text-[13px] font-semibold text-text-primary mb-1">高清图文笔记 · 原画视频</div>
              <p class="text-xs text-text-secondary leading-relaxed">
                自动提取分享口令与 xhslink 短链，支持单选原图或整篇 ZIP 保存。
              </p>
            </div>
          </div>
        </div>
      </div>

      <!-- Loading State -->
      <div
        v-else-if="loading"
        class="h-full min-h-[320px] flex flex-col items-center justify-center gap-3 text-text-secondary"
      >
        <NSpin size="large" />
        <p class="text-xs">正在解析{{ detected.platform ? detected.label : '' }}资源信息...</p>
      </div>

      <!-- Platform-Specialized Result Workspace -->
      <div v-else class="max-w-[920px] mx-auto pb-8">
        <BilibiliResult
          v-if="activePlatform === 'bilibili' && bilibiliItem"
          :video-info="bilibiliItem"
          :source-url="parsedUrl"
          @update:video-info="bilibiliItem = $event"
          @request-reparse="parseInput"
        />

        <DouyinResult
          v-else-if="activePlatform === 'douyin'"
          ref="douyinResultRef"
          :douyin-item="douyinItem"
          :source-url="parsedUrl"
          @scanning-change="douyinScanning = $event"
        />

        <XiaohongshuResult
          v-else-if="activePlatform === 'xiaohongshu' && xhsItem"
          :xhs-item="xhsItem"
        />
      </div>
    </div>

    <BilibiliLogin
      v-model:show="showBiliLogin"
      @login="(info) => { accounts.setBilibiliUser(info); showBiliLogin = false }"
      @logout="accounts.clearBilibili()"
    />

    <DouyinLogin
      v-model:show="showDouyinLogin"
      @login="(status) => { accounts.setDouyinStatus(status); showDouyinLogin = false }"
      @logout="accounts.clearDouyinAuth()"
    />
  </div>
</template>

<style scoped>
.omnibox {
  background-color: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: 13px;
  box-shadow: var(--shadow-card);
  transition: border-color 0.16s ease, box-shadow 0.16s ease;
}

.omnibox-hero {
  border-radius: 15px;
}

.omnibox:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--accent-soft);
}

.omnibox.focus-bilibili:focus-within {
  border-color: var(--plat-bilibili);
  box-shadow: 0 0 0 3px var(--plat-bilibili-soft);
}

.omnibox.focus-douyin:focus-within {
  border-color: var(--plat-douyin);
  box-shadow: 0 0 0 3px var(--plat-douyin-soft);
}

.omnibox.focus-xhs:focus-within {
  border-color: var(--plat-xhs);
  box-shadow: 0 0 0 3px var(--plat-xhs-soft);
}

.kbd-chip {
  display: inline-block;
  padding: 1px 5px;
  font-size: 11px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  background: var(--bg-surface-2);
  border: 1px solid var(--border-default);
  border-radius: 5px;
  color: var(--text-secondary);
}
</style>
