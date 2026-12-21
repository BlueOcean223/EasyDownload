<script setup lang="ts">
import { computed, onActivated, onDeactivated, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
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
  ArrowForwardOutline,
  CheckmarkCircleOutline,
  CloseOutline,
  CloudDownloadOutline,
  CopyOutline,
  FolderOpenOutline,
  KeyOutline,
  LockClosedOutline,
  OpenOutline,
  PlayCircleOutline,
  PlayOutline,
  RadioOutline,
  SearchOutline,
  ShieldCheckmarkOutline,
  SparklesOutline,
  StarOutline,
  StopOutline,
  TrashOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import type { DetectedVideo, ProxyMode } from '@/types'
import {
  CanRestartAsAdmin,
  DecryptWechatVideoFile,
  GetCertPath,
  IsAdmin,
  OpenCertDir,
  OpenFile,
  RestartAsAdmin,
  SelectEncryptedVideoFile,
} from '../../wailsjs/go/main/App'
import { ClipboardSetText } from '../../wailsjs/runtime/runtime'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import { getErrorMessage, isPermissionError } from '@/utils/errors'

const router = useRouter()
const store = useAppStore()
const message = useMessage()

const searchQuery = ref('')
const downloading = ref<Set<string>>(new Set())
const selectedQualities = reactive<Record<string, string>>({})
const dismissCompanionBanner = ref(false)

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

// Proxy diagnostics polling state
let diagTimer: number | null = null
const proxyStartedAtMs = ref<number | null>(null)
const proxyElapsedSec = ref(0)

// Offline video decryption modal state
const showDecryptModal = ref(false)
const decryptFilePath = ref('')
const decryptDecodeKey = ref('')
const decrypting = ref(false)
const decryptError = ref('')
const decryptedOutputPath = ref('')

const isMacOS = computed(() => {
  if (typeof navigator === 'undefined') return false
  return (
    /mac/i.test(navigator.platform || '') ||
    /mac os x|macintosh/i.test(navigator.userAgent || '')
  )
})

const showMitmOnboarding = computed(() => {
  if (forceShowGuide.value) return true
  if (store.proxyRunning || store.detectedVideos.length > 0) return false
  if (skippedOnboarding.value || store.dontRemindCertWizard) return false
  return onboardingLatched.value || !store.certInstalled
})

const proxyPort = computed(() => store.proxyDiagnostics?.proxyPort || store.settings?.proxyPort || 8899)

const activeProxyMode = computed<ProxyMode>(
  () => store.proxyDiagnostics?.proxyMode || store.proxyMode || 'global'
)

const activeProxyModeLabel = computed(() => {
  switch (activeProxyMode.value) {
    case 'pac':
      return 'PAC 分流'
    case 'manual':
      return '仅监听'
    default:
      return '全局代理'
  }
})

const diagConnectTotal = computed(() => store.proxyDiagnostics?.connectTotal ?? 0)
const diagPingsReceived = computed(() => store.proxyDiagnostics?.pingsReceived ?? 0)
const diagJsInjected = computed(() => store.proxyDiagnostics?.jsInjected ?? 0)
const diagTlsErrors = computed(() => store.proxyDiagnostics?.tlsHandshakeErrors ?? 0)
const diagLiveSkipped = computed(() => store.proxyDiagnostics?.liveSkippedCount ?? 0)
const diagAutoUpstream = computed(() => store.proxyDiagnostics?.autoChainedUpstream || '')

const stepTrafficOk = computed(() => diagConnectTotal.value > 0)
const stepInjectOk = computed(() => diagPingsReceived.value > 0 || diagJsInjected.value > 0)
const stepCapturedOk = computed(() => store.detectedVideos.length > 0)

const contextualDiagnostic = computed<{
  type: 'warning' | 'info'
  text: string
  showHomeJump?: boolean
} | null>(() => {
  if (!store.proxyRunning) return null
  if (diagConnectTotal.value > 0 && diagTlsErrors.value > 0) {
    return {
      type: 'warning',
      text: `检测到 ${diagTlsErrors.value} 次 TLS 握手失败，请确认本地 CA 根证书已信任，或完全退出并重启微信 PC 端后再试。`,
    }
  }
  if (proxyElapsedSec.value >= 10 && diagConnectTotal.value === 0) {
    return {
      type: 'warning',
      text: `代理已运行超过 10 秒但尚未收到流量。如开启了 Clash TUN 模式、Windows PAC 冲突或处于「仅监听」模式，请确认微信流量已路由至 127.0.0.1:${proxyPort.value}，或切换代理模式。`,
      showHomeJump: WECHAT_YUANBAO_LINK_ENABLED,
    }
  }
  if (
    proxyElapsedSec.value >= 10 &&
    diagConnectTotal.value > 0 &&
    diagPingsReceived.value === 0 &&
    store.detectedVideos.length === 0
  ) {
    return {
      type: 'warning',
      text: '已收到微信流量但未检测到页面注入回传。可尝试清理微信视频号缓存后重进，或因微信 4.2 LiteApp 灰度暂不支持注入——建议直接复制分享链接去「首页」免证书直下！',
      showHomeJump: WECHAT_YUANBAO_LINK_ENABLED,
    }
  }
  return null
})

function startDiagnosticsPolling() {
  stopDiagnosticsPolling()
  if (!store.proxyRunning) return
  if (proxyStartedAtMs.value === null) {
    proxyStartedAtMs.value = Date.now()
    proxyElapsedSec.value = 0
  }
  void store.refreshProxyDiagnostics()
  diagTimer = window.setInterval(() => {
    if (!store.proxyRunning) {
      stopDiagnosticsPolling()
      return
    }
    if (proxyStartedAtMs.value !== null) {
      proxyElapsedSec.value = Math.floor((Date.now() - proxyStartedAtMs.value) / 1000)
    }
    void store.refreshProxyDiagnostics()
  }, 2000)
}

function stopDiagnosticsPolling() {
  if (diagTimer !== null) {
    window.clearInterval(diagTimer)
    diagTimer = null
  }
}

watch(
  () => store.proxyRunning,
  (running) => {
    if (running) {
      proxyStartedAtMs.value = Date.now()
      proxyElapsedSec.value = 0
      startDiagnosticsPolling()
    } else {
      stopDiagnosticsPolling()
      proxyStartedAtMs.value = null
      proxyElapsedSec.value = 0
    }
  },
  { immediate: true }
)

onMounted(() => {
  if (store.proxyRunning) {
    startDiagnosticsPolling()
  }
})

onActivated(() => {
  if (store.proxyRunning) {
    startDiagnosticsPolling()
  }
})

onDeactivated(() => {
  stopDiagnosticsPolling()
})

onUnmounted(() => {
  stopDiagnosticsPolling()
})

function goToHomeLinkMode() {
  void router?.push({ name: 'Home' })
}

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

async function openCertDirectory() {
  try {
    await OpenCertDir()
  } catch (e) {
    message.error(getErrorMessage(e, '打开证书目录失败'))
  }
}

async function copyManualInstallCommand() {
  let certPath = store.certStatus?.certPath || store.appInfo?.certPath || ''
  if (!certPath) {
    try {
      certPath = await GetCertPath()
    } catch {
      certPath = ''
    }
  }
  const safePath = certPath || '~/.easydownload/certs/ca.crt'
  const cmd = `security add-trusted-cert -r trustRoot -k ~/Library/Keychains/login.keychain-db "${safePath}"`
  try {
    await ClipboardSetText(cmd)
    message.success('已复制手动安装命令到剪贴板')
  } catch {
    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(cmd)
        message.success('已复制手动安装命令到剪贴板')
        return
      }
    } catch {
      // Fall through to error message
    }
    message.error('复制失败，请手动查看证书目录')
  }
}

