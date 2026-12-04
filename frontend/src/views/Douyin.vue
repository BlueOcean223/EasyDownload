<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  NAlert,
  NButton,
  NCard,
  NEmpty,
  NInput,
  NProgress,
  NSelect,
  NSpace,
  NSpin,
  NSwitch,
  NTag,
  NTooltip,
  useMessage
} from 'naive-ui'
import {
  ChatbubblesOutline,
  CheckmarkCircleOutline,
  CloseCircleOutline,
  CloudDownloadOutline,
  ImagesOutline,
  LinkOutline,
  ListOutline,
  LogInOutline,
  LogoTiktok,
  PersonCircleOutline,
  PersonOutline,
  PlayCircleOutline,
  SearchOutline,
  TimeOutline
} from '@vicons/ionicons5'
import type {
  DouyinCLIStatus,
  DouyinCommentImage,
  DouyinCommentScanMode,
  DouyinCommentScanProgress,
  DouyinCommentScanResult,
  DouyinImage,
  DouyinItem
} from '@/types'
import {
  CancelDouyinCommentScan,
  DownloadDouyinAlbumPartial,
  DownloadDouyinCommentImages,
  DownloadDouyinVideo,
  GetDouyinCLIStatus,
  GetDouyinVideoInfo,
  ScanDouyinCommentImages
} from '../../wailsjs/go/main/App'
import { douyin as douyinModels } from '../../wailsjs/go/models'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import ProxiedImage from '@/components/ProxiedImage.vue'
import ImageSelector from '@/components/ImageSelector.vue'
import ImagePreviewModal from '@/components/ImagePreviewModal.vue'
import LazyImageGrid from '@/components/LazyImageGrid.vue'
import DouyinLogin from '@/components/DouyinLogin.vue'
import { getErrorMessage } from '@/utils/errors'

const message = useMessage()

const url = ref('')
const loading = ref(false)
const downloading = ref(false)
const downloadingPartial = ref(false)
const showImageSelector = ref(false)
const showPreview = ref(false)
const previewStartIndex = ref(0)
const douyinItem = ref<DouyinItem | null>(null)
const selectedQuality = ref<string | null>(null)
const error = ref('')

// Douyin CLI & comment image scan state
const showLoginModal = ref(false)
const cliStatus = ref<DouyinCLIStatus | null>(null)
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

const qualityOptions = ref<{ label: string; value: string }[]>([])

const commentModeOptions: { label: string; value: DouyinCommentScanMode }[] = [
  { label: '智能楼中楼（推荐）', value: 'smart' },
  { label: '仅一级评论（极速）', value: 'top' },
  { label: '全量楼中楼（较慢）', value: 'all' }
]

const isVideo = computed(() => douyinItem.value?.Type === 'video')
const isAlbum = computed(() => douyinItem.value?.Type === 'album')
const canDownload = computed(() => {
  if (!douyinItem.value) return false
  return isVideo.value ? !!selectedQuality.value : true
})

const albumStats = computed(() => {
  const items = douyinItem.value?.Images || []
  const videoCount = items.filter(i => !!i.VideoURL).length
  return {
    total: items.length,
    video: videoCount,
    image: items.length - videoCount
  }
})

const albumSummary = computed(() => {
  const { total, video, image } = albumStats.value
  if (total === 0) return ''
  if (video > 0 && image === 0) return `${total} 个视频`
  if (video > 0 && image > 0) return `${total} 个媒体 (${video} 视频/${image} 图片)`
  return `${total} 张图片`
})

const albumPreviewTitle = computed(() => (albumStats.value.video > 0 ? '媒体预览' : '图片预览'))

const selectedStreamSize = computed(() => {
  if (!douyinItem.value || !selectedQuality.value) return null
  const stream = douyinItem.value.Streams.find(s => s.QualityKey === selectedQuality.value)
  return stream?.Size || null
})

const commentPreviewImages = computed<DouyinImage[]>(() =>
  (commentResult.value?.images || []).map(img => ({
    URL: img.URL,
    Width: img.Width,
    Height: img.Height
  }))
)

