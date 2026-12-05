<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NEmpty,
  NProgress,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useMessage,
} from 'naive-ui'
import {
  ChatbubblesOutline,
  CloseCircleOutline,
  CloudDownloadOutline,
  ImagesOutline,
  ListOutline,
  LogInOutline,
  LogoTiktok,
  PersonOutline,
  PlayCircleOutline,
  SearchOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import type {
  DouyinCLIStatus,
  DouyinCommentImage,
  DouyinCommentScanMode,
  DouyinCommentScanProgress,
  DouyinCommentScanResult,
  DouyinImage,
  DouyinItem,
} from '@/types'
import { useAccountsStore } from '@/stores/accounts'
import {
  CancelDouyinCommentScan,
  DownloadDouyinAlbumPartial,
  DownloadDouyinCommentImages,
  DownloadDouyinVideo,
  ScanDouyinCommentImages,
} from '../../../wailsjs/go/main/App'
import { douyin as douyinModels } from '../../../wailsjs/go/models'
import { EventsOn } from '../../../wailsjs/runtime/runtime'
import DouyinLogin from '@/components/DouyinLogin.vue'
import ImagePreviewModal from '@/components/ImagePreviewModal.vue'
import ImageSelector from '@/components/ImageSelector.vue'
import LazyImageGrid from '@/components/LazyImageGrid.vue'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { DOUYIN_CLI_COMMENTS_ENABLED } from '@/utils/features'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  douyinItem: DouyinItem | null
  sourceUrl: string
}>()

const emit = defineEmits<{
  (e: 'scanning-change', value: boolean): void
}>()

const accounts = useAccountsStore()
const message = useMessage()

const downloading = ref(false)
const downloadingPartial = ref(false)
const showImageSelector = ref(false)
const showPreview = ref(false)
const previewStartIndex = ref(0)
const selectedQuality = ref<string | null>(null)

// Comment scan state
const showLoginModal = ref(false)
const commentMode = ref<DouyinCommentScanMode>('smart')
const commentAuthorOnly = ref(false)
const commentDedupe = ref(true)
const scanningComments = ref(false)
const downloadingComments = ref(false)
const commentError = ref('')
const commentResult = ref<DouyinCommentScanResult | null>(null)
const commentProgress = ref<DouyinCommentScanProgress | null>(null)
const showCommentSelector = ref(false)
const showCommentPreview = ref(false)
const commentPreviewIndex = ref(0)

let unsubscribeCommentProgress: (() => void) | null = null
let scanRequestId = 0

const commentModeOptions: { label: string; value: DouyinCommentScanMode }[] = [
  { label: '智能楼中楼（推荐）', value: 'smart' },
  { label: '仅一级评论（极速）', value: 'top' },
  { label: '全量楼中楼（较慢）', value: 'all' },
]

const isVideo = computed(() => props.douyinItem?.Type === 'video')
const isAlbum = computed(() => props.douyinItem?.Type === 'album')

const qualityOptions = computed<{ label: string; value: string }[]>(() => {
  if (!props.douyinItem || props.douyinItem.Type !== 'video') return []
  return (props.douyinItem.Streams || []).map((s) => ({
    label: `${s.QualityName} (${s.Width}×${s.Height})`,
    value: s.QualityKey,
  }))
})

watch(
  () => props.douyinItem,
  (item) => {
    if (item && item.Type === 'video') {
      selectedQuality.value = item.Streams?.[0]?.QualityKey || null
    } else {
      selectedQuality.value = null
    }
  },
  { immediate: true }
)

watch(
  () => props.sourceUrl,
  (next, prev) => {
    if (prev && next !== prev) {
      scanRequestId++
      if (scanningComments.value) {
        scanningComments.value = false
        void CancelDouyinCommentScan()
      }
      commentResult.value = null
      commentError.value = ''
      commentProgress.value = null
      showImageSelector.value = false
      showPreview.value = false
      showCommentSelector.value = false
      showCommentPreview.value = false
    }
  }
)

watch(scanningComments, (val) => {
  emit('scanning-change', val)
})

const canDownload = computed(() => {
  if (!props.douyinItem) return false
  return isVideo.value ? Boolean(selectedQuality.value) : true
})

