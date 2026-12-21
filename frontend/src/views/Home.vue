<script setup lang="ts">
import { computed, nextTick, onDeactivated, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { NAlert, NButton, NModal, NSpin, NTooltip, useMessage } from 'naive-ui'
import {
  AppsOutline,
  ChatbubblesOutline,
  ClipboardOutline,
  CloseOutline,
  SparklesOutline,
} from '@vicons/ionicons5'
import type {
  BilibiliVideo,
  DouyinItem,
  WechatShareInfo,
  XHSItem,
  YuanbaoAccountStatus,
} from '@/types'
import { useAccountsStore } from '@/stores/accounts'
import {
  GetBilibiliVideoInfo,
  GetDouyinVideoInfo,
  GetXHSNoteInfo,
  ParseWechatShareLink,
} from '../../wailsjs/go/main/App'
import { ClipboardGetText } from '../../wailsjs/runtime/runtime'
import {
  detectLinkPlatform,
  type SupportedLinkPlatform,
} from '@/utils/platformDetector'
import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import { getErrorMessage } from '@/utils/errors'
import BilibiliResult from '@/components/platform/BilibiliResult.vue'
import DouyinResult from '@/components/platform/DouyinResult.vue'
import XiaohongshuResult from '@/components/platform/XiaohongshuResult.vue'
import WechatResult from '@/components/platform/WechatResult.vue'
import BilibiliLogin from '@/components/BilibiliLogin.vue'
import DouyinLogin from '@/components/DouyinLogin.vue'
import YuanbaoLogin from '@/components/YuanbaoLogin.vue'

defineOptions({ name: 'Home' })

const router = useRouter()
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
const wechatItem = ref<WechatShareInfo | null>(null)
const douyinResultRef = ref<InstanceType<typeof DouyinResult> | null>(null)
const douyinScanning = ref(false)

const showSupportedModal = ref(false)
const showBiliLogin = ref(false)
const showDouyinLogin = ref(false)
const showYuanbaoLogin = ref(false)

let parseRequestId = 0

const detected = computed(() => detectLinkPlatform(inputText.value))

const badgePlatform = computed<SupportedLinkPlatform | null>(
  () => detected.value.platform ?? activePlatform.value
)

// 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了评论相关命令，暂不显示「扫评论图」入口。
const showDouyinCommentAction = computed(
  () => DOUYIN_CLI_COMMENTS_ENABLED && (detected.value.platform === 'douyin' || activePlatform.value === 'douyin')
)

const hasWorkspaceContent = computed(
  () =>
    loading.value ||
    Boolean(errorText.value) ||
    Boolean(bilibiliItem.value) ||
    Boolean(douyinItem.value) ||
    Boolean(xhsItem.value) ||
    Boolean(wechatItem.value) ||
    (DOUYIN_CLI_COMMENTS_ENABLED && activePlatform.value === 'douyin')
)

const omniboxAccentClass = computed(() => {
  switch (badgePlatform.value) {
    case 'bilibili':
      return 'focus-bilibili'
    case 'douyin':
      return 'focus-douyin'
    case 'xiaohongshu':
      return 'focus-xhs'
    case 'wechat':
      return 'focus-wechat'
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
    case 'wechat':
      return 'ed-pill-wechat font-semibold'
    default:
      return ''
  }
})

function clearResults() {
  errorText.value = ''
  bilibiliItem.value = null
  douyinItem.value = null
  xhsItem.value = null
  wechatItem.value = null
  activePlatform.value = null
  parsedUrl.value = ''
}

function resetAll() {
  parseRequestId++
  inputText.value = ''
  loading.value = false
  douyinScanning.value = false
  clearResults()
}

async function pasteFromClipboard() {
  let text = ''
  try {
    text = (await ClipboardGetText()).trim()
  } catch {
    try {
      if (navigator.clipboard?.readText) {
        text = (await navigator.clipboard.readText()).trim()
      }
    } catch {
      message.warning('无法读取剪贴板，请直接在输入框中粘贴 (⌘V / Ctrl+V)')
      return
    }
  }

  if (!text) {
    message.info('剪贴板为空')
    return
  }
  inputText.value = text
  const info = detectLinkPlatform(text)
  if (info.platform) {
    await parseInput()
  }
}

async function parseInput() {
  const raw = inputText.value.trim()
  if (!raw) {
    message.warning('请先粘贴链接或分享口令')
    return
  }

  const info = detectLinkPlatform(raw)
  if (!info.platform) {
    errorText.value = '暂未识别到支持的平台链接，可点击「支持的平台」查看当前支持的链接格式。'
    message.warning('未识别到支持的平台链接')
    return
  }

  const requestId = ++parseRequestId
  loading.value = true
  douyinScanning.value = false
  errorText.value = ''
  bilibiliItem.value = null
  douyinItem.value = null
  xhsItem.value = null
  wechatItem.value = null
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
    } else if (info.platform === 'wechat') {
      const res = await ParseWechatShareLink(raw)
      if (requestId !== parseRequestId) return
      wechatItem.value = {
        ...res,
        videos: res.videos || [],
        images: res.images || [],
      }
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
  // 临时短路（有待观察）：douyin-open-cli 暂时移除了评论命令，代码保留待观察。
  if (!DOUYIN_CLI_COMMENTS_ENABLED) return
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

  parseRequestId++
  loading.value = false
  errorText.value = ''
  bilibiliItem.value = null
  xhsItem.value = null
  wechatItem.value = null
  if (parsedUrl.value !== raw) {
    douyinItem.value = null
    parsedUrl.value = raw
  }
  activePlatform.value = 'douyin'

  await nextTick()
  await douyinResultRef.value?.scanCommentImages(raw)
}

onDeactivated(() => {
  showSupportedModal.value = false
  showBiliLogin.value = false
  showDouyinLogin.value = false
  showYuanbaoLogin.value = false
})

function handleYuanbaoLogin(status: YuanbaoAccountStatus) {
  accounts.setYuanbaoStatus(status)
  showYuanbaoLogin.value = false
  if (activePlatform.value === 'wechat' && inputText.value.trim()) {
    void parseInput()
  }
}

watch(
  [() => accounts.yuanbaoLoggedIn, () => accounts.yuanbaoLoginRevision],
  ([loggedIn, revision], [prevLoggedIn, prevRevision]) => {
    const newlyLoggedIn = loggedIn && !prevLoggedIn
    const reloggedIn = loggedIn && revision !== prevRevision
    if (
      (newlyLoggedIn || reloggedIn) &&
      activePlatform.value === 'wechat' &&
      wechatItem.value?.requiresLogin &&
      !loading.value &&
      inputText.value.trim()
    ) {
      void parseInput()
    }
  }
)

function goToWechat() {
  showSupportedModal.value = false
  void router.push({ name: 'Wechat' })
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
      class="flex-shrink-0 px-6 py-4 bg-canvas border-b border-border"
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
            placeholder="粘贴链接、分享口令或 ID..."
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
            从剪贴板粘贴并解析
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
          <div class="flex items-center justify-between gap-3 flex-wrap">
            <span>{{ errorText }}</span>
            <NButton size="tiny" quaternary @click="showSupportedModal = true">
              查看支持的平台
            </NButton>
          </div>
        </NAlert>
      </div>
    </div>

    <!-- Scrollable Main Body -->
    <div class="flex-1 min-h-0 overflow-y-auto px-6 py-6">
      <!-- Minimalist Empty Hero State -->
      <div
        v-if="!hasWorkspaceContent"
        class="h-full min-h-[420px] max-w-[660px] mx-auto flex flex-col justify-center pb-14"
      >
        <h1 class="text-center text-[22px] font-semibold tracking-tight text-text-primary mb-2">
          粘贴链接，开始解析
        </h1>
        <p class="text-center text-xs text-text-secondary mb-6">
          {{
            WECHAT_YUANBAO_LINK_ENABLED
              ? '支持 B站、抖音、小红书以及微信视频号分享短链（免证书直下）'
              : '支持 B站、抖音与小红书链接与分享口令'
          }}
        </p>

        <!-- Spotlight Omnibox -->
        <div class="omnibox omnibox-hero flex items-center gap-2 pl-3.5 pr-2 py-2" :class="omniboxAccentClass">
          <span class="ed-pill flex-shrink-0" :class="platformPillClass">
            <SparklesOutline v-if="!detected.platform" class="w-3.5 h-3.5" />
            {{ detected.label }}
          </span>

          <input
            v-model="inputText"
            type="text"
            class="omnibox-input flex-1 min-w-0 bg-transparent border-0 outline-none text-[14px] text-text-primary placeholder:text-text-tertiary py-1.5"
            placeholder="粘贴链接、分享口令或 ID..."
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

        <!-- Quiet Trigger for Supported Platforms Modal -->
        <div class="flex justify-center mt-4">
          <button
            type="button"
            class="supported-btn inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-xs text-text-secondary cursor-pointer transition-colors"
            @click="showSupportedModal = true"
          >
            <AppsOutline class="w-3.5 h-3.5" />
            <span>支持的平台</span>
          </button>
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
          v-else-if="activePlatform === 'douyin' && (douyinItem || DOUYIN_CLI_COMMENTS_ENABLED)"
          ref="douyinResultRef"
          :douyin-item="douyinItem"
          :source-url="parsedUrl"
          @scanning-change="douyinScanning = $event"
        />

        <XiaohongshuResult
          v-else-if="activePlatform === 'xiaohongshu' && xhsItem"
          :xhs-item="xhsItem"
        />

        <WechatResult
          v-else-if="activePlatform === 'wechat' && wechatItem"
          :item="wechatItem"
          @request-login="showYuanbaoLogin = true"
        />
      </div>
    </div>

    <!-- Supported Platforms Modal -->
    <NModal
      v-model:show="showSupportedModal"
      preset="card"
      style="width: 520px"
      title="当前支持的解析平台"
      :mask-closable="true"
    >
      <div class="space-y-3">
        <!-- Bilibili -->
        <div class="ed-inset p-4">
          <div class="flex items-center justify-between gap-2 mb-1.5">
            <div class="flex items-center gap-2">
              <span class="ed-pill ed-pill-bilibili font-semibold">B站</span>
              <span class="text-xs font-medium text-text-primary">视频 · 番剧 · 合集 · 课堂 · 工坊</span>
            </div>
            <button
              type="button"
              class="text-xs font-medium bg-transparent border-0 p-0 cursor-pointer"
              :class="accounts.bilibiliLoggedIn ? 'text-success' : 'text-accent hover:underline'"
              @click="showSupportedModal = false; showBiliLogin = true"
            >
              {{ accounts.bilibiliUser?.isVip ? '大会员已连' : accounts.bilibiliLoggedIn ? '已登录' : '登录解锁高清' }}
            </button>
          </div>
          <p class="text-xs text-text-secondary leading-relaxed">
            支持 <code class="font-mono">BV/av</code>、<code class="font-mono">b23.tv</code> 短链、番剧（<code class="font-mono">ep/ss/md</code>）、空间合集/系列/播单、课堂课程与工坊订单打包。
          </p>
        </div>

        <!-- Douyin -->
        <div class="ed-inset p-4">
          <div class="flex items-center justify-between gap-2 mb-1.5">
            <div class="flex items-center gap-2">
              <span class="ed-pill ed-pill-douyin font-semibold">抖音</span>
              <span class="text-xs font-medium text-text-primary">
                {{ DOUYIN_CLI_COMMENTS_ENABLED ? '无水印视频 · 图集 · 评论区原图' : '无水印视频 · 图集' }}
              </span>
            </div>
            <!-- 临时短路（有待观察）：douyin-open-cli 暂时移除了评论命令，隐藏评论图授权入口 -->
            <button
              v-if="DOUYIN_CLI_COMMENTS_ENABLED"
              type="button"
              class="text-xs font-medium bg-transparent border-0 p-0 cursor-pointer"
              :class="accounts.douyinReady ? 'text-success' : 'text-accent hover:underline'"
              @click="showSupportedModal = false; showDouyinLogin = true"
            >
              {{ accounts.douyinReady ? 'CLI 评论图就绪' : '授权评论图' }}
            </button>
            <span v-else class="text-xs text-text-tertiary">免登录直连</span>
          </div>
          <p class="text-xs text-text-secondary leading-relaxed">
            <template v-if="DOUYIN_CLI_COMMENTS_ENABLED">
              支持分享口令、<code class="font-mono">v.douyin.com</code> 短链、直链与作品 ID；评论区与楼中楼无水印原图自动跳过表情包并按 SHA-256 去重。
            </template>
            <template v-else>
              支持分享口令、<code class="font-mono">v.douyin.com</code> 短链、直链与作品 ID，支持视频清晰度选择与图集局部下载。
            </template>
          </p>
        </div>

        <!-- Xiaohongshu -->
        <div class="ed-inset p-4">
          <div class="flex items-center justify-between gap-2 mb-1.5">
            <div class="flex items-center gap-2">
              <span class="ed-pill ed-pill-xhs font-semibold">小红书</span>
              <span class="text-xs font-medium text-text-primary">高清图文笔记 · 原画视频</span>
            </div>
            <span class="text-xs text-text-tertiary">免登录直连</span>
          </div>
          <p class="text-xs text-text-secondary leading-relaxed">
            支持分享口令、<code class="font-mono">xhslink.com/.cn</code> 短链与 24 位笔记 ID，支持单选图片或整篇 ZIP 保存。
          </p>
        </div>

        <!-- WeChat Channels -->
        <div class="ed-inset p-4 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <div class="flex items-center gap-2">
              <span class="ed-pill ed-pill-wechat font-semibold">微信视频号</span>
              <span class="text-xs font-medium text-text-primary">
                {{ WECHAT_YUANBAO_LINK_ENABLED ? '分享短链免证书直下 · 本地嗅探' : '本地嗅探解密' }}
              </span>
            </div>
            <button
              v-if="WECHAT_YUANBAO_LINK_ENABLED"
              type="button"
              class="text-xs font-medium bg-transparent border-0 p-0 cursor-pointer"
              :class="accounts.yuanbaoLoggedIn ? 'text-success' : 'text-accent hover:underline'"
              @click="showSupportedModal = false; showYuanbaoLogin = true"
            >
              {{ accounts.yuanbaoLoggedIn ? '元宝已连' : '登录元宝直下' }}
            </button>
          </div>
          <div class="flex items-center justify-between gap-3">
            <p class="text-xs text-text-secondary leading-relaxed">
              <template v-if="WECHAT_YUANBAO_LINK_ENABLED">
                支持直接粘贴 <code class="font-mono">weixin.qq.com/sph/...</code> 视频号分享短链免证书直下视频/图集/BGM，也可前往视频号页使用微信 PC 端本地嗅探。
              </template>
              <template v-else>
                视频号需通过微信 PC 端按需本地嗅探，点击右侧可前往视频号页面。
              </template>
            </p>
            <NButton size="small" class="flex-shrink-0" @click="goToWechat">
              前往视频号
            </NButton>
          </div>
        </div>
      </div>
    </NModal>

    <BilibiliLogin
      v-model:show="showBiliLogin"
      @login="(info) => { accounts.setBilibiliUser(info); showBiliLogin = false }"
      @logout="accounts.clearBilibili()"
    />

    <YuanbaoLogin
      v-if="WECHAT_YUANBAO_LINK_ENABLED"
      v-model:show="showYuanbaoLogin"
      :force-relogin="Boolean(wechatItem?.authExpired)"
      @login="handleYuanbaoLogin"
      @logout="accounts.clearYuanbao()"
    />

    <!-- 临时短路（有待观察）：douyin-open-cli 暂时移除了评论与用户资料命令，保留组件暂不挂载 -->
    <DouyinLogin
      v-if="DOUYIN_CLI_COMMENTS_ENABLED"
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

.omnibox.focus-wechat:focus-within {
  border-color: var(--plat-wechat);
  box-shadow: 0 0 0 3px var(--plat-wechat-soft);
}

.supported-btn {
  background: transparent;
  border: 1px solid transparent;
}

.supported-btn:hover {
  background: var(--bg-surface);
  border-color: var(--border-subtle);
  color: var(--text-primary);
}
</style>
