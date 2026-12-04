<script setup lang="ts">
import { computed } from 'vue'
import { NButton, NProgress, NTag, NTooltip } from 'naive-ui'
import {
  CheckmarkCircleOutline,
  CloseOutline,
  CloudDownloadOutline,
  FolderOpenOutline,
  PauseOutline,
  PlayOutline,
  TrashOutline,
} from '@vicons/ionicons5'
import type { DownloadStopReason, DownloadTask, TaskError } from '@/types'
import ProxiedImage from '@/components/ProxiedImage.vue'

const props = defineProps<{
  task: DownloadTask
  mode?: 'downloading' | 'completed' | 'problem'
  stopOperation?: { reason: DownloadStopReason; error?: TaskError }
  actionPending?: boolean
}>()

const emit = defineEmits<{
  (e: 'pause', task: DownloadTask): void
  (e: 'resume', task: DownloadTask): void
  (e: 'retry', task: DownloadTask): void
  (e: 'cancel', task: DownloadTask): void
  (e: 'open-file', task: DownloadTask): void
  (e: 'remove', task: DownloadTask): void
}>()

const isDownloading = computed(
  () =>
    props.mode === 'downloading' ||
    props.task.status === 'running' ||
    props.task.status === 'pending' ||
    props.task.status === 'paused'
)
const isCompleted = computed(
  () => props.mode === 'completed' || props.task.status === 'completed'
)
const isProblem = computed(
  () =>
    props.mode === 'problem' ||
    props.task.status === 'failed' ||
    props.task.status === 'canceled'
)
const isStopping = computed(
  () => Boolean(props.stopOperation) || props.task.executionState === 'stopping'
)
const progress = computed(() => props.task.progressSummary?.percent ?? 0)
const downloaded = computed(() => props.task.progressSummary?.bytesLoaded ?? 0)
const totalBytes = computed(() => props.task.progressSummary?.bytesTotal ?? 0)
const finalArtifact = computed(
  () =>
    props.task.artifacts?.find(
      (artifact) => artifact.kind === 'final' && artifact.primary
    ) ?? props.task.artifacts?.find((artifact) => artifact.kind === 'final')
)
const hasCleanupWarning = computed(
  () => props.task.artifacts?.some((artifact) => artifact.cleanupFailed) ?? false
)
const fileName = computed(
  () =>
    finalArtifact.value?.fileName || props.task.outputPolicy?.plannedFilename || ''
)
const fileSize = computed(() => finalArtifact.value?.size || totalBytes.value)

const platformMeta = computed(() => {
  const source = (props.task.platformId || props.task.displaySource || '').toLowerCase()
  if (source.includes('bilibili')) {
    return { label: 'B站', pillClass: 'ed-pill-bilibili', color: 'var(--plat-bilibili)' }
  }
  if (source.includes('douyin')) {
    return { label: '抖音', pillClass: 'ed-pill-douyin', color: 'var(--plat-douyin)' }
  }
  if (source.includes('xiaohongshu') || source.includes('xhs')) {
    return { label: '小红书', pillClass: 'ed-pill-xhs', color: 'var(--plat-xhs)' }
  }
  if (source.includes('wechat')) {
    return { label: '视频号', pillClass: 'ed-pill-wechat', color: 'var(--plat-wechat)' }
  }
  return { label: '', pillClass: '', color: 'var(--accent)' }
})

function formatBytes(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0) return '--'
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i]
}

function formatSpeed(bytesPerSecond: number) {
  return formatBytes(bytesPerSecond) + '/s'
}

const progressText = computed(() => {
  const task = props.task
  if ((task.progressSummary?.itemsTotal ?? 0) > 0) {
    const completed = task.progressSummary.itemsDone ?? 0
    const total = task.progressSummary.itemsTotal ?? 0
    const sizeText = downloaded.value > 0 ? formatBytes(downloaded.value) : '--'
    return `${completed}/${total} 项 · ${sizeText}`
  }
  if (totalBytes.value > 0) {
    return `${formatBytes(downloaded.value)} / ${formatBytes(totalBytes.value)}`
  }
  if (downloaded.value > 0) {
    return formatBytes(downloaded.value)
  }
  return '准备中...'
})

