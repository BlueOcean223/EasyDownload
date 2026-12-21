<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NAlert, NButton, NCheckbox, NSelect, useMessage } from 'naive-ui'
import {
  CalendarOutline,
  ChatbubbleOutline,
  CheckmarkCircle,
  CloudDownloadOutline,
  ExpandOutline,
  HeartOutline,
  ImagesOutline,
  LocationOutline,
  LogInOutline,
  MusicalNotesOutline,
  PersonOutline,
  PlayCircleOutline,
  ShareSocialOutline,
  StarOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import type { DisplayImage, WechatShareInfo, WechatShareVideoOption } from '@/types'
import { DownloadWechatShareMedia } from '../../../wailsjs/go/main/App'
import { main as mainModels } from '../../../wailsjs/go/models'
import ImagePreviewModal from '@/components/ImagePreviewModal.vue'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  item: WechatShareInfo
}>()

const emit = defineEmits<{
  (e: 'request-login'): void
}>()

const message = useMessage()

const selectedVideoOptionId = ref<string | null>(null)
const selectedImageIndices = ref<number[]>([])
const downloadingVideo = ref(false)
const downloadingImages = ref(false)
const downloadingAudio = ref(false)
const showPreview = ref(false)
const previewStartIndex = ref(0)

const videos = computed(() => props.item.videos || [])
const images = computed(() => props.item.images || [])
const hasVideos = computed(() => videos.value.length > 0)
const hasImages = computed(() => images.value.length > 0)
const hasBgm = computed(() => Boolean(props.item.bgm?.url))

const displayImages = computed<DisplayImage[]>(() =>
  images.value.map((img) => ({
    URL: img.url,
    Width: img.width,
    Height: img.height,
  }))
)

watch(
  () => props.item,
  (next) => {
    selectedVideoOptionId.value = next.videos?.[0]?.id || null
    selectedImageIndices.value = (next.images || []).map((_, index) => index)
  },
  { immediate: true }
)

function formatCodec(codec?: string) {
  const normalized = (codec || '').toLowerCase().replace(/[._-]/g, '')
  if (normalized === 'h265' || normalized === 'hevc') return 'H.265'
  if (normalized === 'h264' || normalized === 'avc') return 'H.264'
  return codec ? codec.toUpperCase() : '默认'
}

function formatDuration(ms?: number) {
  if (!ms || ms <= 0) return ''
  const totalSeconds = Math.floor(ms / 1000)
  const hours = Math.floor(totalSeconds / 3600)
  const minutes = Math.floor((totalSeconds % 3600) / 60)
  const seconds = totalSeconds % 60
  if (hours > 0) {
    return `${hours}:${minutes.toString().padStart(2, '0')}:${seconds.toString().padStart(2, '0')}`
  }
  return `${minutes}:${seconds.toString().padStart(2, '0')}`
}

function formatFileSize(bytes?: number) {
  if (!bytes || bytes <= 0) return ''
  const units = ['B', 'KB', 'MB', 'GB']
  let unitIndex = 0
  let size = bytes
  while (size >= 1024 && unitIndex < units.length - 1) {
    size /= 1024
    unitIndex++
  }
  return `${size.toFixed(1)} ${units[unitIndex]}`
}

