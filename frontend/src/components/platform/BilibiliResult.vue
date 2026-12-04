<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NAlert, NButton, NSelect, NTag, useMessage } from 'naive-ui'
import {
  CloudDownloadOutline,
  ListOutline,
  LogInOutline,
  PersonOutline,
  PlayCircleOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import type { BilibiliContentType, BilibiliUserInfo, BilibiliVideo } from '@/types'
import { useAppStore } from '@/stores/app'
import { useAccountsStore } from '@/stores/accounts'
import {
  DownloadBilibiliPart,
  DownloadBilibiliVideo,
  GetBilibiliVideoInfoWithAllParts,
} from '../../../wailsjs/go/main/App'
import BilibiliLogin from '@/components/BilibiliLogin.vue'
import PartSelector from '@/components/PartSelector.vue'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  videoInfo: BilibiliVideo
  sourceUrl: string
}>()

const emit = defineEmits<{
  (e: 'update:videoInfo', value: BilibiliVideo): void
  (e: 'request-reparse'): void
}>()

const store = useAppStore()
const accounts = useAccountsStore()
const message = useMessage()

const downloading = ref(false)
const loadingParts = ref(false)
const showPartSelector = ref(false)
const showLoginModal = ref(false)
const selectedQuality = ref<number | undefined>(undefined)

const contentType = computed<BilibiliContentType>(() => {
  const raw = props.videoInfo.contentType
  if (
    raw === 'bangumi' ||
    raw === 'collection' ||
    raw === 'series' ||
    raw === 'medialist' ||
    raw === 'cheese' ||
    raw === 'gongfang' ||
    raw === 'video'
  ) {
    return raw
  }
  return props.videoInfo.isBangumi ? 'bangumi' : 'video'
})

const isBangumi = computed(() => contentType.value === 'bangumi')
const isCheese = computed(() => contentType.value === 'cheese')
const isGongfang = computed(() => contentType.value === 'gongfang')
const isPlaylist = computed(
  () =>
    contentType.value === 'collection' ||
    contentType.value === 'series' ||
    contentType.value === 'medialist'
)
const isLazyMultiItem = computed(() => contentType.value !== 'video')

const hasMultipleParts = computed(() => (props.videoInfo.parts?.length || 0) > 1)

const currentPart = computed(() => {
  const parts = props.videoInfo.parts || []
  if (parts.length === 0) return null
  const index = props.videoInfo.currentPartIndex ?? 0
  return parts[index] || parts[0]
})

const totalEpisodes = computed(
  () => props.videoInfo.totalEps || props.videoInfo.parts?.length || 0
)

const qualityOptions = computed<{ label: string; value: number }[]>(() => {
  if (isGongfang.value) return []
  const streams = props.videoInfo.streams || []
  if (streams.length > 0) {
    return streams.map((s) => ({
      label: s.qualityName,
      value: s.quality,
    }))
  }
  if (isLazyMultiItem.value) {
    return [{ label: '自动/最高可用', value: 127 }]
  }
  return []
})

const videoIdentityKey = computed(() =>
  [
    props.sourceUrl,
    contentType.value,
    props.videoInfo.bv || '',
    props.videoInfo.av || '',
    props.videoInfo.seasonId ?? '',
    props.videoInfo.orderId || '',
  ].join('|')
)

function syncDefaultQuality(info: BilibiliVideo, preserveSelection: boolean) {
  const kind = info.contentType || (info.isBangumi ? 'bangumi' : 'video')
  const streams = info.streams || []
  if (kind === 'gongfang') {
    selectedQuality.value = undefined
    return
  }
  if (streams.length > 0) {
    if (
      preserveSelection &&
      selectedQuality.value !== undefined &&
      streams.some((s) => s.quality === selectedQuality.value)
    ) {
      return
    }
    selectedQuality.value = streams[0].quality
    return
  }
  if (kind !== 'video') {
    if (!preserveSelection || selectedQuality.value === undefined) {
      selectedQuality.value = 127
    }
    return
  }
  selectedQuality.value = undefined
}

watch(
  videoIdentityKey,
  () => {
    syncDefaultQuality(props.videoInfo, false)
    showPartSelector.value = false
  },
  { immediate: true }
)

watch(
  () => props.videoInfo.streams,
  () => {
    syncDefaultQuality(props.videoInfo, true)
  }
)