const completedSizeText = computed(() => {
  const task = props.task
  if ((task.progressSummary?.itemsTotal ?? 0) > 0) {
    const total = task.progressSummary.itemsTotal ?? 0
    const sizeText =
      downloaded.value > 0 ? formatBytes(downloaded.value) : formatBytes(fileSize.value)
    return `${total} 项 · ${sizeText}`
  }
  return formatBytes(fileSize.value)
})

function getStatusType(status: string) {
  switch (status) {
    case 'running':
      return 'info'
    case 'completed':
      return 'success'
    case 'failed':
      return 'error'
    case 'paused':
      return 'warning'
    case 'canceled':
      return 'default'
    default:
      return 'default'
  }
}

function getStatusText(status: string) {
  switch (status) {
    case 'running':
      return '下载中'
    case 'completed':
      return '已完成'
    case 'failed':
      return '失败'
    case 'paused':
      return '已暂停'
    case 'canceled':
      return '已取消'
    case 'pending':
      return '等待中'
    default:
      return status
  }
}
</script>

<template>
  <div class="ed-card px-4 py-3.5 transition-colors hover:border-border-strong">
    <div class="flex items-center gap-4">
      <!-- Cover Thumbnail -->
      <div class="w-[84px] h-[52px] rounded-[9px] bg-inset border border-border overflow-hidden flex-shrink-0">
        <ProxiedImage
          v-if="task.cover"
          :src="task.cover"
          :alt="task.title"
          class="w-full h-full"
        >
          <template #placeholder>
            <component
              :is="isCompleted ? CheckmarkCircleOutline : CloudDownloadOutline"
              :class="[
                'w-5 h-5',
                isCompleted ? 'text-success' : 'text-text-tertiary opacity-60',
              ]"
            />
          </template>
        </ProxiedImage>
        <div v-else class="w-full h-full flex items-center justify-center">
          <component
            :is="isCompleted ? CheckmarkCircleOutline : CloudDownloadOutline"
            :class="[
              'w-5 h-5',
              isCompleted ? 'text-success' : 'text-text-tertiary opacity-60',
            ]"
          />
        </div>
      </div>

      <!-- Info & Progress -->
      <div class="flex-1 min-w-0">
        <div class="flex items-center gap-2 mb-1.5">
          <span
            v-if="platformMeta.label"
            class="ed-pill text-[11px] font-semibold flex-shrink-0"
            :class="platformMeta.pillClass"
          >
            {{ platformMeta.label }}
          </span>
          <span class="text-[13px] font-semibold truncate text-text-primary" :title="task.title">
            {{ task.title }}
          </span>
          <NTag
            v-if="isDownloading || isProblem || isStopping"
            :type="getStatusType(task.status)"
            size="tiny"
            class="flex-shrink-0"
          >
            {{ isStopping ? '正在停止' : getStatusText(task.status) }}
          </NTag>
          <NTooltip v-if="hasCleanupWarning">
            <template #trigger>
              <NTag type="warning" size="tiny" class="flex-shrink-0">有残留文件</NTag>
            </template>
            下载已完成，但部分临时文件未能清理
          </NTooltip>
        </div>

        <!-- Active progress -->
        <template v-if="isDownloading">
          <NProgress
            type="line"
            :percentage="progress"
            :show-indicator="false"
            :height="4"
            :border-radius="999"
            :color="task.status === 'paused' ? 'var(--warning)' : platformMeta.color"
            class="mb-1.5"
          />

          <div class="flex items-center justify-between gap-4 text-xs text-text-secondary font-mono tabular-nums">
            <div class="flex items-center gap-3">
              <span>{{ progressText }}</span>
              <span v-if="task.progressSummary?.stageLabel" class="font-sans text-text-tertiary">
                {{ task.progressSummary.stageLabel }}
              </span>
            </div>
            <div class="flex items-center gap-3">
              <span v-if="task.status === 'running' && task.speed > 0" class="text-text-primary">
                {{ formatSpeed(task.speed) }}
              </span>
              <span>{{ progress.toFixed(1) }}%</span>
            </div>
          </div>
        </template>

        <!-- Completed / Problem info -->
        <template v-else>
          <div class="text-xs text-text-secondary flex items-center gap-2 min-w-0">
            <template v-if="isProblem">
              <span class="text-danger truncate">
                {{
                  task.error ||
                  task.lastErrorDetail?.message ||
                  task.lastError ||
                  (task.status === 'canceled' ? '任务已取消' : '下载失败')
                }}
              </span>
              <span v-if="fileName" class="text-text-tertiary">·</span>
              <span v-if="fileName" class="truncate text-text-tertiary">{{ fileName }}</span>
            </template>
            <template v-else>
              <span class="font-mono tabular-nums flex-shrink-0">{{ completedSizeText }}</span>
              <span v-if="fileName" class="text-text-tertiary">·</span>
              <span v-if="fileName" class="truncate text-text-tertiary" :title="fileName">
                {{ fileName }}
              </span>
            </template>
          </div>
        </template>

        <div v-if="stopOperation?.error" class="mt-1 text-xs text-warning">
          {{ stopOperation.error.message }}
        </div>
      </div>

      <!-- Stopping actions -->
      <div v-if="isStopping" class="flex items-center gap-1 flex-shrink-0">
        <NTooltip v-if="stopOperation?.reason === 'pause'">
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('cancel', task)">
              <CloseOutline class="w-4 h-4" />
            </NButton>
          </template>
          改为取消
        </NTooltip>
        <NTooltip v-if="stopOperation?.reason !== 'task_removal'">
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('remove', task)">
              <TrashOutline class="w-4 h-4" />
            </NButton>
          </template>
          删除并停止
        </NTooltip>
      </div>

      <!-- Downloading actions -->
      <div v-else-if="isDownloading" class="flex items-center gap-1 flex-shrink-0">
        <NTooltip v-if="task.status === 'running'">
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('pause', task)">
              <PauseOutline class="w-4 h-4" />
            </NButton>
          </template>
          暂停
        </NTooltip>

        <NTooltip v-if="task.status === 'paused'">
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('resume', task)">
              <PlayOutline class="w-4 h-4" />
            </NButton>
          </template>
          继续
        </NTooltip>

        <NTooltip>
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('cancel', task)">
              <CloseOutline class="w-4 h-4" />
            </NButton>
          </template>
          取消
        </NTooltip>
      </div>

      <!-- Completed actions -->
      <div v-else-if="isCompleted" class="flex items-center gap-1.5 flex-shrink-0">
        <NTooltip>
          <template #trigger>
            <NButton size="tiny" @click="emit('open-file', task)">
              <template #icon>
                <FolderOpenOutline class="w-3.5 h-3.5" />
              </template>
              打开
            </NButton>
          </template>
          打开文件
        </NTooltip>

        <NTooltip>
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('remove', task)">
              <TrashOutline class="w-4 h-4" />
            </NButton>
          </template>
          删除记录
        </NTooltip>
      </div>

      <!-- Problem actions -->
      <div v-else class="flex items-center gap-1 flex-shrink-0">
        <NTooltip v-if="task.status === 'failed' && task.lastErrorDetail?.retryable && !isStopping">
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('retry', task)">
              <PlayOutline class="w-4 h-4" />
            </NButton>
          </template>
          重试
        </NTooltip>
        <NTooltip>
          <template #trigger>
            <NButton size="tiny" quaternary circle :disabled="actionPending" @click="emit('remove', task)">
              <TrashOutline class="w-4 h-4" />
            </NButton>
          </template>
          删除记录
        </NTooltip>
      </div>
    </div>
  </div>
</template>