function formatPublishDate(ts?: number) {
  if (!ts || ts <= 0) return ''
  const ms = ts > 1e12 ? ts : ts * 1000
  const date = new Date(ms)
  if (Number.isNaN(date.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function formatCount(count?: number) {
  if (!count || count <= 0) return '0'
  if (count >= 10000) {
    return `${(count / 10000).toFixed(1)}万`
  }
  return String(count)
}

function hasMetricValue(count?: number, fmt?: string) {
  const trimmed = fmt?.trim() || ''
  if (trimmed && trimmed !== '0') return true
  return Boolean(count && count > 0)
}

function displayMetric(count?: number, fmt?: string) {
  const trimmed = fmt?.trim() || ''
  return trimmed || formatCount(count)
}

const hasAnyEngagementStats = computed(
  () =>
    hasMetricValue(props.item.likeCount, props.item.likeCountFmt) ||
    hasMetricValue(props.item.commentCount, props.item.commentCountFmt) ||
    hasMetricValue(props.item.favCount, props.item.favCountFmt) ||
    hasMetricValue(props.item.forwardCount, props.item.forwardCountFmt)
)

const locationLabel = computed(() => props.item.location?.trim() || '')

function videoOptionLabel(opt: WechatShareVideoOption) {
  const parts: string[] = [opt.label || formatCodec(opt.codec)]
  const codecTag = formatCodec(opt.codec)
  if (codecTag && codecTag !== '默认' && !parts[0].toUpperCase().includes(codecTag)) {
    parts.push(codecTag)
  }
  if (opt.width > 0 && opt.height > 0) {
    parts.push(`${opt.width}×${opt.height}`)
  }
  if (opt.sizeBytes > 0) {
    parts.push(formatFileSize(opt.sizeBytes))
  }
  return parts.join(' · ')
}

const videoSelectOptions = computed(() =>
  videos.value.map((opt) => ({
    label: videoOptionLabel(opt),
    value: opt.id,
  }))
)

const selectedVideo = computed<WechatShareVideoOption | null>(() => {
  if (!videos.value.length) return null
  return (
    videos.value.find((opt) => opt.id === selectedVideoOptionId.value) ||
    videos.value[0]
  )
})

const selectedImageSet = computed(() => new Set(selectedImageIndices.value))

const allImagesSelected = computed(
  () => images.value.length > 0 && selectedImageIndices.value.length === images.value.length
)

function toggleSelectAllImages(checked: boolean) {
  if (checked) {
    selectedImageIndices.value = images.value.map((_, index) => index)
  } else {
    selectedImageIndices.value = []
  }
}

function toggleImageSelection(index: number) {
  const pos = selectedImageIndices.value.indexOf(index)
  if (pos === -1) {
    selectedImageIndices.value = [...selectedImageIndices.value, index]
  } else {
    selectedImageIndices.value = selectedImageIndices.value.filter((i) => i !== index)
  }
}

function openPreview(index: number) {
  previewStartIndex.value = index
  showPreview.value = true
}

async function downloadVideo() {
  if (downloadingVideo.value || !selectedVideo.value) return
  downloadingVideo.value = true
  try {
    const req = mainModels.WechatShareDownloadRequest.createFrom({
      shortId: props.item.shortId,
      mediaKind: 'video',
      videoOptionId: selectedVideo.value.id,
    })
    await DownloadWechatShareMedia(req)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '创建视频下载任务失败'))
  } finally {
    downloadingVideo.value = false
  }
}

async function downloadImages(selectedOnly: boolean) {
  if (downloadingImages.value || !hasImages.value) return
  const indices = selectedOnly
    ? [...selectedImageIndices.value].sort((a, b) => a - b)
    : []
  if (selectedOnly && indices.length === 0) {
    message.warning('请至少选择一张图片')
    return
  }
  downloadingImages.value = true
  try {
    const req = mainModels.WechatShareDownloadRequest.createFrom({
      shortId: props.item.shortId,
      mediaKind: 'images',
      imageIndices: indices,
    })
    await DownloadWechatShareMedia(req)
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '创建图片下载任务失败'))
  } finally {
    downloadingImages.value = false
  }
}