const selectedStreamSize = computed(() => {
  if (selectedQuality.value === undefined) return null
  const stream = (props.videoInfo.streams || []).find(
    (s) => s.quality === selectedQuality.value
  )
  return stream?.size || null
})

function seasonTypeName(type?: number) {
  const map: Record<number, string> = {
    1: '番剧',
    2: '电影',
    3: '纪录片',
    4: '国创',
    5: '电视剧',
    7: '综艺',
  }
  return type ? map[type] || '番剧' : '番剧'
}

const contentTypeLabel = computed(() => {
  switch (contentType.value) {
    case 'bangumi':
      return seasonTypeName(props.videoInfo.seasonType)
    case 'collection':
      return '合集'
    case 'series':
      return '系列'
    case 'medialist':
      return '播单'
    case 'cheese':
      return '课堂'
    case 'gongfang':
      return '工坊'
    default:
      return '视频'
  }
})

const primaryDownloadLabel = computed(() => {
  if (isGongfang.value) return '打包下载全部 (ZIP)'
  if (isBangumi.value) return '下载当前集'
  if (isCheese.value) return '下载当前课时'
  if (isPlaylist.value) return '下载首个视频'
  if (loadingParts.value) return '加载分P信息...'
  return hasMultipleParts.value ? '选择分P下载' : '下载视频'
})

const expandAllLabel = computed(() => {
  if (isGongfang.value) return `选择文件下载 (${totalEpisodes.value})`
  if (isBangumi.value) return `展开全部 ${totalEpisodes.value} 集`
  if (isCheese.value) return `展开全部 ${totalEpisodes.value} 课`
  return `展开全部 ${totalEpisodes.value} 个视频`
})

const multiItemCountTag = computed(() => {
  if (isGongfang.value) return `共 ${totalEpisodes.value} 个文件`
  if (isBangumi.value) return `共 ${totalEpisodes.value} 集`
  if (isCheese.value) return `共 ${totalEpisodes.value} 课`
  if (isPlaylist.value) return `共 ${totalEpisodes.value} 个视频`
  return `共 ${props.videoInfo.parts?.length || 0} P`
})

const multiItemHint = computed(() => {
  if (isGongfang.value) return '支持整单打包为 ZIP，也可展开选择单个文件下载'
  if (isBangumi.value) return '默认下载当前集，也可展开整季多选'
  if (isCheese.value) return '默认下载当前课时，也可展开课程列表多选'
  if (isPlaylist.value) return '默认下载首个视频，也可展开列表多选批量下载'
  return '点击下载按钮选择要下载的分P'
})

const noStreamsHint = computed(() => {
  if (isCheese.value) {
    return '当前课时可能需要登录、购买课程，或暂不可播放；也可以展开课程列表选择其他试看/已购课时。'
  }
  if (isPlaylist.value) {
    return '当前视频暂无可用清晰度，可能需要登录或受限；也可以展开列表选择其他视频。'
  }
  return '当前集可能需要登录、开通大会员，或暂不可播放；也可以展开整季选择其他可播放剧集。'
})

function badgeTagType(badge?: string): 'default' | 'info' | 'success' | 'warning' {
  if (badge === '会员' || badge === '付费') return 'warning'
  if (badge === '限免' || badge === '试看') return 'success'
  if (badge === '预告') return 'info'
  return 'default'
}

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

async function openPartSelector() {
  const requestUrl = props.sourceUrl
  if (!isLazyMultiItem.value) {
    const hasPartStreams = (props.videoInfo.parts || []).some(
      (p) => p.streams && p.streams.length > 0
    )
    if (!hasPartStreams) {
      loadingParts.value = true
      try {
        const fullInfo = (await GetBilibiliVideoInfoWithAllParts(
          requestUrl
        )) as BilibiliVideo
        if (props.sourceUrl !== requestUrl) return
        emit('update:videoInfo', fullInfo)
      } catch (e) {
        if (props.sourceUrl !== requestUrl) return
        console.error('Failed to load parts info:', e)
      } finally {
        loadingParts.value = false
      }
    }
  }
  if (props.sourceUrl !== requestUrl) return
  showPartSelector.value = true
}

