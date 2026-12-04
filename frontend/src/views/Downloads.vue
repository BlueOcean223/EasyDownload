<script setup lang="ts">
import { computed, ref } from 'vue'
import { NAlert, NButton, NEmpty, useMessage } from 'naive-ui'
import {
  AlertCircleOutline,
  CheckmarkCircleOutline,
  CloudDownloadOutline,
  FolderOpenOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import type { DownloadTask } from '@/types'
import { OpenFile } from '../../wailsjs/go/main/App'
import DownloadTaskCard from '@/components/DownloadTaskCard.vue'
import { getErrorMessage } from '@/utils/errors'

type QueueTab = 'downloading' | 'completed' | 'problems'

const store = useAppStore()
const message = useMessage()

function pickInitialTab(): QueueTab {
  if (store.pendingDownloads.length > 0) return 'downloading'
  if (store.problemDownloads.length > 0) return 'problems'
  return 'completed'
}

const activeTab = ref<QueueTab>(pickInitialTab())

const tabs = computed(() => [
  {
    key: 'downloading' as const,
    label: '下载中',
    count: store.pendingDownloads.length,
  },
  {
    key: 'completed' as const,
    label: '已完成',
    count: store.completedDownloads.length,
  },
  {
    key: 'problems' as const,
    label: '失败 / 已取消',
    count: store.problemDownloads.length,
  },
])

const currentTasks = computed(() => {
  if (activeTab.value === 'downloading') return store.pendingDownloads
  if (activeTab.value === 'problems') return store.problemDownloads
  return store.completedDownloads
})

const currentMode = computed<'downloading' | 'completed' | 'problem'>(() => {
  if (activeTab.value === 'downloading') return 'downloading'
  if (activeTab.value === 'problems') return 'problem'
  return 'completed'
})

async function handlePause(task: DownloadTask) {
  try {
    await store.pauseDownloadTask(task.id)
  } catch (e) {
    message.error(getErrorMessage(e, '暂停失败'))
  }
}

async function handleResume(task: DownloadTask) {
  try {
    await store.resumeDownloadTask(task.id)
  } catch (e) {
    message.error(getErrorMessage(e, '恢复失败'))
  }
}

async function handleCancel(task: DownloadTask) {
  try {
    await store.cancelDownloadTask(task.id)
  } catch (e) {
    message.error(getErrorMessage(e, '取消失败'))
  }
}

async function handleRetry(task: DownloadTask) {
  try {
    await store.retryDownloadTask(task.id)
  } catch (e) {
    message.error(getErrorMessage(e, '重试失败'))
  }
}

async function handleRemove(task: DownloadTask) {
  try {
    await store.removeDownloadTask(task.id)
  } catch (e) {
    message.error(getErrorMessage(e, '删除失败'))
  }
}

async function handleOpenFile(task: DownloadTask) {
  const artifact =
    task.artifacts?.find((item) => item.kind === 'final' && item.primary) ??
    task.artifacts?.find((item) => item.kind === 'final')
  const path = artifact?.path || task.outputPolicy?.plannedFinalPath
  if (path) {
    try {
      await OpenFile(path)
    } catch {
      message.error('打开文件失败')
    }
  }
}

async function openDownloadFolder() {
  await store.openFolder()
}
</script>

<template>
  <div class="downloads-page h-full flex flex-col overflow-hidden">
    <!-- Top Filter Bar -->
    <div class="flex-shrink-0 px-6 py-4 bg-chrome/60 border-b border-border">
      <div class="max-w-[920px] mx-auto flex items-center justify-between gap-4 flex-wrap">
        <div class="flex items-center gap-2 flex-wrap">
          <button
            v-for="tab in tabs"
            :key="tab.key"
            type="button"
            class="filter-pill inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full text-xs font-medium cursor-pointer transition-all"
            :class="activeTab === tab.key ? 'is-active' : 'is-idle'"
            @click="activeTab = tab.key"
          >
            <span>{{ tab.label }}</span>
            <span class="font-mono tabular-nums opacity-80">{{ tab.count }}</span>
          </button>
        </div>

        <NButton size="small" @click="openDownloadFolder">
          <template #icon>
            <FolderOpenOutline class="w-4 h-4" />
          </template>
          打开下载目录
        </NButton>
      </div>
    </div>

    <!-- Content -->
    <div class="flex-1 min-h-0 overflow-y-auto px-6 py-6">
      <div class="max-w-[920px] mx-auto space-y-4">
        <NAlert
          v-if="store.legacyDownloadNotice"
          type="warning"
          title="旧版下载记录未导入"
          :bordered="false"
        >
          {{ store.legacyDownloadNotice.message }}
          <div class="mt-1 text-xs font-mono break-all">
            已保留：{{ store.legacyDownloadNotice.legacyPath }}
          </div>
        </NAlert>

        <div
          v-if="currentTasks.length === 0"
          class="min-h-[340px] flex items-center justify-center"
        >
          <NEmpty
            :description="
              activeTab === 'downloading'
                ? '暂无进行中的下载任务'
                : activeTab === 'problems'
                  ? '暂无失败或已取消的任务'
                  : '暂无已完成的下载'
            "
          >
            <template #icon>
              <component
                :is="
                  activeTab === 'downloading'
                    ? CloudDownloadOutline
                    : activeTab === 'problems'
                      ? AlertCircleOutline
                      : CheckmarkCircleOutline
                "
                class="w-12 h-12 text-text-tertiary opacity-50"
              />
            </template>
          </NEmpty>
        </div>

        <div v-else class="space-y-3 pb-6">
          <DownloadTaskCard
            v-for="task in currentTasks"
            :key="task.id"
            :task="task"
            :stop-operation="store.downloadStopOperations[task.id]"
            :mode="currentMode"
            @pause="handlePause"
            @resume="handleResume"
            @cancel="handleCancel"
            @retry="handleRetry"
            @open-file="handleOpenFile"
            @remove="handleRemove"
          />
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.filter-pill.is-idle {
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  color: var(--text-secondary);
}

.filter-pill.is-idle:hover {
  border-color: var(--border-strong);
  color: var(--text-primary);
}

.filter-pill.is-active {
  background: var(--brand);
  border: 1px solid transparent;
  color: var(--brand-fg);
  font-weight: 600;
}
</style>