async function downloadBgm() {
  if (downloadingAudio.value || !hasBgm.value) return
  downloadingAudio.value = true
  try {
    const req = mainModels.WechatShareDownloadRequest.createFrom({
      shortId: props.item.shortId,
      mediaKind: 'audio',
    })
    await DownloadWechatShareMedia(req)
    message.success('BGM 已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '创建 BGM 下载任务失败'))
  } finally {
    downloadingAudio.value = false
  }
}
</script>

<template>
  <div class="space-y-4">
    <!-- Login Required / Auth Expired Alert -->
    <NAlert
      v-if="item.requiresLogin"
      :type="item.authExpired ? 'warning' : 'info'"
      :show-icon="true"
      :bordered="false"
    >
      <div class="flex items-center justify-between gap-3 flex-wrap">
        <span class="text-xs leading-relaxed">
          {{
            item.authExpired
              ? '腾讯元宝登录已过期，请重新登录以解锁原视频/图集直下'
              : '匿名预览模式仅显示基础信息，登录个人腾讯元宝账号即可免证书直下明文 MP4 / 图集 / BGM'
          }}
        </span>
        <NButton type="primary" size="small" @click="emit('request-login')">
          <template #icon>
            <LogInOutline class="w-4 h-4" />
          </template>
          登录腾讯元宝
        </NButton>
      </div>
    </NAlert>

    <!-- Header Detail Card -->
    <div class="ed-card p-5">
      <div class="flex flex-col md:flex-row gap-5">
        <!-- Cover -->
        <div class="w-44 md:w-48 flex-shrink-0">
          <div class="relative aspect-[3/4] rounded-[11px] overflow-hidden bg-inset border border-border">
            <ProxiedImage
              v-if="item.coverUrl"
              :src="item.coverUrl"
              :alt="item.title"
              class="w-full h-full object-cover"
            >
              <template #placeholder>
                <PlayCircleOutline class="w-12 h-12 text-text-tertiary opacity-50" />
              </template>
            </ProxiedImage>
            <div v-else class="w-full h-full flex items-center justify-center">
              <PlayCircleOutline class="w-12 h-12 text-text-tertiary opacity-50" />
            </div>

            <div class="absolute top-2.5 left-2.5">
              <span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-semibold bg-black/70 text-white backdrop-blur-sm">
                <ImagesOutline v-if="hasImages && !hasVideos" class="w-3.5 h-3.5" />
                <PlayCircleOutline v-else class="w-3.5 h-3.5" />
                {{
                  hasVideos
                    ? '视频'
                    : hasImages
                      ? `图集 · ${images.length} 张`
                      : item.requiresLogin
                        ? '预览'
                        : '动态'
                }}
              </span>
            </div>

            <span
              v-if="(selectedVideo?.durationMs ?? 0) > 0"
              class="absolute bottom-2 right-2 px-2 py-0.5 rounded-md text-[11px] font-mono tabular-nums bg-black/75 text-white"
            >
              {{ formatDuration(selectedVideo?.durationMs) }}
            </span>
          </div>
        </div>

        <!-- Metadata & Video Action -->
        <div class="flex-1 min-w-0 flex flex-col">
          <div class="flex items-center gap-1.5 flex-wrap mb-2">
            <span class="ed-pill ed-pill-wechat font-semibold">视频号</span>
            <span v-if="item.shortId" class="ed-pill font-mono">{{ item.shortId }}</span>
            <span v-if="!item.requiresLogin" class="ed-pill ed-pill-success">免证书直下</span>
          </div>

          <h3 class="text-[17px] font-semibold tracking-tight leading-snug mb-2">
            {{ item.title || '无标题视频号动态' }}
          </h3>

          <!-- Author & Publish Date -->
          <div class="flex items-center gap-4 text-xs text-text-secondary flex-wrap mb-3">
            <span class="inline-flex items-center gap-1.5">
              <span
                v-if="item.authorAvatar"
                class="w-5 h-5 rounded-full overflow-hidden inline-flex flex-shrink-0 border border-border"
              >
                <ProxiedImage
                  :src="item.authorAvatar"
                  :alt="item.author"
                  class="w-full h-full object-cover"
                >
                  <template #placeholder>
                    <PersonOutline class="w-3.5 h-3.5" />
                  </template>
                </ProxiedImage>
              </span>
              <PersonOutline v-else class="w-3.5 h-3.5" />
              <span class="font-medium text-text-primary">{{ item.author || '未知作者' }}</span>
            </span>

            <span v-if="formatPublishDate(item.publishTime)" class="inline-flex items-center gap-1 tabular-nums">
              <CalendarOutline class="w-3.5 h-3.5" />
              {{ formatPublishDate(item.publishTime) }}
            </span>

            <span v-if="locationLabel" class="ed-pill inline-flex items-center gap-1">
              <LocationOutline class="w-3 h-3" />
              {{ locationLabel }}
            </span>

            <span v-if="(selectedVideo?.durationMs ?? 0) > 0" class="inline-flex items-center gap-1 tabular-nums">
              <TimeOutline class="w-3.5 h-3.5" />
              {{ formatDuration(selectedVideo?.durationMs) }}
            </span>
          </div>

          <!-- Interaction Stats -->
          <div
            v-if="hasAnyEngagementStats"
            class="flex items-center gap-3 text-xs text-text-tertiary flex-wrap mb-4 tabular-nums"
          >
            <span class="inline-flex items-center gap-1">
              <HeartOutline class="w-3.5 h-3.5" />
              赞 {{ displayMetric(item.likeCount, item.likeCountFmt) }}
            </span>
            <span class="inline-flex items-center gap-1">
              <ChatbubbleOutline class="w-3.5 h-3.5" />
              评 {{ displayMetric(item.commentCount, item.commentCountFmt) }}
            </span>
            <span class="inline-flex items-center gap-1">
              <StarOutline class="w-3.5 h-3.5" />
              藏 {{ displayMetric(item.favCount, item.favCountFmt) }}
            </span>
            <span class="inline-flex items-center gap-1">
              <ShareSocialOutline class="w-3.5 h-3.5" />
              转 {{ displayMetric(item.forwardCount, item.forwardCountFmt) }}
            </span>
          </div>

          <!-- Video Download Controls -->
          <div
            v-if="hasVideos"
            class="mt-auto pt-3.5 border-t border-border flex items-center justify-between gap-3 flex-wrap"
          >
            <div class="flex items-center gap-2 flex-wrap">
              <span class="text-xs text-text-secondary">视频编码 / 画质</span>
              <NSelect
                v-model:value="selectedVideoOptionId"
                :options="videoSelectOptions"
                size="small"
                style="width: 300px"
              />
              <span
                v-if="selectedVideo"
                class="ed-pill font-mono tabular-nums"
              >
                {{ formatCodec(selectedVideo.codec) }}
              </span>
              <span
                v-if="selectedVideo && selectedVideo.width > 0 && selectedVideo.height > 0"
                class="ed-pill font-mono tabular-nums"
              >
                {{ selectedVideo.width }}×{{ selectedVideo.height }}
              </span>
            </div>

            <NButton
              type="primary"
              size="medium"
              :loading="downloadingVideo"
              :disabled="!selectedVideo"
              @click="downloadVideo"
            >
              <template #icon>
                <CloudDownloadOutline class="w-4 h-4" />
              </template>
              下载视频
            </NButton>
          </div>

          <div
            v-else-if="item.requiresLogin"
            class="mt-auto pt-3.5 border-t border-border flex items-center justify-between gap-3 flex-wrap"
          >
            <span class="text-xs text-text-secondary">
              登录后将自动重新解析并获取无加密原视频 / 图集直链
            </span>
            <NButton type="primary" size="small" @click="emit('request-login')">
              <template #icon>
                <LogInOutline class="w-4 h-4" />
              </template>
              登录腾讯元宝
            </NButton>
          </div>
        </div>
      </div>
    </div>

    <!-- Image / Carousel Section -->
    <div v-if="hasImages" class="ed-card p-5 space-y-4">
      <div class="flex items-center justify-between gap-3 flex-wrap">
        <div class="flex items-center gap-2.5 flex-wrap">
          <ImagesOutline class="w-4 h-4 text-[var(--plat-wechat)]" />
          <h4 class="text-sm font-semibold">图文图片</h4>
          <span class="ed-pill tabular-nums">{{ images.length }} 张</span>
          <NCheckbox
            :checked="allImagesSelected"
            @update:checked="toggleSelectAllImages"
          >
            全选（已选 {{ selectedImageIndices.length }}）
          </NCheckbox>
        </div>

        <div class="flex items-center gap-2">
          <NButton
            size="small"
            :loading="downloadingImages"
            :disabled="selectedImageIndices.length === 0"
            @click="downloadImages(true)"
          >
            <template #icon>
              <CloudDownloadOutline class="w-4 h-4" />
            </template>
            下载选中图片 ({{ selectedImageIndices.length }})
          </NButton>
          <NButton
            type="primary"
            size="small"
            :loading="downloadingImages"
            @click="downloadImages(false)"
          >
            <template #icon>
              <CloudDownloadOutline class="w-4 h-4" />
            </template>
            下载全部图片
          </NButton>
        </div>
      </div>

      <div class="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-3">
        <div
          v-for="(img, idx) in images"
          :key="`${img.index}-${idx}`"
          class="relative aspect-[3/4] rounded-[10px] overflow-hidden bg-inset border-2 cursor-pointer group transition-colors"
          :class="selectedImageSet.has(idx) ? 'border-[var(--plat-wechat)]' : 'border-transparent hover:border-border-strong'"
          @click="toggleImageSelection(idx)"
        >
          <ProxiedImage
            :src="img.url"
            :alt="`图片 ${idx + 1}`"
            class="w-full h-full object-cover"
          >
            <template #placeholder>
              <ImagesOutline class="w-8 h-8 text-text-tertiary opacity-50" />
            </template>
          </ProxiedImage>

          <!-- Selection indicator -->
          <div class="absolute top-2 right-2">
            <div
              class="w-5 h-5 rounded flex items-center justify-center shadow-sm transition-colors"
              :class="selectedImageSet.has(idx) ? 'bg-[var(--plat-wechat)] text-white' : 'bg-black/45 text-transparent'"
            >
              <CheckmarkCircle v-if="selectedImageSet.has(idx)" class="w-4 h-4" />
            </div>
          </div>

          <!-- Preview button -->
          <button
            type="button"
            class="absolute top-2 left-2 w-6 h-6 rounded-md bg-black/55 hover:bg-black/80 text-white border-0 flex items-center justify-center cursor-pointer opacity-0 group-hover:opacity-100 transition-opacity"
            title="查看大图"
            @click.stop="openPreview(idx)"
          >
            <ExpandOutline class="w-3.5 h-3.5" />
          </button>

          <!-- Index & Resolution -->
          <div class="absolute bottom-2 left-2 right-2 flex items-center justify-between gap-1 pointer-events-none">
            <span class="px-1.5 py-0.5 rounded bg-black/70 text-white text-[11px] font-mono tabular-nums">
              #{{ idx + 1 }}
            </span>
            <span
              v-if="img.width > 0 && img.height > 0"
              class="px-1.5 py-0.5 rounded bg-black/70 text-white text-[11px] font-mono tabular-nums"
            >
              {{ img.width }}×{{ img.height }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- BGM Audio Bar -->
    <div
      v-if="hasBgm"
      class="ed-card p-4 flex items-center justify-between gap-4 flex-wrap"
    >
      <div class="flex items-center gap-3 min-w-0">
        <div class="w-9 h-9 rounded-lg flex items-center justify-center flex-shrink-0 bg-[var(--plat-wechat-soft)] text-[var(--plat-wechat)]">
          <MusicalNotesOutline class="w-5 h-5" />
        </div>
        <div class="min-w-0">
          <div class="text-sm font-semibold truncate">
            {{ item.bgm?.title || '背景音乐 (BGM)' }}
          </div>
          <div class="text-xs text-text-secondary truncate">
            {{ item.bgm?.author || '视频号原声 / 配乐' }}
          </div>
        </div>
      </div>

      <NButton
        size="small"
        :loading="downloadingAudio"
        @click="downloadBgm"
      >
        <template #icon>
          <CloudDownloadOutline class="w-4 h-4" />
        </template>
        下载 BGM (.m4a)
      </NButton>
    </div>

    <ImagePreviewModal
      v-model:show="showPreview"
      :images="displayImages"
      :start-index="previewStartIndex"
    />
  </div>
</template>
