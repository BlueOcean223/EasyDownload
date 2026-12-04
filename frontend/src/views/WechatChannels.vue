<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import {
  NAlert,
  NButton,
  NEmpty,
  NInput,
  NModal,
  NSelect,
  NSpin,
  NTooltip,
  useMessage,
} from 'naive-ui'
import {
  CheckmarkCircleOutline,
  CloudDownloadOutline,
  LockClosedOutline,
  PlayCircleOutline,
  PlayOutline,
  RadioOutline,
  SearchOutline,
  ShieldCheckmarkOutline,
  StarOutline,
  StopOutline,
  TrashOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import type { DetectedVideo } from '@/types'
import { CanRestartAsAdmin, IsAdmin, RestartAsAdmin } from '../../wailsjs/go/main/App'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { getErrorMessage, isPermissionError } from '@/utils/errors'

const store = useAppStore()
const message = useMessage()

const searchQuery = ref('')
const downloading = ref<Set<string>>(new Set())
const selectedQualities = reactive<Record<string, string>>({})

// On-demand MITM setup state (only shown when visiting WeChat Channels).
// Latch onboarding open once shown so completing Step 1 (CA install) keeps Step 2
// (Start Proxy) visible instead of abruptly unmounting the onboarding card.
const skippedOnboarding = ref(false)
const forceShowGuide = ref(false)
const onboardingLatched = ref(
  !store.certInstalled &&
    !store.proxyRunning &&
    store.detectedVideos.length === 0 &&
    !store.dontRemindCertWizard
)
const installingCert = ref(false)
const certError = ref('')
const togglingProxy = ref(false)
const showAdminDialog = ref(false)
const restartingAdmin = ref(false)

const showMitmOnboarding = computed(() => {
  if (forceShowGuide.value) return true
  if (store.proxyRunning || store.detectedVideos.length > 0) return false
  if (skippedOnboarding.value || store.dontRemindCertWizard) return false
  return onboardingLatched.value || !store.certInstalled
})

const proxyPort = computed(() => store.settings?.proxyPort || 8899)

function getQualityOptions(video: DetectedVideo) {
  return video.candidates.map((candidate) => ({
    label: candidate.label,
    value: candidate.id,
  }))
}

function getDefaultQuality(video: DetectedVideo): string {
  return (
    video.candidates.find((candidate) => candidate.default)?.id ||
    video.candidates[0]?.id ||
    ''
  )
}

function getSelectedQuality(video: DetectedVideo): string {
  const selectedId = selectedQualities[video.id]
  if (
    selectedId !== undefined &&
    video.candidates.some((candidate) => candidate.id === selectedId)
  ) {
    return selectedId
  }
  return getDefaultQuality(video)
}

function getSelectedCandidate(video: DetectedVideo) {
  const selectedId = getSelectedQuality(video)
  return (
    video.candidates.find((candidate) => candidate.id === selectedId) ||
    video.candidates.find((candidate) => candidate.default) ||
    video.candidates[0]
  )
}

const filteredVideos = computed(() => {
  const videos = [...store.detectedVideos]
  if (!searchQuery.value.trim()) return videos
  const query = searchQuery.value.trim().toLowerCase()
  return videos.filter(
    (v) =>
      v.title.toLowerCase().includes(query) ||
      v.author?.toLowerCase().includes(query)
  )
})

function isCurrentVideo(video: DetectedVideo) {
  return Boolean(video.isCurrent)
}

function platformLabel(video: DetectedVideo) {
  if (video.platform === 'wechat') return '视频号'
  if (video.platform === 'bilibili') return 'B站'
  return video.platform || video.source
}

function detectedFileSize(video: DetectedVideo) {
  return getSelectedCandidate(video)?.sizeBytes || 0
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

async function installCertificate() {
  installingCert.value = true
  certError.value = ''
  try {
    await store.installCertificate()
    // Keep onboarding open so the user can proceed directly to Step 2 (Start Proxy).
    onboardingLatched.value = true
    message.success('CA 证书安装成功')
  } catch (e) {
    const errorMsg = getErrorMessage(e, '证书安装失败')
    const permissionError = isPermissionError(errorMsg)
    let isAdmin = false
    try {
      isAdmin = await IsAdmin()
    } catch {
      certError.value = errorMsg
      message.error(errorMsg)
      return
    }

    if (permissionError && !isAdmin) {
      let canRestart = false
      try {
        canRestart = await CanRestartAsAdmin()
      } catch {
        certError.value = errorMsg
        message.error(errorMsg)
        return
      }
      if (canRestart) {
        showAdminDialog.value = true
        return
      }
    }

    certError.value = errorMsg
    message.error(errorMsg)
  } finally {
    installingCert.value = false
  }
}

async function restartAsAdmin() {
  restartingAdmin.value = true
  try {
    await RestartAsAdmin()
  } catch (e) {
    message.error('无法以管理员身份重启: ' + getErrorMessage(e, '未知错误'))
    showAdminDialog.value = false
  } finally {
    restartingAdmin.value = false
  }
}

function cancelAdminRestart() {
  showAdminDialog.value = false
  certError.value = '安装 CA 证书需要管理员权限，请以管理员身份运行应用后重试'
}

async function toggleProxy() {
  if (!store.proxyRunning && !store.certInstalled) {
    forceShowGuide.value = true
    message.warning('请先完成 CA 证书安装，再启动视频号本地代理')
    return
  }

  togglingProxy.value = true
  try {
    await store.toggleProxy()
    if (store.proxyRunning) {
      forceShowGuide.value = false
      onboardingLatched.value = false
      message.success('视频号本地代理已启动')
    } else {
      message.info('视频号本地代理已停止')
    }
  } catch (e) {
    message.error(getErrorMessage(e, '切换代理状态失败'))
  } finally {
    togglingProxy.value = false
  }
}

function skipGuideForSession() {
  forceShowGuide.value = false
  onboardingLatched.value = false
  skippedOnboarding.value = true
}

async function dontRemindGuide() {
  try {
    await store.setDontRemindCertWizard(true)
    forceShowGuide.value = false
    onboardingLatched.value = false
    skippedOnboarding.value = true
  } catch (e) {
    message.error(getErrorMessage(e, '保存设置失败'))
  }
}

async function downloadVideo(video: DetectedVideo) {
  if (downloading.value.has(video.id)) return
  downloading.value.add(video.id)
  try {
    await store.downloadDetectedVideo(video, getSelectedQuality(video))
    message.success('已添加到下载队列')
  } catch (e) {
    message.error(getErrorMessage(e, '下载失败'))
  } finally {
    downloading.value.delete(video.id)
  }
}

async function clearAll() {
  try {
    await store.clearVideos()
    message.success('已清空嗅探列表')
  } catch (e) {
    message.error(getErrorMessage(e, '清空列表失败'))
  }
}
</script>

<template>
  <div class="wechat-page h-full flex flex-col overflow-hidden">
    <!-- First-Visit On-Demand MITM Onboarding View -->
    <div v-if="showMitmOnboarding" class="flex-1 min-h-0 overflow-y-auto px-6 py-8">
      <div class="max-w-[780px] mx-auto space-y-5">
        <div class="flex items-start justify-between gap-4 flex-wrap">
          <div>
            <div class="flex items-center gap-2 mb-2">
              <span class="ed-pill ed-pill-wechat font-semibold">视频号嗅探</span>
              <span class="ed-pill">首次访问按需配置</span>
            </div>
            <h2 class="text-[22px] font-bold tracking-tight">启用微信视频号 HTTPS 嗅探</h2>
            <p class="text-sm text-text-secondary mt-1">
              仅用于嗅探微信 PC 端视频号加密流。B站、抖音与小红书链接下载不需要此配置。
            </p>
          </div>
        </div>

        <div class="ed-card p-6 space-y-5">
          <div class="flex items-center gap-3.5">
            <div class="w-11 h-11 rounded-xl flex items-center justify-center flex-shrink-0 bg-[var(--plat-wechat-soft)] text-[var(--plat-wechat)]">
              <ShieldCheckmarkOutline class="w-6 h-6" />
            </div>
            <div>
              <div class="text-sm font-semibold">严格白名单本地代理 · 仅处理视频号页面与脚本</div>
              <p class="text-xs text-text-secondary mt-0.5">
                本地监听 <code class="font-mono text-text-primary">127.0.0.1:{{ proxyPort }}</code>，其余域名与视频流直连透传；开启后顶栏将显示绿色胶囊提示，用完一键关闭。
              </p>
            </div>
          </div>

          <NAlert v-if="certError" type="error" :show-icon="true" :bordered="false">
            {{ certError }}
          </NAlert>

          <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
            <!-- Step 1: Install CA -->
            <div class="ed-inset p-4 flex flex-col justify-between gap-4">
              <div>
                <div class="flex items-center justify-between gap-2 mb-2.5">
                  <span class="text-xs font-mono font-bold text-[var(--plat-wechat)]">STEP 01</span>
                  <span
                    class="ed-pill"
                    :class="store.certInstalled ? 'ed-pill-success' : 'ed-pill-warning'"
                  >
                    <CheckmarkCircleOutline v-if="store.certInstalled" class="w-3.5 h-3.5" />
                    {{ store.certInstalled ? '证书已信任' : '未安装' }}
                  </span>
                </div>
                <h3 class="text-sm font-semibold mb-1">安装本地 CA 根证书</h3>
                <p class="text-xs text-text-secondary leading-relaxed">
                  Windows 下需管理员授权（支持一键提权重启）；macOS 下会弹出系统密码框以写入钥匙串信任。
                </p>
              </div>

              <div>
                <NButton
                  type="primary"
                  size="medium"
                  :loading="installingCert"
                  :disabled="store.certInstalled"
                  @click="installCertificate"
                >
                  {{ store.certInstalled ? '已完成证书安装' : '安装 CA 证书' }}
                </NButton>
              </div>
            </div>

            <!-- Step 2: Start Local Proxy -->
            <div class="ed-inset p-4 flex flex-col justify-between gap-4">
              <div>
                <div class="flex items-center justify-between gap-2 mb-2.5">
                  <span class="text-xs font-mono font-bold text-text-tertiary">STEP 02</span>
                  <span class="ed-pill font-mono">:{{ proxyPort }}</span>
                </div>
                <h3 class="text-sm font-semibold mb-1">启动代理并打开微信 PC 端</h3>
                <p class="text-xs text-text-secondary leading-relaxed">
                  完成证书信任后即可启动嗅探，在电脑版微信中播放任意视频号内容即可自动捕获与解密下载。
                </p>
              </div>

              <div>
                <NButton
                  :type="store.certInstalled ? 'primary' : 'default'"
                  size="medium"
                  :loading="togglingProxy"
                  :disabled="!store.certInstalled"
                  @click="toggleProxy"
                >
                  <template #icon>
                    <PlayOutline class="w-4 h-4" />
                  </template>
                  立即启动视频号嗅探
                </NButton>
              </div>
            </div>
          </div>

          <div class="pt-4 border-t border-border flex items-center justify-between gap-3 flex-wrap text-xs text-text-tertiary">
            <span>也可随时在「设置 → 视频号代理与证书」中卸载证书或配置上游代理链。</span>
            <div class="flex items-center gap-2">
              <NButton size="small" quaternary @click="skipGuideForSession">
                暂时跳过
              </NButton>
              <NButton size="small" quaternary @click="dontRemindGuide">
                不再提示
              </NButton>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Active / Standard WeChat Channels Sniffer View -->
    <template v-else>
      <!-- Header Control Bar -->
      <div class="flex-shrink-0 px-6 py-4 bg-chrome/60 border-b border-border">
        <div class="max-w-[1040px] mx-auto flex items-center justify-between gap-4 flex-wrap">
          <div class="flex items-center gap-3 flex-wrap">
            <div
              class="w-9 h-9 rounded-[10px] flex items-center justify-center flex-shrink-0"
              :class="store.proxyRunning ? 'bg-[var(--plat-wechat-soft)] text-[var(--plat-wechat)]' : 'bg-surface-2 text-text-secondary'"
            >
              <RadioOutline class="w-5 h-5" />
            </div>

            <div>
              <div class="flex items-center gap-2 flex-wrap">
                <h2 class="text-[15px] font-semibold">视频号嗅探</h2>
                <span
                  class="ed-pill"
                  :class="store.proxyRunning ? 'ed-pill-success' : ''"
                >
                  <span v-if="store.proxyRunning" class="ed-pulse-dot" />
                  {{ store.proxyRunning ? `监听 :${proxyPort}` : '代理未启动' }}
                </span>

                <button
                  v-if="!store.certInstalled"
                  type="button"
                  class="ed-pill ed-pill-warning border-0 cursor-pointer hover:opacity-90"
                  @click="forceShowGuide = true"
                >
                  未安装证书 · 点击配置
                </button>
              </div>
              <p class="text-xs text-text-secondary mt-0.5">
                {{
                  store.proxyRunning
                    ? '正在监听微信 PC 端视频号流量，播放即自动捕获'
                    : '启动本地代理后打开电脑版微信浏览视频号，用完可随时关闭'
                }}
              </p>
            </div>
          </div>

          <div class="flex items-center gap-2.5 flex-wrap">
            <NInput
              v-model:value="searchQuery"
              placeholder="搜索已捕获视频..."
              clearable
              size="small"
              style="width: 196px"
            >
              <template #prefix>
                <SearchOutline class="w-4 h-4 text-text-tertiary" />
              </template>
            </NInput>

            <NTooltip>
              <template #trigger>
                <NButton
                  size="small"
                  quaternary
                  :disabled="store.detectedVideos.length === 0"
                  @click="clearAll"
                >
                  <template #icon>
                    <TrashOutline class="w-4 h-4" />
                  </template>
                </NButton>
              </template>
              清空列表
            </NTooltip>

            <NButton
              size="small"
              :type="store.proxyRunning ? 'error' : 'primary'"
              :secondary="store.proxyRunning"
              :loading="togglingProxy"
              @click="toggleProxy"
            >
              <template #icon>
                <NSpin v-if="togglingProxy" :size="14" />
                <StopOutline v-else-if="store.proxyRunning" class="w-4 h-4" />
                <PlayOutline v-else class="w-4 h-4" />
              </template>
              {{ store.proxyRunning ? '停止代理' : '启动代理' }}
            </NButton>
          </div>
        </div>
      </div>

      <!-- Content Area -->
      <div class="flex-1 min-h-0 overflow-y-auto px-6 py-6">
        <div class="max-w-[1040px] mx-auto h-full">
          <!-- Empty State -->
          <div
            v-if="filteredVideos.length === 0"
            class="h-full min-h-[340px] flex items-center justify-center"
          >
            <NEmpty
              :description="
                searchQuery.trim()
                  ? '没有匹配的视频'
                  : store.proxyRunning
                    ? '等待微信 PC 端播放视频号...'
                    : '视频号代理尚未启动'
              "
            >
              <template #icon>
                <component
                  :is="store.proxyRunning ? RadioOutline : PlayCircleOutline"
                  class="w-12 h-12 text-text-tertiary opacity-50"
                />
              </template>
              <template #extra>
                <div class="flex flex-col items-center gap-3 mt-1">
                  <p class="text-xs text-text-secondary">
                    {{
                      searchQuery.trim()
                        ? '请尝试调整搜索关键词'
                        : store.proxyRunning
                          ? '打开微信 PC 端进入视频号并播放视频，系统将自动捕获并展示在这里'
                          : '点击下方按钮启动本地代理，即可捕获微信 PC 端正在播放的视频号'
                    }}
                  </p>
                  <div v-if="!store.proxyRunning && !searchQuery.trim()" class="flex items-center gap-2">
                    <NButton
                      v-if="!store.certInstalled"
                      type="primary"
                      size="medium"
                      @click="forceShowGuide = true"
                    >
                      <template #icon>
                        <ShieldCheckmarkOutline class="w-4 h-4" />
                      </template>
                      配置 CA 证书与代理
                    </NButton>
                    <NButton
                      v-else
                      type="primary"
                      size="medium"
                      :loading="togglingProxy"
                      @click="toggleProxy"
                    >
                      <template #icon>
                        <PlayOutline class="w-4 h-4" />
                      </template>
                      启动视频号代理
                    </NButton>
                  </div>
                </div>
              </template>
            </NEmpty>
          </div>

          <!-- Detected Video Grid -->
          <div v-else class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4 pb-6">
            <div
              v-for="video in filteredVideos"
              :key="video.id"
              class="ed-card overflow-hidden flex flex-col transition-all duration-150 hover:border-border-strong"
              :class="{ 'current-video-card': isCurrentVideo(video) }"
            >
              <!-- Cover -->
              <div class="relative aspect-[16/10] bg-inset overflow-hidden">
                <ProxiedImage
                  v-if="video.coverUrl"
                  :src="video.coverUrl"
                  :alt="video.title"
                  class="w-full h-full"
                />
                <div v-else class="w-full h-full flex items-center justify-center">
                  <PlayCircleOutline class="w-10 h-10 text-text-tertiary opacity-50" />
                </div>

                <!-- Top-left badges -->
                <div class="absolute top-2.5 left-2.5 flex items-center gap-1.5 flex-wrap">
                  <span
                    v-if="isCurrentVideo(video)"
                    class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-semibold bg-[var(--plat-wechat)] text-[#041a0d]"
                  >
                    <StarOutline class="w-3 h-3" />
                    当前播放
                  </span>
                  <span
                    v-else
                    class="px-2 py-0.5 rounded-md text-[11px] font-medium bg-black/70 text-white backdrop-blur-sm"
                  >
                    {{ platformLabel(video) }}
                  </span>

                  <NTooltip v-if="getSelectedCandidate(video)?.encrypted">
                    <template #trigger>
                      <span class="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-black/70 text-amber-300 backdrop-blur-sm">
                        <LockClosedOutline class="w-3 h-3" />
                        加密
                      </span>
                    </template>
                    视频已加密，下载时将自动无损解密
                  </NTooltip>
                </div>

                <span
                  v-if="video.durationMs"
                  class="absolute bottom-2 right-2 px-2 py-0.5 rounded-md text-[11px] font-mono tabular-nums bg-black/75 text-white"
                >
                  {{ formatDuration(video.durationMs) }}
                </span>
              </div>

              <!-- Info -->
              <div class="p-3.5 flex-1 flex flex-col">
                <h3
                  class="text-[13px] font-semibold leading-snug line-clamp-2 min-h-[36px] mb-2"
                  :title="video.title"
                >
                  {{ video.title || '未知标题' }}
                </h3>

                <div class="flex items-center justify-between gap-2 text-xs text-text-secondary mb-3">
                  <span class="truncate">{{ video.author || '未知作者' }}</span>
                  <div class="flex items-center gap-2 flex-shrink-0 font-mono tabular-nums text-[11px] text-text-tertiary">
                    <span v-if="video.width && video.height">{{ video.width }}×{{ video.height }}</span>
                    <span v-if="detectedFileSize(video)">{{ formatFileSize(detectedFileSize(video)) }}</span>
                  </div>
                </div>

                <div class="mt-auto pt-2.5 border-t border-border flex items-center justify-between gap-2">
                  <div v-if="getQualityOptions(video).length > 1" class="flex-1 min-w-0">
                    <NSelect
                      :value="getSelectedQuality(video)"
                      :options="getQualityOptions(video)"
                      size="tiny"
                      @update:value="(val: string) => (selectedQualities[video.id] = val)"
                    />
                  </div>
                  <span v-else class="ed-pill text-[11px]">
                    {{ getQualityOptions(video)[0]?.label || '无可用资源' }}
                  </span>

                  <NButton
                    type="primary"
                    size="tiny"
                    :loading="downloading.has(video.id)"
                    :disabled="!getSelectedQuality(video)"
                    @click.stop="downloadVideo(video)"
                  >
                    <template #icon>
                      <CloudDownloadOutline class="w-3.5 h-3.5" />
                    </template>
                    下载
                  </NButton>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </template>

    <!-- Windows Admin Restart Dialog -->
    <NModal
      v-model:show="showAdminDialog"
      preset="dialog"
      title="需要管理员权限"
      positive-text="以管理员身份重启"
      negative-text="取消"
      :positive-button-props="{ loading: restartingAdmin }"
      @positive-click="restartAsAdmin"
      @negative-click="cancelAdminRestart"
    >
      <p class="text-sm">安装 CA 证书需要管理员权限，是否以管理员身份重启应用？</p>
      <p class="text-text-secondary text-xs mt-2">
        系统将弹出 UAC 授权提示。
      </p>
    </NModal>
  </div>
</template>

<style scoped>
.current-video-card {
  border-color: var(--plat-wechat);
  box-shadow: 0 0 0 1px var(--plat-wechat), var(--shadow-card);
}
</style>