const commentSelectorImages = computed<DouyinImage[]>(() =>
  (commentResult.value?.images || []).map(img => ({
    URL: img.thumbUrl || img.URL,
    Width: img.Width,
    Height: img.Height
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

async function refreshCLIStatus() {
  try {
    cliStatus.value = await GetDouyinCLIStatus()
  } catch (e) {
    console.error('Failed to check Douyin CLI status:', e)
  }
}

onMounted(async () => {
  unsubscribeCommentProgress = EventsOn('douyin:comments:progress', (progress: DouyinCommentScanProgress) => {
    if (scanningComments.value && progress) {
      commentProgress.value = progress
    }
  })
  await refreshCLIStatus()
})

onBeforeUnmount(() => {
  if (unsubscribeCommentProgress) {
    unsubscribeCommentProgress()
    unsubscribeCommentProgress = null
  }
  if (scanningComments.value) {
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

async function fetchDouyinInfo() {
  if (!url.value.trim()) {
    message.warning('请输入抖音分享链接或文本')
    return
  }

  loading.value = true
  error.value = ''
  douyinItem.value = null
  selectedQuality.value = null
  qualityOptions.value = []
  commentResult.value = null
  commentError.value = ''

  try {
    const info = await GetDouyinVideoInfo(url.value)
    douyinItem.value = info

    if (info.Type === 'video') {
      qualityOptions.value = info.Streams.map((s) => ({
        label: `${s.QualityName} (${s.Width}x${s.Height})`,
        value: s.QualityKey
      }))
      selectedQuality.value = info.Streams[0]?.QualityKey || null
    }
  } catch (e) {
    error.value = getErrorMessage(e, '获取抖音信息失败')
    message.error(error.value)
  } finally {
    loading.value = false
  }
}

async function downloadDouyin() {
  if (!douyinItem.value) return
  const qualityKey = isVideo.value ? selectedQuality.value || '' : ''
  if (isVideo.value && !qualityKey) {
    message.warning('请选择清晰度')
    return
  }

  downloading.value = true
  try {
    await DownloadDouyinVideo(url.value, qualityKey)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value = false
  }
}

async function downloadPartialAlbum(indices: number[]) {
  if (!douyinItem.value || indices.length === 0) return
  downloadingPartial.value = true
  try {
    await DownloadDouyinAlbumPartial(url.value, indices)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloadingPartial.value = false
  }
}

async function scanCommentImages() {
  if (!url.value.trim()) {
    message.warning('请输入抖音分享链接或文本')
    return
  }

  await refreshCLIStatus()
  if (!cliStatus.value?.cliAvailable || !cliStatus.value?.commentsReady) {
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
    imagesFound: 0
  }

  try {
    const opts = douyinModels.CommentScanOptions.createFrom({
      mode: commentMode.value,
      authorOnly: commentAuthorOnly.value
    })
    const result = await ScanDouyinCommentImages(url.value, opts)
    commentResult.value = {
      ...result,
      images: result.images || [],
      warnings: result.warnings || []
    }
    if (!result.images || result.images.length === 0) {
      message.info('扫描完成，评论区暂未发现图片')
    } else {
      message.success(`扫描完成，发现 ${result.images.length} 张无水印原图`)
    }
  } catch (e) {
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
    scanningComments.value = false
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
    await DownloadDouyinCommentImages(commentResult.value.scanId, indices, commentDedupe.value)
    message.success('评论区图片已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '创建评论区图片下载任务失败'))
  } finally {
    downloadingComments.value = false
  }
}

function handleCLILogin(status: DouyinCLIStatus) {
  cliStatus.value = status
  showLoginModal.value = false
}

function handleCLILogout() {
  if (cliStatus.value) {
    cliStatus.value = {
      ...cliStatus.value,
      loggedIn: false,
      commentsReady: false
    }
  }
}

function openPreview(index: number) {
  previewStartIndex.value = index
  showPreview.value = true
}

function openCommentPreview(index: number) {
  commentPreviewIndex.value = index
  showCommentPreview.value = true
}

function commentDimensions(img: DouyinCommentImage) {
  if (img.Width > 0 && img.Height > 0) {
    return `${img.Width}×${img.Height}`
  }
  return ''
}

function handleKeydown(e: KeyboardEvent) {
  if (e.key === 'Enter') {
    fetchDouyinInfo()
  }
}
</script>

<template>
  <div class="douyin-page h-full flex flex-col">
    <!-- Header -->
    <div class="header p-4 border-b border-border">
      <div class="flex items-center justify-between mb-4">
        <h2 class="text-xl font-semibold flex items-center gap-2">
          <LogoTiktok class="w-6 h-6" />
          抖音视频下载
        </h2>

        <!-- Douyin CLI Auth Status Button -->
        <div class="flex items-center gap-2">
          <template v-if="cliStatus && cliStatus.commentsReady">
            <NTooltip>
              <template #trigger>
                <div
                  class="flex items-center gap-2 px-3 py-1 rounded-full bg-tertiary cursor-pointer hover:opacity-90 text-sm"
                  @click="showLoginModal = true"
                >
                  <div class="header-avatar">
                    <ProxiedImage
                      v-if="cliStatus.avatar"
                      :src="cliStatus.avatar"
                      alt="avatar"
                      class="header-avatar-img"
                    >
                      <template #placeholder>
                        <PersonCircleOutline class="header-avatar-fallback" />
                      </template>
                    </ProxiedImage>
                    <CheckmarkCircleOutline v-else class="w-4 h-4 text-green-500" />
                  </div>
                  <span>{{ cliStatus.nickname || '抖音已授权' }}</span>
                  <NTag type="success" size="tiny">评论图</NTag>
                </div>
              </template>
              已复用 douyin-open-cli 授权，点击管理账号
            </NTooltip>
          </template>
          <template v-else>
            <NButton size="small" @click="showLoginModal = true">
              <template #icon>
                <LogInOutline class="w-4 h-4" />
              </template>
              {{ cliStatus && !cliStatus.cliAvailable ? '安装抖音 CLI（评论图）' : '登录抖音（评论区原图）' }}
            </NButton>
          </template>
        </div>
      </div>

      <!-- URL Input -->
      <div class="flex gap-3">
        <NInput
          v-model:value="url"
          placeholder="粘贴抖音分享链接/文本，回车快速解析"
          clearable
          size="large"
          class="flex-1"
          @keydown="handleKeydown"
        >
          <template #prefix>
            <SearchOutline class="w-5 h-5 text-text-secondary" />
          </template>
        </NInput>

        <NButton type="primary" size="large" :loading="loading" @click="fetchDouyinInfo">
          解析作品
        </NButton>

        <NButton
          secondary
          size="large"
          :loading="scanningComments"
          :disabled="!url.trim()"
          @click="scanCommentImages"
        >
          <template #icon>
            <ChatbubblesOutline class="w-4 h-4" />
          </template>
          扫评论区图
        </NButton>
      </div>

      <NAlert v-if="error" type="error" class="mt-3" :show-icon="true">
        {{ error }}
      </NAlert>
    </div>

    <!-- Content -->
    <div class="content flex-1 overflow-auto p-4">
      <div v-if="loading" class="h-full flex items-center justify-center">
        <NSpin size="large" />
      </div>

      <div v-else-if="!douyinItem && !scanningComments && !commentResult && !commentError" class="h-full flex items-center justify-center">
        <NEmpty description="输入抖音链接开始解析，或直接扫描评论区无水印原图">
          <template #icon>
            <LinkOutline class="w-12 h-12 text-text-secondary opacity-50" />
          </template>
          <template #extra>
            <p class="text-text-secondary text-sm mt-2">
              支持抖音分享文本、短链接或视频 ID，例如：<br />
              复制口令或 https://v.douyin.com/xxxx/
            </p>
          </template>
        </NEmpty>
      </div>

      <div v-else class="max-w-4xl mx-auto space-y-6">
        <!-- Parsed Video / Album Card -->
        <NCard v-if="douyinItem" :bordered="false" class="bg-secondary">
          <div class="flex gap-6 flex-col md:flex-row">
            <!-- Cover -->
            <div class="w-60 flex-shrink-0">
              <div class="aspect-[3/4] bg-tertiary rounded-lg overflow-hidden relative">
                <ProxiedImage
                  v-if="douyinItem.Cover"
                  :src="douyinItem.Cover"
                  :alt="douyinItem.Title"
                  class="w-full h-full object-cover"
                >
                  <template #placeholder>
                    <div class="w-full h-full flex items-center justify-center">
                      <LogoTiktok class="w-16 h-16 text-text-secondary opacity-50" />
                    </div>
                  </template>
                </ProxiedImage>
                <div v-else class="w-full h-full flex items-center justify-center">
                  <LogoTiktok class="w-16 h-16 text-text-secondary opacity-50" />
                </div>

                <!-- Type Badge -->
                <div class="absolute top-2 right-2">
                  <NTag v-if="isVideo" type="success" size="small">
                    <template #icon><PlayCircleOutline /></template>
                    视频
                  </NTag>
                  <NTag v-else type="warning" size="small">
                    <template #icon><ImagesOutline /></template>
                    {{ albumStats.video > 0 && albumStats.image > 0 ? '视频·图集' : (albumStats.video > 0 ? '视频集' : '图集') }}
                  </NTag>
                </div>
              </div>
            </div>

            <!-- Info -->
            <div class="flex-1 flex flex-col">
              <h3 class="text-lg font-semibold mb-3">{{ douyinItem.Title || '无标题' }}</h3>

              <div class="flex items-center gap-4 text-sm text-text-secondary mb-3 flex-wrap">
                <span class="flex items-center gap-1">
                  <PersonOutline class="w-4 h-4" />
                  {{ douyinItem.Author }}
                </span>
                <span v-if="isVideo" class="flex items-center gap-1">
                  <TimeOutline class="w-4 h-4" />
                  {{ formatDuration(douyinItem.Duration) }}
                </span>
                <span v-else class="flex items-center gap-1">
                  <ImagesOutline class="w-4 h-4" />
                  {{ albumSummary }}
                </span>
              </div>

              <div class="mt-auto flex items-center gap-4 flex-wrap">
                <div v-if="isVideo" class="flex items-center gap-2">
                  <span class="text-sm text-text-secondary">清晰度:</span>
                  <NSelect
                    v-model:value="selectedQuality"
                    :options="qualityOptions"
                    size="small"
                    style="width: 200px"
                  />
                  <span v-if="selectedStreamSize" class="text-sm text-text-secondary">
                    {{ formatFileSize(selectedStreamSize) }}
                  </span>
                </div>

                <div v-else class="flex items-center gap-2 text-sm text-text-secondary">
                  将下载为 ZIP 压缩包
                </div>

                <div class="flex gap-2">
                  <NButton
                    v-if="isAlbum"
                    secondary
                    :loading="downloadingPartial"
                    :disabled="!canDownload"
                    @click="showImageSelector = true"
                  >
                    <template #icon>
                      <ListOutline class="w-4 h-4" />
                    </template>
                    选择部分
                  </NButton>

                  <NButton type="primary" :loading="downloading" :disabled="!canDownload" @click="downloadDouyin">
                    <template #icon>
                      <CloudDownloadOutline class="w-4 h-4" />
                    </template>
                    {{ isVideo ? '下载视频' : '下载全部' }}
                  </NButton>
                </div>
              </div>
            </div>
          </div>
        </NCard>

        <!-- Album Preview Grid -->
        <div v-if="douyinItem && isAlbum && douyinItem.Images.length > 0">
          <h4 class="text-lg font-semibold mb-3">{{ albumPreviewTitle }} ({{ douyinItem.Images.length }})</h4>
          <LazyImageGrid
            :images="douyinItem.Images"
            @click="openPreview"
          />
        </div>

        <!-- Comment Watermark-Free Images Panel -->
        <NCard :bordered="false" class="bg-secondary">
          <template #header>
            <div class="flex items-center gap-2">
              <ChatbubblesOutline class="w-5 h-5" />
              <span>评论区无水印原图</span>
              <NTag v-if="commentResult" type="info" size="small">
                {{ commentResult.images.length }} 张
              </NTag>
            </div>
          </template>

          <template #header-extra>
            <NSpace v-if="commentResult && commentResult.images.length > 0" :size="8">
              <NButton
                size="small"
                secondary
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
          </template>

          <!-- Scan Controls -->
          <div class="flex items-center gap-4 flex-wrap mb-4">
            <div class="flex items-center gap-2">
              <span class="text-sm text-text-secondary">扫描模式:</span>
              <NSelect
                v-model:value="commentMode"
                :options="commentModeOptions"
                :disabled="scanningComments"
                size="small"
                style="width: 170px"
              />
            </div>

            <div class="flex items-center gap-2">
              <span class="text-sm text-text-secondary">仅看作者:</span>
              <NSwitch v-model:value="commentAuthorOnly" :disabled="scanningComments" size="small" />
            </div>

            <div class="flex items-center gap-2">
              <span class="text-sm text-text-secondary">SHA-256 去重:</span>
              <NSwitch v-model:value="commentDedupe" :disabled="scanningComments" size="small" />
            </div>

            <div class="ml-auto flex gap-2">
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
                secondary
                :disabled="!url.trim()"
                @click="scanCommentImages"
              >
                <template #icon>
                  <SearchOutline class="w-4 h-4" />
                </template>
                {{ commentResult ? '重新扫描' : '扫描评论区图片' }}
              </NButton>
            </div>
          </div>

          <NAlert v-if="commentError" type="error" class="mb-4" :show-icon="true">
            {{ commentError }}
          </NAlert>

          <!-- Live Scan Progress -->
          <div v-if="scanningComments" class="py-4 space-y-2">
            <p class="text-sm text-text-secondary">{{ commentScanStatusText }}</p>
            <NProgress
              type="line"
              :percentage="commentScanPercent"
              :processing="true"
              indicator-placement="inside"
            />
          </div>

          <!-- Scan Warnings -->
          <NAlert
            v-for="(warning, idx) in commentResult?.warnings || []"
            :key="idx"
            type="warning"
            class="mb-4"
            :show-icon="true"
          >
            {{ warning }}
          </NAlert>

          <!-- Scan Summary & Grid -->
          <template v-if="commentResult && !scanningComments">
            <p class="text-xs text-text-secondary mb-3">
              已扫描一级评论 {{ commentResult.scannedTop }} 条、楼中楼 {{ commentResult.scannedReplies }} 条（作品总评论约 {{ commentResult.totalComments }} 条）；自动取无水印原图并忽略表情包{{ commentDedupe ? '，打包下载时将按内容自动去重' : '' }}。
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
                class="bg-tertiary rounded-lg overflow-hidden cursor-pointer group border border-transparent hover:border-primary transition-colors"
                @click="openCommentPreview(idx)"
              >
                <div class="aspect-[3/4] relative overflow-hidden">
                  <ProxiedImage
                    :src="img.thumbUrl || img.URL"
                    :alt="img.text || img.author"
                    class="w-full h-full object-cover group-hover:scale-[1.02] transition-transform"
                  >
                    <template #placeholder>
                      <div class="w-full h-full flex items-center justify-center bg-gray-100 dark:bg-gray-800">
                        <ImagesOutline class="w-8 h-8 text-gray-400" />
                      </div>
                    </template>
                  </ProxiedImage>

                  <div class="absolute top-1.5 left-1.5 flex gap-1 flex-wrap">
                    <NTag v-if="img.isAuthor" type="warning" size="tiny">作者</NTag>
                    <NTag v-if="img.isReply" type="info" size="tiny">楼中楼</NTag>
                  </div>

                  <div
                    v-if="commentDimensions(img)"
                    class="absolute bottom-1.5 right-1.5 bg-black/65 text-white text-[11px] px-1.5 py-0.5 rounded"
                  >
                    {{ commentDimensions(img) }}
                  </div>
                </div>

                <div class="p-2 text-xs">
                  <div class="flex items-center justify-between gap-1 text-text-secondary">
                    <span class="truncate font-medium">{{ img.author || '用户' }}</span>
                    <span class="flex-shrink-0">赞 {{ img.diggCount }}</span>
                  </div>
                  <p v-if="img.text" class="text-text-tertiary truncate mt-0.5" :title="img.text">
                    {{ img.text }}
                  </p>
                </div>
              </div>
            </div>
          </template>

          <p v-else-if="!scanningComments && !commentError" class="text-xs text-text-secondary">
            通过官方 <code>douyin-open-cli</code> 直接抓取评论区与楼中楼的无水印原图（自动跳过表情包，打包时默认按 SHA-256 去除作者重复回复的相同图片）。
          </p>
        </NCard>

        <!-- Album Modals -->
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

        <!-- Comment Image Modals -->
        <ImageSelector
          v-model:show="showCommentSelector"
          :images="commentSelectorImages"
          :title="`${commentResult?.title || '评论区'} - 选择无水印原图`"
          @select="downloadCommentImages"
        />

        <ImagePreviewModal
          v-model:show="showCommentPreview"
          :images="commentPreviewImages"
          :start-index="commentPreviewIndex"
        />
      </div>
    </div>

    <!-- Douyin CLI Login Modal -->
    <DouyinLogin
      v-model:show="showLoginModal"
      @login="handleCLILogin"
      @logout="handleCLILogout"
    />
  </div>
</template>

<style scoped>
.header-avatar {
  width: 22px;
  height: 22px;
  border-radius: 50%;
  overflow: hidden;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
}

.header-avatar-img {
  width: 100%;
  height: 100%;
}

.header-avatar-img :deep(img) {
  border-radius: 50%;
}

.header-avatar-fallback {
  width: 20px;
  height: 20px;
  color: var(--text-secondary, #999);
}
</style>
