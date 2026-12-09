<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  NAlert,
  NButton,
  NModal,
  NProgress,
  NSpace,
  NTag,
  useDialog,
  useMessage,
} from 'naive-ui'
import {
  ArrowUpCircleOutline,
  CloudDownloadOutline,
  OpenOutline,
  RefreshOutline,
  ShieldCheckmarkOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import { useUpdaterStore } from '@/stores/updater'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
}>()

const appStore = useAppStore()
const updater = useUpdaterStore()
const message = useMessage()
const dialog = useDialog()

const actionLoading = ref(false)

interface NoteLine {
  kind: 'heading' | 'bullet' | 'text'
  text: string
}

const parsedNotes = computed<NoteLine[]>(() => {
  const raw = updater.state.update?.releaseNotes?.trim()
  if (!raw) return []
  return raw
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line.length > 0)
    .map((line) => {
      if (/^#{1,4}\s+/.test(line)) {
        return { kind: 'heading' as const, text: line.replace(/^#{1,4}\s+/, '') }
      }
      if (/^[-*•]\s+/.test(line)) {
        return { kind: 'bullet' as const, text: line.replace(/^[-*•]\s+/, '') }
      }
      return { kind: 'text' as const, text: line }
    })
})

const modalTitle = computed(() => {
  switch (updater.state.status) {
    case 'downloading':
      return '正在下载更新'
    case 'verifying':
      return '正在校验更新包'
    case 'ready':
      return '更新已就绪'
    case 'applying':
      return '正在准备重启更新'
    default:
      return '发现新版本'
  }
})

const progressPercent = computed(() => {
  const raw = updater.state.progress?.percent ?? 0
  return Math.max(0, Math.min(100, Math.round(raw * 10) / 10))
})

const runningDownloadCount = computed(() =>
  appStore.downloads.filter((task) => task.status === 'running').length
)

const canDownloadInApp = computed(() => {
  const info = updater.state.update
  return Boolean(info && info.signatureVerified && info.assetName)
})

const publishedDateLabel = computed(() => {
  const raw = updater.state.update?.publishedAt
  if (!raw) return ''
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) return raw
  return date.toLocaleDateString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  })
})