const albumStats = computed(() => {
  const items = props.douyinItem?.Images || []
  const videoCount = items.filter((i) => Boolean(i.VideoURL)).length
  return {
    total: items.length,
    video: videoCount,
    image: items.length - videoCount,
  }
})

const albumSummary = computed(() => {
  const { total, video, image } = albumStats.value
  if (total === 0) return ''
  if (video > 0 && image === 0) return `${total} 个视频`
  if (video > 0 && image > 0) return `${total} 个媒体 (${video} 视频 / ${image} 图片)`
  return `${total} 张图片`
})

const albumPreviewTitle = computed(() =>
  albumStats.value.video > 0 ? '媒体预览' : '图片预览'
)

const selectedStreamSize = computed(() => {
  if (!props.douyinItem || !selectedQuality.value) return null
  const stream = (props.douyinItem.Streams || []).find(
    (s) => s.QualityKey === selectedQuality.value
  )
  return stream?.Size || null
})

const commentPreviewImages = computed<DouyinImage[]>(() =>
  (commentResult.value?.images || []).map((img) => ({
    URL: img.URL,
    Width: img.Width,
    Height: img.Height,
  }))
)

const commentSelectorImages = computed<DouyinImage[]>(() =>
  (commentResult.value?.images || []).map((img) => ({
    URL: img.thumbUrl || img.URL,
    Width: img.Width,
    Height: img.Height,
  }))
)

const commentScanPercent = computed(() => {
  const p = commentProgress.value
  if (!p) return 0
  if (p.stage === 'done') return 100
  if (p.stage === 'replies' && p.repliesTotal > 0) {
    return Math.min(99, Math.round(20 + (p.repliesDone / p.repliesTotal) * 79))
  }
  if (p.totalHint > 0) {
    return Math.min(20, Math.round((p.topScanned / p.totalHint) * 20))
  }
  return 10
})

const commentScanStatusText = computed(() => {
  const p = commentProgress.value
  if (!p) return '正在准备扫描评论区...'
  if (p.stage === 'top_comments') {
    return `正在扫描一级评论：已获取 ${p.topScanned} 条${p.totalHint > 0 ? `（总评论约 ${p.totalHint} 条）` : ''}`
  }
  if (p.stage === 'replies') {
    return `正在扫描楼中楼回复：${p.repliesDone} / ${p.repliesTotal} · 已发现 ${p.imagesFound} 张原图`
  }
  return `扫描完成，共发现 ${p.imagesFound} 张无水印原图`
})

onMounted(() => {
  // 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了评论与用户资料命令，
  // 暂停订阅评论扫描进度事件与探测 CLI 状态；保留全部实现代码待观察。
  if (!DOUYIN_CLI_COMMENTS_ENABLED) return
  unsubscribeCommentProgress = EventsOn(
    'douyin:comments:progress',
    (progress: DouyinCommentScanProgress) => {
      if (scanningComments.value && progress) {
        commentProgress.value = progress
      }
    }
  )
  if (!accounts.douyinStatus) {
    void accounts.refreshDouyin()
  }
})

onBeforeUnmount(() => {
  scanRequestId++
  if (unsubscribeCommentProgress) {
    unsubscribeCommentProgress()
    unsubscribeCommentProgress = null
  }
  if (scanningComments.value) {
    scanningComments.value = false
    emit('scanning-change', false)
    void CancelDouyinCommentScan()
  }
})

function formatFileSize(bytes?: number | null) {
  if (!bytes || bytes <= 0) return ''
  const units = ['B', 'KB', 'MB', 'GB']
  let unitIndex = 0
  let size = bytes
  while (size >= 1024 && unitIndex < units.length - 1) {
    size /= 1024
    unitIndex++
  }
  return `≈ ${size.toFixed(1)} ${units[unitIndex]}`
}

function formatDuration(seconds: number) {
  const mins = Math.floor(seconds / 60)
  const secs = seconds % 60
  return `${mins}:${secs.toString().padStart(2, '0')}`
}

function commentDimensions(img: DouyinCommentImage) {
  if (img.Width > 0 && img.Height > 0) {
    return `${img.Width}×${img.Height}`
  }
  return ''
}

