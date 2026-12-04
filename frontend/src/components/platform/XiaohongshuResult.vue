<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NButton, NSelect, useMessage } from 'naive-ui'
import {
  BookOutline,
  CloudDownloadOutline,
  ImagesOutline,
  ListOutline,
  PersonOutline,
  PlayCircleOutline,
} from '@vicons/ionicons5'
import type { DisplayImage, XHSItem, XHSStream } from '@/types'
import { DownloadXHSNote } from '../../../wailsjs/go/main/App'
import { xiaohongshu as xiaohongshuModels } from '../../../wailsjs/go/models'
import ImagePreviewModal from '@/components/ImagePreviewModal.vue'
import ImageSelector from '@/components/ImageSelector.vue'
import LazyImageGrid from '@/components/LazyImageGrid.vue'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  xhsItem: XHSItem
}>()

const message = useMessage()

const downloading = ref(false)
const showImageSelector = ref(false)
const showPreview = ref(false)
const previewStartIndex = ref(0)
const selectedQuality = ref<string | null>(null)

const isVideo = computed(() => props.xhsItem.Type === 'video')
const isImage = computed(() => props.xhsItem.Type === 'image')

function formatCodec(codec?: string) {
  const normalized = (codec || '').toLowerCase().replace(/[._-]/g, '')
  if (normalized === 'hevc' || normalized === 'h265') return 'H.265'
  if (normalized === 'avc' || normalized === 'h264') return 'H.264'
  if (normalized === 'h266' || normalized === 'vvc') return 'H.266'
  if (normalized === 'av1') return 'AV1'
  return codec || ''
}

function streamOptionLabel(stream: XHSStream) {
  const parts = [
    stream.QualityName || (stream.StreamType ? `Stream ${stream.StreamType}` : '默认'),
  ]
  if (stream.Width && stream.Height) parts.push(`${stream.Width}×${stream.Height}`)
  const codec = formatCodec(stream.VideoCodec)
  if (codec) parts.push(codec)
  if (stream.Weight) parts.push(`权重 ${stream.Weight}`)
  if (stream.FPS) parts.push(`${stream.FPS}fps`)
  return parts.join(' · ')
}

const qualityOptions = computed<{ label: string; value: string }[]>(() => {
  if (!isVideo.value) return []
  return (props.xhsItem.Streams || []).map((s) => ({
    label: streamOptionLabel(s),
    value: s.QualityKey,
  }))
})

watch(
  () => props.xhsItem,
  (item) => {
    if (item.Type === 'video') {
      selectedQuality.value = item.Streams?.[0]?.QualityKey || null
    } else {
      selectedQuality.value = null
    }
  },
  { immediate: true }
)

const canDownload = computed(() => (isVideo.value ? Boolean(selectedQuality.value) : true))

const displayImages = computed<DisplayImage[]>(() => props.xhsItem.Images || [])