function formatBytes(bytes: number | undefined): string {
  if (!bytes || bytes <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  const idx = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  return `${(bytes / Math.pow(1024, idx)).toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`
}

function formatSpeed(bytesPerSec: number | undefined): string {
  if (!bytesPerSec || bytesPerSec <= 0) return ''
  return `${formatBytes(bytesPerSec)}/s`
}

async function handleDownload() {
  actionLoading.value = true
  try {
    await updater.downloadUpdate()
  } catch (e) {
    message.error(getErrorMessage(e, '下载更新失败'))
  } finally {
    actionLoading.value = false
  }
}

async function handleCancelDownload() {
  try {
    await updater.cancelDownload()
  } catch (e) {
    message.error(getErrorMessage(e, '取消下载失败'))
  }
}

async function runApply() {
  actionLoading.value = true
  try {
    await updater.applyUpdate()
    if (!updater.state.update?.canAutoInstall) {
      message.success('已打开安装包，请按提示完成更新')
    }
  } catch (e) {
    message.error(getErrorMessage(e, '应用更新失败'))
  } finally {
    actionLoading.value = false
  }
}

function handleApply() {
  const autoInstall = Boolean(updater.state.update?.canAutoInstall)
  if (autoInstall && runningDownloadCount.value > 0) {
    dialog.warning({
      title: '仍有正在进行的下载任务',
      content: `当前有 ${runningDownloadCount.value} 个下载任务正在运行。重启更新前会先安全暂停并保存任务进度，重启后可继续下载。是否继续？`,
      positiveText: '安全暂停并更新',
      negativeText: '稍后再说',
      onPositiveClick: () => {
        void runApply()
      },
    })
    return
  }
  void runApply()
}

async function handleIgnore() {
  try {
    await updater.ignoreCurrentUpdate()
    message.info('已忽略此版本，有更新版本时会再次提醒')
  } catch (e) {
    message.error(getErrorMessage(e, '保存忽略版本失败'))
  }
}

function closeModal() {
  if (updater.isApplying) return
  emit('update:show', false)
}
</script>

<template>
  <NModal
    :show="props.show"
    preset="card"
    :title="modalTitle"
    :closable="!updater.isApplying"
    :mask-closable="!updater.isApplying"
    :style="{ width: '540px', maxWidth: '92vw' }"
    @update:show="emit('update:show', $event)"
  >
    <div v-if="updater.state.update" class="space-y-4">
      <!-- Version & Verification Summary -->
      <div class="flex items-center justify-between gap-3 flex-wrap">
        <div class="flex items-center gap-2">
          <ArrowUpCircleOutline class="w-5 h-5 text-accent flex-shrink-0" />
          <span class="font-mono text-sm font-semibold tabular-nums">
            v{{ updater.state.update.currentVersion }} → v{{ updater.state.update.version }}
          </span>
          <span v-if="publishedDateLabel" class="text-xs text-text-tertiary">
            {{ publishedDateLabel }}
          </span>
        </div>

        <div class="flex items-center gap-1.5">
          <NTag
            v-if="updater.state.update.signatureVerified"
            type="success"
            size="tiny"
            :bordered="false"
          >
            <template #icon>
              <ShieldCheckmarkOutline class="w-3 h-3" />
            </template>
            Ed25519 已验签
          </NTag>
          <NTag v-else type="warning" size="tiny" :bordered="false">
            需前往发布页下载
          </NTag>
        </div>
      </div>

      <!-- Release Notes -->
      <div
        v-if="parsedNotes.length > 0"
        class="rounded-[10px] border border-border bg-inset p-3.5 max-h-[240px] overflow-y-auto space-y-1.5 text-xs leading-relaxed"
      >
        <template v-for="(line, index) in parsedNotes" :key="index">
          <div
            v-if="line.kind === 'heading'"
            class="font-semibold text-text-primary pt-1 first:pt-0"
          >
            {{ line.text }}
          </div>
          <div v-else-if="line.kind === 'bullet'" class="flex items-start gap-2 text-text-secondary">
            <span class="text-accent mt-0.5 flex-shrink-0">•</span>
            <span class="break-words">{{ line.text }}</span>
          </div>
          <p v-else class="text-text-secondary break-words m-0">
            {{ line.text }}
          </p>
        </template>
      </div>

      <!-- Manual fallback notice -->
      <NAlert
        v-if="!updater.state.update.canAutoInstall && updater.state.update.manualReason"
        type="info"
        :bordered="false"
      >
        {{ updater.state.update.manualReason }}
      </NAlert>

      <!-- Download / Verify Progress -->
      <div
        v-if="updater.state.status === 'downloading' || updater.state.status === 'verifying'"
        class="space-y-2 rounded-[10px] border border-border bg-inset p-3.5"
      >
        <div class="flex items-center justify-between text-xs">
          <span class="text-text-secondary">
            {{ updater.state.status === 'verifying' ? '正在校验 SHA-256 完整性...' : updater.state.update.assetName }}
          </span>
          <span class="font-mono tabular-nums text-text-secondary">
            {{ formatBytes(updater.state.progress?.bytesLoaded) }} / {{ formatBytes(updater.state.progress?.bytesTotal || updater.state.update.assetSize) }}
            <template v-if="updater.state.status === 'downloading' && formatSpeed(updater.state.progress?.speed)">
              · {{ formatSpeed(updater.state.progress?.speed) }}
            </template>
          </span>
        </div>
        <NProgress
          type="line"
          :percentage="progressPercent"
          :processing="updater.state.status === 'downloading' || updater.state.status === 'verifying'"
          :show-indicator="false"
        />
      </div>

      <!-- Ready Banner -->
      <NAlert
        v-if="updater.state.status === 'ready'"
        type="success"
        :bordered="false"
      >
        <template v-if="updater.state.update.canAutoInstall">
          更新包已通过 Ed25519 与 SHA-256 完整性校验。点击下方按钮将安全关闭代理与任务队列并自动重启升级。
        </template>
        <template v-else>
          安装包已下载并通过 SHA-256 校验，点击下方按钮即可打开安装。
        </template>
      </NAlert>

      <!-- Error Banner -->
      <NAlert
        v-if="updater.state.status === 'error' && updater.state.error"
        type="error"
        :bordered="false"
      >
        {{ updater.state.error }}
      </NAlert>
    </div>

    <div v-else class="py-4 text-center text-sm text-text-secondary">
      当前已是最新版本（v{{ updater.state.currentVersion || appStore.appInfo?.version || '2.1.0' }}）。
    </div>

    <template #footer>
      <div class="flex items-center justify-between gap-2 flex-wrap">
        <NButton text size="small" @click="updater.openReleasePage()">
          <template #icon>
            <OpenOutline class="w-3.5 h-3.5" />
          </template>
          GitHub 发布页
        </NButton>

        <NSpace size="small">
          <template v-if="updater.state.status === 'downloading' || updater.state.status === 'verifying'">
            <NButton size="small" @click="handleCancelDownload">
              取消下载
            </NButton>
          </template>

          <template v-else-if="updater.state.status === 'ready'">
            <NButton size="small" @click="closeModal">
              稍后再说
            </NButton>
            <NButton
              type="primary"
              size="small"
              :loading="actionLoading"
              @click="handleApply"
            >
              <template #icon>
                <RefreshOutline class="w-4 h-4" />
              </template>
              {{ updater.state.update?.canAutoInstall ? '立即重启并更新' : '打开安装包' }}
            </NButton>
          </template>

          <template v-else-if="updater.state.status === 'applying'">
            <NButton type="primary" size="small" loading>
              正在重启并更新...
            </NButton>
          </template>

          <template v-else-if="updater.state.update">
            <NButton
              v-if="updater.state.status === 'available'"
              size="small"
              quaternary
              @click="handleIgnore"
            >
              忽略此版本
            </NButton>
            <NButton size="small" @click="closeModal">
              稍后再说
            </NButton>
            <NButton
              v-if="canDownloadInApp"
              type="primary"
              size="small"
              :loading="actionLoading"
              @click="handleDownload"
            >
              <template #icon>
                <CloudDownloadOutline class="w-4 h-4" />
              </template>
              下载更新{{ updater.state.update.assetSize ? ` (${formatBytes(updater.state.update.assetSize)})` : '' }}
            </NButton>
            <NButton
              v-else
              type="primary"
              size="small"
              @click="updater.openReleasePage()"
            >
              <template #icon>
                <OpenOutline class="w-4 h-4" />
              </template>
              前往发布页下载
            </NButton>
          </template>

          <template v-else>
            <NButton size="small" @click="closeModal">
              关闭
            </NButton>
          </template>
        </NSpace>
      </div>
    </template>
  </NModal>
</template>