async function installCertificate() {
  installingCert.value = true
  certError.value = ''
  try {
    await store.installCertificate()
    // Keep onboarding open so the user can proceed directly to Step 2 (Start Proxy).
    onboardingLatched.value = true
    message.success('CA 证书安装成功；如微信客户端已打开且未捕获，请重启微信使证书生效')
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

// Offline decryptor handlers
function openDecryptModal() {
  decryptError.value = ''
  decryptedOutputPath.value = ''
  showDecryptModal.value = true
}

async function chooseEncryptedFile() {
  decryptError.value = ''
  try {
    const selected = await SelectEncryptedVideoFile()
    if (selected) {
      decryptFilePath.value = selected
      decryptedOutputPath.value = ''
    }
  } catch (e) {
    decryptError.value = getErrorMessage(e, '选择文件失败')
  }
}

async function startOfflineDecrypt() {
  const filePath = decryptFilePath.value.trim()
  const key = decryptDecodeKey.value.trim()
  if (!filePath || !key) {
    decryptError.value = '请选择加密视频文件并填写 decodeKey'
    return
  }
  decrypting.value = true
  decryptError.value = ''
  decryptedOutputPath.value = ''
  try {
    const outputPath = await DecryptWechatVideoFile(filePath, key)
    decryptedOutputPath.value = outputPath
    message.success('视频解密完成')
  } catch (e) {
    decryptError.value = getErrorMessage(e, '视频解密失败')
  } finally {
    decrypting.value = false
  }
}

async function openDecryptedFile() {
  if (!decryptedOutputPath.value) return
  try {
    await OpenFile(decryptedOutputPath.value)
  } catch (e) {
    message.error(getErrorMessage(e, '打开解密文件失败'))
  }
}
</script>

<template>
  <div class="wechat-page h-full flex flex-col overflow-hidden">
    <!-- Companion Share-Link Banner (Dismissible for Session) -->
    <div
      v-if="WECHAT_YUANBAO_LINK_ENABLED && !dismissCompanionBanner"
      class="flex-shrink-0 px-6 py-2.5 bg-[var(--plat-wechat-soft)] border-b border-border"
    >
      <div class="max-w-[1040px] mx-auto flex items-center justify-between gap-3 flex-wrap">
        <div class="flex items-center gap-2 text-xs text-text-primary min-w-0">
          <SparklesOutline class="w-4 h-4 flex-shrink-0 text-[var(--plat-wechat)]" />
          <span>
            不想安装证书、与代理冲突，或微信 4.2 捕获不到？可复制
            <code class="font-mono font-semibold">weixin.qq.com/sph/...</code>
            分享链接直接在「首页」免证书直下
          </span>
        </div>
        <div class="flex items-center gap-1.5 flex-shrink-0">
          <NButton size="tiny" type="primary" @click="goToHomeLinkMode">
            去首页粘贴链接
            <template #icon>
              <ArrowForwardOutline class="w-3.5 h-3.5" />
            </template>
          </NButton>
          <button
            type="button"
            class="w-6 h-6 rounded-md flex items-center justify-center text-text-secondary hover:text-text-primary hover:bg-black/10 border-0 bg-transparent cursor-pointer"
            aria-label="关闭提示"
            @click="dismissCompanionBanner = true"
          >
            <CloseOutline class="w-3.5 h-3.5" />
          </button>
        </div>
      </div>
    </div>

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
            <div class="space-y-2.5">
              <div>{{ certError }}</div>
              <div class="flex items-center gap-2 flex-wrap">
                <NButton size="tiny" @click="openCertDirectory">
                  <template #icon>
                    <FolderOpenOutline class="w-3.5 h-3.5" />
                  </template>
                  打开证书目录
                </NButton>
                <NButton v-if="isMacOS" size="tiny" @click="copyManualInstallCommand">
                  <template #icon>
                    <CopyOutline class="w-3.5 h-3.5" />
                  </template>
                  复制手动安装命令
                </NButton>
              </div>
            </div>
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
                  Windows 下需管理员授权（支持一键提权重启）；macOS 下将弹出系统 Touch ID / 密码框以写入当前用户钥匙串信任（单次授权）。
                </p>
                <p v-if="store.certInstalled" class="text-xs text-[var(--plat-wechat)] mt-2">
                  如微信客户端已打开且未捕获，请重启微信使证书生效。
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
            <span>也可随时在「设置 → 视频号代理与证书」中卸载证书或切换代理模式。</span>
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
        <div class="max-w-[1040px] mx-auto space-y-3">
          <div class="flex items-center justify-between gap-4 flex-wrap">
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

            <div class="flex items-center gap-2 flex-wrap">
              <NInput
                v-model:value="searchQuery"
                placeholder="搜索已捕获视频..."
                clearable
                size="small"
                style="width: 184px"
              >
                <template #prefix>
                  <SearchOutline class="w-4 h-4 text-text-tertiary" />
                </template>
              </NInput>

              <NButton size="small" quaternary @click="openDecryptModal">
                <template #icon>
                  <KeyOutline class="w-4 h-4" />
                </template>
                本地解密
              </NButton>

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

          <!-- Live 3-Step Proxy Health Diagnostics Strip -->
          <div
            v-if="store.proxyRunning"
            class="ed-inset px-3.5 py-2.5 space-y-2.5"
            data-testid="proxy-diagnostics-strip"
          >
            <div class="flex items-center justify-between gap-3 flex-wrap">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="ed-pill font-semibold">{{ activeProxyModeLabel }}</span>
                <span v-if="diagAutoUpstream" class="ed-pill font-mono text-[11px]">
                  自动上游: {{ diagAutoUpstream }}
                </span>
                <span v-if="diagLiveSkipped > 0" class="ed-pill text-[11px]">
                  已跳过 {{ diagLiveSkipped }} 条直播流
                </span>
              </div>

              <!-- 3-Step Health Pipeline -->
              <div class="flex items-center gap-2 flex-wrap text-xs">
                <span
                  class="ed-pill tabular-nums"
                  :class="stepTrafficOk ? 'ed-pill-success' : ''"
                >
                  <CheckmarkCircleOutline v-if="stepTrafficOk" class="w-3.5 h-3.5" />
                  ① 代理收到流量{{ stepTrafficOk ? ` (${diagConnectTotal})` : '' }}
                </span>
                <span class="text-text-tertiary">→</span>
                <span
                  class="ed-pill tabular-nums"
                  :class="stepInjectOk ? 'ed-pill-success' : ''"
                >
                  <CheckmarkCircleOutline v-if="stepInjectOk" class="w-3.5 h-3.5" />
                  ② 页面注入成功{{ stepInjectOk ? ` (${diagPingsReceived || diagJsInjected})` : '' }}
                </span>
                <span class="text-text-tertiary">→</span>
                <span
                  class="ed-pill tabular-nums"
                  :class="stepCapturedOk ? 'ed-pill-success' : ''"
                >
                  <CheckmarkCircleOutline v-if="stepCapturedOk" class="w-3.5 h-3.5" />
                  ③ 已捕获视频{{ stepCapturedOk ? ` (${store.detectedVideos.length})` : '' }}
                </span>
              </div>
            </div>

            <NAlert
              v-if="contextualDiagnostic"
              :type="contextualDiagnostic.type"
              :bordered="false"
              :show-icon="true"
            >
              <div class="flex items-center justify-between gap-2 flex-wrap">
                <span class="text-xs leading-relaxed">{{ contextualDiagnostic.text }}</span>
                <NButton
                  v-if="contextualDiagnostic.showHomeJump"
                  size="tiny"
                  type="primary"
                  @click="goToHomeLinkMode"
                >
                  去首页粘贴链接
                </NButton>
              </div>
            </NAlert>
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

    <!-- Offline Video Decryption Modal -->
    <NModal
      v-model:show="showDecryptModal"
      preset="card"
      style="width: 500px"
      title="微信视频号本地解密工具"
      :mask-closable="true"
    >
      <div class="space-y-4">
        <p class="text-xs text-text-secondary leading-relaxed">
          对已下载到本地但仍加密的视频号 MP4 文件执行离线解密，生成新的明文文件（不会覆盖原文件）。
        </p>

        <div class="space-y-2">
          <div class="text-xs font-medium text-text-primary">加密视频文件</div>
          <div class="flex gap-2">
            <NInput
              v-model:value="decryptFilePath"
              size="small"
              placeholder="点击右侧按钮选择加密视频文件..."
              class="flex-1"
            />
            <NButton size="small" @click="chooseEncryptedFile">
              <template #icon>
                <FolderOpenOutline class="w-4 h-4" />
              </template>
              选择文件
            </NButton>
          </div>
        </div>

        <div class="space-y-2">
          <div class="text-xs font-medium text-text-primary">解密密钥 (decodeKey)</div>
          <NInput
            v-model:value="decryptDecodeKey"
            size="small"
            clearable
            placeholder="请输入纯数字 decodeKey"
          />
        </div>

        <NAlert v-if="decryptError" type="error" :bordered="false" :show-icon="true">
          {{ decryptError }}
        </NAlert>

        <div v-if="decryptedOutputPath" class="ed-inset p-3.5 space-y-2">
          <div class="flex items-center justify-between gap-2">
            <span class="ed-pill ed-pill-success">
              <CheckmarkCircleOutline class="w-3.5 h-3.5" />
              解密成功
            </span>
            <NButton size="tiny" type="primary" @click="openDecryptedFile">
              <template #icon>
                <OpenOutline class="w-3.5 h-3.5" />
              </template>
              打开文件
            </NButton>
          </div>
          <div class="text-xs font-mono text-text-secondary break-all">
            {{ decryptedOutputPath }}
          </div>
        </div>
      </div>

      <template #footer>
        <div class="flex justify-end gap-2">
          <NButton @click="showDecryptModal = false">关闭</NButton>
          <NButton
            type="primary"
            :loading="decrypting"
            :disabled="!decryptFilePath.trim() || !decryptDecodeKey.trim()"
            @click="startOfflineDecrypt"
          >
            <template #icon>
              <KeyOutline class="w-4 h-4" />
            </template>
            开始解密
          </NButton>
        </div>
      </template>
    </NModal>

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