async function downloadVideo() {
  if (downloading.value) return
  if (!isGongfang.value && selectedQuality.value === undefined) {
    message.warning('当前内容没有可用清晰度，可能需要登录或大会员权限')
    return
  }

  if (hasMultipleParts.value && !isLazyMultiItem.value) {
    await openPartSelector()
    return
  }

  downloading.value = true
  try {
    await DownloadBilibiliVideo(
      props.sourceUrl,
      isGongfang.value ? 0 : (selectedQuality.value as number)
    )
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value = false
  }
}

async function downloadSelectedParts(partIndices: number[]) {
  if (downloading.value) return
  if (!isGongfang.value && selectedQuality.value === undefined) return

  downloading.value = true
  try {
    const quality = isGongfang.value ? 0 : (selectedQuality.value as number)
    for (const partIndex of partIndices) {
      await DownloadBilibiliPart(props.sourceUrl, partIndex, quality)
    }
    const unit = isGongfang.value
      ? '个文件'
      : isBangumi.value
        ? '个剧集'
        : isCheese.value
          ? '节课时'
          : isPlaylist.value
            ? '个视频'
            : '个分P'
    message.success(`已添加 ${partIndices.length} ${unit}到下载队列`)
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value = false
  }
}

function handleLogin(info: BilibiliUserInfo) {
  accounts.setBilibiliUser(info)
  showLoginModal.value = false
  message.info('已登录 B站，正在重新解析以获取更高画质...')
  emit('request-reparse')
}

function handleLogout() {
  accounts.clearBilibili()
}
</script>