async function downloadDouyin() {
  if (!props.douyinItem) return
  const qualityKey = isVideo.value ? selectedQuality.value || '' : ''
  if (isVideo.value && !qualityKey) {
    message.warning('请选择清晰度')
    return
  }

  downloading.value = true
  try {
    await DownloadDouyinVideo(props.sourceUrl, qualityKey)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value = false
  }
}

async function downloadPartialAlbum(indices: number[]) {
  if (!props.douyinItem || indices.length === 0) return
  downloadingPartial.value = true
  try {
    await DownloadDouyinAlbumPartial(props.sourceUrl, indices)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloadingPartial.value = false
  }
}

async function scanCommentImages(overrideUrl?: string) {
  // 临时短路（有待观察）：douyin-open-cli 暂时移除了评论命令，代码保留待观察。
  if (!DOUYIN_CLI_COMMENTS_ENABLED) return
  const targetUrl = (overrideUrl ?? props.sourceUrl).trim()
  if (!targetUrl) {
    message.warning('请输入抖音分享链接或文本')
    return
  }

  const reqId = ++scanRequestId
  const latestStatus = await accounts.refreshDouyin()
  if (reqId !== scanRequestId) return
  if (!latestStatus?.cliAvailable || !latestStatus?.commentsReady) {
    showLoginModal.value = true
    return
  }

  scanningComments.value = true
  commentError.value = ''
  commentResult.value = null
  commentProgress.value = {
    scanId: '',
    stage: 'top_comments',
    topScanned: 0,
    totalHint: 0,
    repliesDone: 0,
    repliesTotal: 0,
    imagesFound: 0,
  }

  try {
    const opts = douyinModels.CommentScanOptions.createFrom({
      mode: commentMode.value,
      authorOnly: commentAuthorOnly.value,
    })
    const result = await ScanDouyinCommentImages(targetUrl, opts)
    if (reqId !== scanRequestId) return
    commentResult.value = {
      ...result,
      images: result.images || [],
      warnings: result.warnings || [],
    }
    if (!result.images || result.images.length === 0) {
      message.info('扫描完成，评论区暂未发现图片')
    } else {
      message.success(`扫描完成，发现 ${result.images.length} 张无水印原图`)
    }
  } catch (e) {
    if (reqId !== scanRequestId) return
    const errMsg = getErrorMessage(e, '扫描评论区图片失败')
    if (errMsg.includes('context canceled')) {
      message.info('已取消评论区扫描')
    } else {
      commentError.value = errMsg
      if (errMsg.includes('未登录') || errMsg.includes('已过期') || errMsg.includes('未安装')) {
        showLoginModal.value = true
      } else {
        message.error(errMsg)
      }
    }
  } finally {
    if (reqId === scanRequestId) {
      scanningComments.value = false
    }
  }
}

async function cancelCommentScan() {
  try {
    await CancelDouyinCommentScan()
  } catch (e) {
    console.error('Cancel comment scan failed:', e)
  }
}