const selectedStreamSize = computed(() => {
  if (!selectedQuality.value) return null
  const stream = (props.xhsItem.Streams || []).find(
    (s) => s.QualityKey === selectedQuality.value
  )
  return stream?.Size || null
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

async function downloadXHS(indices: number[] = []) {
  if (downloading.value) return
  const qualityKey = isVideo.value ? selectedQuality.value || '' : ''
  if (isVideo.value && !qualityKey) {
    message.warning('请选择清晰度')
    return
  }

  downloading.value = true
  try {
    await DownloadXHSNote(xiaohongshuModels.XHSItem.createFrom(props.xhsItem), indices, qualityKey, '')
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value = false
  }
}

function openPreview(index: number) {
  previewStartIndex.value = index
  showPreview.value = true
}
</script>

<template>
  <div class="space-y-4">
    <!-- Note Detail Card -->
    <div class="ed-card p-5">
      <div class="flex flex-col md:flex-row gap-5">
        <!-- 3:4 Cover -->
        <div class="w-44 md:w-48 flex-shrink-0">
          <div class="relative aspect-[3/4] rounded-[11px] overflow-hidden bg-inset border border-border">
            <ProxiedImage
              v-if="xhsItem.Cover"
              :src="xhsItem.Cover"
              :alt="xhsItem.Title"
              class="w-full h-full object-cover"
            >
              <template #placeholder>
                <BookOutline class="w-12 h-12 text-text-tertiary opacity-50" />
              </template>
            </ProxiedImage>
            <div v-else class="w-full h-full flex items-center justify-center">
              <BookOutline class="w-12 h-12 text-text-tertiary opacity-50" />
            </div>

            <div class="absolute top-2.5 left-2.5">
              <span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-semibold bg-black/70 text-white backdrop-blur-sm">
                <PlayCircleOutline v-if="isVideo" class="w-3.5 h-3.5" />
                <ImagesOutline v-else class="w-3.5 h-3.5" />
                {{ isVideo ? '视频' : `图文 · ${displayImages.length} 张` }}
              </span>
            </div>
          </div>
        </div>

        <!-- Info & Actions -->
        <div class="flex-1 min-w-0 flex flex-col">
          <div class="flex items-center gap-1.5 flex-wrap mb-2">
            <span class="ed-pill ed-pill-xhs font-semibold">小红书</span>
            <span v-if="xhsItem.ID" class="ed-pill font-mono">{{ xhsItem.ID }}</span>
            <span v-if="xhsItem.IPLocation" class="ed-pill">{{ xhsItem.IPLocation }}</span>
          </div>

          <h3 class="text-[17px] font-semibold tracking-tight leading-snug mb-2">
            {{ xhsItem.Title || '无标题笔记' }}
          </h3>

          <p v-if="xhsItem.Desc" class="text-xs text-text-secondary line-clamp-3 mb-3 leading-relaxed">
            {{ xhsItem.Desc }}
          </p>

          <div class="flex items-center gap-4 text-xs text-text-secondary flex-wrap mb-4">
            <span class="inline-flex items-center gap-1">
              <PersonOutline class="w-3.5 h-3.5" />
              {{ xhsItem.Author }}
            </span>
            <span v-if="isImage" class="inline-flex items-center gap-1 tabular-nums">
              <ImagesOutline class="w-3.5 h-3.5" />
              {{ displayImages.length }} 张图片
            </span>
          </div>

          <div class="mt-auto pt-3.5 border-t border-border flex items-center justify-between gap-3 flex-wrap">
            <div v-if="isVideo" class="flex items-center gap-2">
              <span class="text-xs text-text-secondary">清晰度</span>
              <NSelect
                v-model:value="selectedQuality"
                :options="qualityOptions"
                size="small"
                style="width: 240px"
              />
              <span v-if="selectedStreamSize" class="text-xs text-text-secondary font-mono tabular-nums">
                {{ formatFileSize(selectedStreamSize) }}
              </span>
            </div>
            <div v-else class="text-xs text-text-secondary">
              图文将打包保存为 ZIP 压缩包
            </div>

            <div class="flex items-center gap-2">
              <NButton
                v-if="isImage"
                size="medium"
                :disabled="!canDownload"
                @click="showImageSelector = true"
              >
                <template #icon>
                  <ListOutline class="w-4 h-4" />
                </template>
                选择图片
              </NButton>

              <NButton
                type="primary"
                size="medium"
                :loading="downloading"
                :disabled="!canDownload"
                @click="() => downloadXHS()"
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

    <!-- Image Preview Grid -->
    <div v-if="isImage && displayImages.length > 0" class="ed-card p-5">
      <div class="flex items-center justify-between mb-3">
        <div class="flex items-center gap-2">
          <ImagesOutline class="w-4 h-4 text-[var(--plat-xhs)]" />
          <h4 class="text-sm font-semibold">图片预览</h4>
          <span class="ed-pill tabular-nums">{{ displayImages.length }}</span>
        </div>
        <span class="text-xs text-text-tertiary">点击任意图片查看大图</span>
      </div>
      <LazyImageGrid :images="displayImages" @click="openPreview" />
    </div>

    <ImageSelector
      v-model:show="showImageSelector"
      :images="displayImages"
      :title="xhsItem.Title || '选择图片'"
      @select="(indices) => downloadXHS(indices)"
    />

    <ImagePreviewModal
      v-model:show="showPreview"
      :images="displayImages"
      :start-index="previewStartIndex"
    />
  </div>
</template>