<template>
  <div class="space-y-4">
    <!-- Contextual Warnings -->
    <NAlert
      v-if="!store.ffmpegAvailable && !isGongfang"
      type="warning"
      title="FFmpeg 未安装"
      :bordered="false"
    >
      下载高清 B站音视频流需要 FFmpeg 进行无损混流，可在「设置 → 账号与组件」中查看或安装。
    </NAlert>

    <!-- Main Detail Card -->
    <div class="ed-card p-5">
      <div class="flex flex-col md:flex-row gap-5">
        <!-- 16:9 Cover -->
        <div class="w-full md:w-[300px] flex-shrink-0">
          <div class="relative aspect-video rounded-[11px] overflow-hidden bg-inset border border-border">
            <ProxiedImage
              v-if="videoInfo.cover"
              :src="videoInfo.cover"
              :alt="videoInfo.title"
              class="w-full h-full"
            >
              <template #placeholder>
                <PlayCircleOutline class="w-12 h-12 text-text-tertiary opacity-50" />
              </template>
            </ProxiedImage>
            <div v-else class="w-full h-full flex items-center justify-center">
              <PlayCircleOutline class="w-12 h-12 text-text-tertiary opacity-50" />
            </div>

            <div class="absolute top-2.5 left-2.5 flex items-center gap-1.5">
              <span class="px-2 py-0.5 rounded-md text-[11px] font-semibold bg-black/70 text-white backdrop-blur-sm">
                {{ contentTypeLabel }}
              </span>
              <span
                v-if="hasMultipleParts || isGongfang"
                class="px-2 py-0.5 rounded-md text-[11px] font-medium bg-black/65 text-white/90 tabular-nums backdrop-blur-sm"
              >
                {{ multiItemCountTag }}
              </span>
            </div>

            <span
              v-if="videoInfo.duration > 0"
              class="absolute bottom-2 right-2 px-2 py-0.5 rounded-md text-[11px] font-mono tabular-nums bg-black/75 text-white"
            >
              {{ formatDuration(videoInfo.duration) }}
            </span>
          </div>
        </div>

        <!-- Info & Actions -->
        <div class="flex-1 min-w-0 flex flex-col">
          <div class="flex items-center justify-between gap-2 flex-wrap mb-2">
            <div class="flex items-center gap-1.5 flex-wrap">
              <span class="ed-pill ed-pill-bilibili font-semibold">B站 · {{ contentTypeLabel }}</span>
              <span v-if="videoInfo.bv" class="ed-pill font-mono">{{ videoInfo.bv }}</span>
              <span v-else-if="videoInfo.orderId" class="ed-pill font-mono">订单 {{ videoInfo.orderId }}</span>
              <NTag
                v-if="isLazyMultiItem && !isGongfang && currentPart?.badge"
                size="tiny"
                :type="badgeTagType(currentPart.badge)"
              >
                {{ currentPart.badge }}
              </NTag>
            </div>

            <button
              v-if="!accounts.bilibiliLoggedIn && !isGongfang"
              type="button"
              class="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium bg-[var(--plat-bilibili-soft)] text-[var(--plat-bilibili)] border-0 cursor-pointer hover:opacity-90 transition-opacity"
              @click="showLoginModal = true"
            >
              <LogInOutline class="w-3.5 h-3.5" />
              登录解锁 1080P / 4K
            </button>
          </div>

          <h3 class="text-[17px] font-semibold tracking-tight leading-snug mb-1.5">
            {{ videoInfo.title }}
          </h3>

          <div
            v-if="isLazyMultiItem && !isGongfang && currentPart"
            class="text-xs text-text-secondary mb-2"
          >
            当前定位：{{ currentPart.partName }}
          </div>

          <div class="flex items-center gap-4 text-xs text-text-secondary flex-wrap mb-3">
            <span class="inline-flex items-center gap-1">
              <PersonOutline class="w-3.5 h-3.5" />
              {{ videoInfo.author }}
            </span>
            <span v-if="videoInfo.duration > 0" class="inline-flex items-center gap-1 tabular-nums">
              <TimeOutline class="w-3.5 h-3.5" />
              {{ formatDuration(videoInfo.duration) }}
            </span>
          </div>

          <p v-if="videoInfo.desc" class="text-xs text-text-secondary line-clamp-2 mb-4 leading-relaxed">
            {{ videoInfo.desc }}
          </p>

          <NAlert
            v-if="!isGongfang && (videoInfo.streams || []).length === 0"
            type="warning"
            class="mb-4"
            title="暂无可用清晰度"
            :bordered="false"
          >
            {{ noStreamsHint }}
          </NAlert>

          <!-- Action Bar -->
          <div class="mt-auto pt-3.5 border-t border-border flex items-center justify-between gap-3 flex-wrap">
            <div v-if="!isGongfang" class="flex items-center gap-2">
              <span class="text-xs text-text-secondary">画质</span>
              <NSelect
                v-model:value="selectedQuality"
                :options="qualityOptions"
                size="small"
                style="width: 164px"
              />
              <span v-if="selectedStreamSize" class="text-xs text-text-secondary font-mono tabular-nums">
                {{ formatFileSize(selectedStreamSize) }}
              </span>
            </div>
            <div v-else class="text-xs text-text-secondary">
              工坊素材将打包保存为 ZIP 或按单文件下载
            </div>

            <div class="flex items-center gap-2">
              <NButton
                v-if="(isGongfang && (videoInfo.parts?.length || 0) > 0) || (isLazyMultiItem && hasMultipleParts)"
                size="medium"
                :loading="loadingParts"
                @click="openPartSelector"
              >
                <template #icon>
                  <ListOutline class="w-4 h-4" />
                </template>
                {{ expandAllLabel }}
              </NButton>

              <NButton
                type="primary"
                size="medium"
                :loading="downloading || loadingParts"
                :disabled="!isGongfang && selectedQuality === undefined"
                @click="downloadVideo"
              >
                <template #icon>
                  <CloudDownloadOutline class="w-4 h-4" />
                </template>
                {{ primaryDownloadLabel }}
              </NButton>
            </div>
          </div>

          <div
            v-if="hasMultipleParts || isGongfang"
            class="mt-2.5 flex items-center gap-2 text-xs text-text-tertiary"
          >
            <ListOutline class="w-3.5 h-3.5 flex-shrink-0" />
            <span>{{ multiItemHint }}</span>
          </div>
        </div>
      </div>
    </div>

    <PartSelector
      v-model:show="showPartSelector"
      :parts="videoInfo.parts || []"
      :video-title="videoInfo.title"
      :streams="videoInfo.streams || []"
      :is-bangumi="videoInfo.isBangumi"
      :content-type="contentType"
      :current-part-index="videoInfo.currentPartIndex"
      v-model:selected-quality="selectedQuality"
      @select="downloadSelectedParts"
    />

    <BilibiliLogin
      v-model:show="showLoginModal"
      @login="handleLogin"
      @logout="handleLogout"
    />
  </div>
</template>