async function downloadCommentImages(indices: number[]) {
  if (!commentResult.value) return
  downloadingComments.value = true
  try {
    await DownloadDouyinCommentImages(
      commentResult.value.scanId,
      indices,
      commentDedupe.value
    )
    message.success('评论区图片已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '创建评论区图片下载任务失败'))
  } finally {
    downloadingComments.value = false
  }
}

function handleCLILogin(status: DouyinCLIStatus) {
  accounts.setDouyinStatus(status)
  showLoginModal.value = false
}

function handleCLILogout() {
  accounts.clearDouyinAuth()
}

function openPreview(index: number) {
  previewStartIndex.value = index
  showPreview.value = true
}

function openCommentPreview(index: number) {
  commentPreviewIndex.value = index
  showCommentPreview.value = true
}

defineExpose({
  scanCommentImages,
  scanningComments,
})
</script>

<template>
  <div class="space-y-4">
    <!-- Parsed Work Card -->
    <div v-if="douyinItem" class="ed-card p-5">
      <div class="flex flex-col md:flex-row gap-5">
        <!-- 3:4 Cover -->
        <div class="w-44 md:w-48 flex-shrink-0">
          <div class="relative aspect-[3/4] rounded-[11px] overflow-hidden bg-inset border border-border">
            <ProxiedImage
              v-if="douyinItem.Cover"
              :src="douyinItem.Cover"
              :alt="douyinItem.Title"
              class="w-full h-full object-cover"
            >
              <template #placeholder>
                <LogoTiktok class="w-12 h-12 text-text-tertiary opacity-50" />
              </template>
            </ProxiedImage>
            <div v-else class="w-full h-full flex items-center justify-center">
              <LogoTiktok class="w-12 h-12 text-text-tertiary opacity-50" />
            </div>

            <div class="absolute top-2.5 left-2.5">
              <span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-semibold bg-black/70 text-white backdrop-blur-sm">
                <PlayCircleOutline v-if="isVideo" class="w-3.5 h-3.5" />
                <ImagesOutline v-else class="w-3.5 h-3.5" />
                {{
                  isVideo
                    ? '视频'
                    : albumStats.video > 0 && albumStats.image > 0
                      ? '视频·图集'
                      : albumStats.video > 0
                        ? '视频集'
                        : '图集'
                }}
              </span>
            </div>

            <span
              v-if="isVideo && douyinItem.Duration > 0"
              class="absolute bottom-2 right-2 px-2 py-0.5 rounded-md text-[11px] font-mono tabular-nums bg-black/75 text-white"
            >
              {{ formatDuration(douyinItem.Duration) }}
            </span>
          </div>
        </div>

        <!-- Info & Actions -->
        <div class="flex-1 min-w-0 flex flex-col">
          <div class="flex items-center justify-between gap-2 flex-wrap mb-2">
            <div class="flex items-center gap-1.5 flex-wrap">
              <span class="ed-pill ed-pill-douyin font-semibold">抖音</span>
              <span v-if="douyinItem.ID" class="ed-pill font-mono">{{ douyinItem.ID }}</span>
            </div>

            <!-- 临时短路（有待观察）：douyin-open-cli 暂时移除了评论相关命令，隐藏授权按钮 -->
            <button
              v-if="DOUYIN_CLI_COMMENTS_ENABLED && !accounts.douyinReady"
              type="button"
              class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-[var(--plat-douyin-soft)] text-[var(--plat-douyin)] border-0 cursor-pointer hover:opacity-90 transition-opacity"
              @click="showLoginModal = true"
            >
              <LogInOutline class="w-3.5 h-3.5" />
              {{ accounts.douyinStatus && !accounts.douyinStatus.cliAvailable ? '安装抖音 CLI' : '授权抖音（评论图）' }}
            </button>
          </div>

          <h3 class="text-[17px] font-semibold tracking-tight leading-snug mb-2">
            {{ douyinItem.Title || '无标题作品' }}
          </h3>

          <div class="flex items-center gap-4 text-xs text-text-secondary flex-wrap mb-4">
            <span class="inline-flex items-center gap-1">
              <PersonOutline class="w-3.5 h-3.5" />
              {{ douyinItem.Author }}
            </span>
            <span v-if="isVideo" class="inline-flex items-center gap-1 tabular-nums">
              <TimeOutline class="w-3.5 h-3.5" />
              {{ formatDuration(douyinItem.Duration) }}
            </span>
            <span v-else class="inline-flex items-center gap-1 tabular-nums">
              <ImagesOutline class="w-3.5 h-3.5" />
              {{ albumSummary }}
            </span>
          </div>

          <div class="mt-auto pt-3.5 border-t border-border flex items-center justify-between gap-3 flex-wrap">
            <div v-if="isVideo" class="flex items-center gap-2">
              <span class="text-xs text-text-secondary">清晰度</span>
              <NSelect
                v-model:value="selectedQuality"
                :options="qualityOptions"
                size="small"
                style="width: 210px"
              />
              <span v-if="selectedStreamSize" class="text-xs text-text-secondary font-mono tabular-nums">
                {{ formatFileSize(selectedStreamSize) }}
              </span>
            </div>
            <div v-else class="text-xs text-text-secondary">
              图集将打包保存为 ZIP 压缩包
            </div>

            <div class="flex items-center gap-2">
              <NButton
                v-if="isAlbum"
                size="medium"
                :loading="downloadingPartial"
                :disabled="!canDownload"
                @click="showImageSelector = true"
              >
                <template #icon>
                  <ListOutline class="w-4 h-4" />
                </template>
                选择部分
              </NButton>

              <NButton
                type="primary"
                size="medium"
                :loading="downloading"
                :disabled="!canDownload"
                @click="downloadDouyin"
              >
                <template #icon>
                  <CloudDownloadOutline class="w-4 h-4" />
                </template>
                {{ isVideo ? '下载视频' : '下载全部' }}
              </NButton>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Album Preview Grid -->
    <div v-if="douyinItem && isAlbum && (douyinItem.Images?.length || 0) > 0" class="ed-card p-5">
      <div class="flex items-center justify-between mb-3">
        <div class="flex items-center gap-2">
          <ImagesOutline class="w-4 h-4 text-[var(--plat-douyin)]" />
          <h4 class="text-sm font-semibold">
            {{ albumPreviewTitle }}
          </h4>
          <span class="ed-pill tabular-nums">{{ douyinItem.Images.length }}</span>
        </div>
        <span class="text-xs text-text-tertiary">点击预览大图或视频</span>
      </div>
      <LazyImageGrid :images="douyinItem.Images" @click="openPreview" />
    </div>

    <!-- Comment Watermark-Free Images Panel -->
    <!-- 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了 comment list / comment reply-list / video get 等命令，暂不在前端展示此面板 -->
    <div v-if="DOUYIN_CLI_COMMENTS_ENABLED" class="ed-card p-5">
      <div class="flex items-center justify-between gap-3 flex-wrap mb-3.5">
        <div class="flex items-center gap-2 flex-wrap">
          <ChatbubblesOutline class="w-4 h-4 text-[var(--plat-douyin)]" />
          <h4 class="text-sm font-semibold">评论区无水印原图</h4>
          <span v-if="commentResult" class="ed-pill ed-pill-douyin tabular-nums">
            {{ commentResult.images.length }} 张
          </span>
          <span v-if="accounts.douyinReady" class="ed-pill ed-pill-success">
            CLI 已授权
          </span>
        </div>

        <NSpace v-if="commentResult && commentResult.images.length > 0" :size="8">
          <NButton
            size="small"
            :loading="downloadingComments"
            @click="showCommentSelector = true"
          >
            <template #icon>
              <ListOutline class="w-4 h-4" />
            </template>
            选择部分
          </NButton>
          <NButton
            size="small"
            type="primary"
            :loading="downloadingComments"
            @click="downloadCommentImages([])"
          >
            <template #icon>
              <CloudDownloadOutline class="w-4 h-4" />
            </template>
            下载全部 (ZIP)
          </NButton>
        </NSpace>
      </div>

      <!-- Scan Controls Tray -->
      <div class="ed-inset px-3.5 py-2.5 flex items-center gap-4 flex-wrap mb-4">
        <div class="flex items-center gap-2">
          <span class="text-xs text-text-secondary">扫描模式</span>
          <NSelect
            v-model:value="commentMode"
            :options="commentModeOptions"
            :disabled="scanningComments"
            size="small"
            style="width: 168px"
          />
        </div>

        <div class="flex items-center gap-2">
          <span class="text-xs text-text-secondary">仅看作者</span>
          <NSwitch v-model:value="commentAuthorOnly" :disabled="scanningComments" size="small" />
        </div>

        <div class="flex items-center gap-2">
          <span class="text-xs text-text-secondary">SHA-256 去重</span>
          <NSwitch v-model:value="commentDedupe" :disabled="scanningComments" size="small" />
        </div>

        <div class="ml-auto flex items-center gap-2">
          <NButton
            v-if="scanningComments"
            size="small"
            type="error"
            secondary
            @click="cancelCommentScan"
          >
            <template #icon>
              <CloseCircleOutline class="w-4 h-4" />
            </template>
            取消扫描
          </NButton>
          <NButton
            v-else
            size="small"
            type="primary"
            :disabled="!sourceUrl.trim()"
            @click="scanCommentImages()"
          >
            <template #icon>
              <SearchOutline class="w-4 h-4" />
            </template>
            {{ commentResult ? '重新扫描' : '扫描评论区图片' }}
          </NButton>
        </div>
      </div>

      <NAlert v-if="commentError" type="error" class="mb-4" :show-icon="true" :bordered="false">
        {{ commentError }}
      </NAlert>

      <!-- Live Progress -->
      <div v-if="scanningComments" class="py-3 space-y-2">
        <p class="text-xs text-text-secondary tabular-nums">{{ commentScanStatusText }}</p>
        <NProgress
          type="line"
          :percentage="commentScanPercent"
          :processing="true"
          indicator-placement="inside"
        />
      </div>

      <!-- Warnings -->
      <NAlert
        v-for="(warning, idx) in commentResult?.warnings || []"
        :key="idx"
        type="warning"
        class="mb-4"
        :show-icon="true"
        :bordered="false"
      >
        {{ warning }}
      </NAlert>

      <!-- Scan Result Grid -->
      <template v-if="commentResult && !scanningComments">
        <p class="text-xs text-text-secondary mb-3 tabular-nums">
          已扫描一级评论 {{ commentResult.scannedTop }} 条、楼中楼 {{ commentResult.scannedReplies }} 条（作品总评论约 {{ commentResult.totalComments }} 条）；自动取无水印原图并忽略表情包{{ commentDedupe ? '，打包下载时按内容自动去重' : '' }}。
        </p>

        <NEmpty
          v-if="commentResult.images.length === 0"
          description="当前筛选条件下未发现评论区图片"
          class="py-6"
        />

        <div v-else class="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3">
          <div
            v-for="(img, idx) in commentResult.images"
            :key="`${img.commentId}-${idx}`"
            class="ed-inset overflow-hidden cursor-pointer group hover:border-border-strong transition-all"
            @click="openCommentPreview(idx)"
          >
            <div class="aspect-[3/4] relative overflow-hidden bg-inset">
              <ProxiedImage
                :src="img.thumbUrl || img.URL"
                :alt="img.text || img.author"
                class="w-full h-full object-cover group-hover:scale-[1.03] transition-transform duration-200"
              >
                <template #placeholder>
                  <ImagesOutline class="w-8 h-8 text-text-tertiary opacity-50" />
                </template>
              </ProxiedImage>

              <div class="absolute top-2 left-2 flex gap-1 flex-wrap">
                <NTag v-if="img.isAuthor" type="warning" size="tiny">作者</NTag>
                <NTag v-if="img.isReply" type="info" size="tiny">楼中楼</NTag>
              </div>

              <span
                v-if="commentDimensions(img)"
                class="absolute bottom-2 right-2 bg-black/70 text-white text-[11px] font-mono tabular-nums px-1.5 py-0.5 rounded"
              >
                {{ commentDimensions(img) }}
              </span>
            </div>

            <div class="p-2.5 text-xs">
              <div class="flex items-center justify-between gap-1 text-text-secondary">
                <span class="truncate font-medium text-text-primary">{{ img.author || '用户' }}</span>
                <span class="flex-shrink-0 tabular-nums text-text-tertiary">赞 {{ img.diggCount }}</span>
              </div>
              <p v-if="img.text" class="text-text-tertiary truncate mt-0.5" :title="img.text">
                {{ img.text }}
              </p>
            </div>
          </div>
        </div>
      </template>

      <p v-else-if="!scanningComments && !commentError" class="text-xs text-text-tertiary leading-relaxed">
        通过官方 <code class="font-mono text-text-secondary">douyin-open-cli</code> 直接抓取评论区与楼中楼的无水印原图（自动跳过表情包，打包时默认按 SHA-256 去除作者重复回复的相同图片）。
      </p>
    </div>

    <!-- Modals -->
    <ImageSelector
      v-model:show="showImageSelector"
      :images="douyinItem?.Images || []"
      :title="douyinItem?.Title || '选择图片'"
      @select="downloadPartialAlbum"
    />

    <ImagePreviewModal
      v-model:show="showPreview"
      :images="douyinItem?.Images || []"
      :start-index="previewStartIndex"
    />

    <template v-if="DOUYIN_CLI_COMMENTS_ENABLED">
      <ImageSelector
        v-model:show="showCommentSelector"
        :images="commentSelectorImages"
        :title="`选择评论区原图 - ${commentResult?.title || douyinItem?.Title || ''}`"
        @select="downloadCommentImages"
      />

      <ImagePreviewModal
        v-model:show="showCommentPreview"
        :images="commentPreviewImages"
        :start-index="commentPreviewIndex"
      />

      <DouyinLogin
        v-model:show="showLoginModal"
        @login="handleCLILogin"
        @logout="handleCLILogout"
      />
    </template>
  </div>
</template>
