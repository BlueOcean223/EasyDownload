<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NInput,
  NModal,
  NSelect,
  NSpace,
  NSwitch,
  NTag,
  useDialog,
  useMessage,
} from 'naive-ui'
import {
  ArrowUpCircleOutline,
  DesktopOutline,
  DocumentTextOutline,
  FolderOpenOutline,
  InformationCircleOutline,
  KeyOutline,
  OpenOutline,
  RefreshOutline,
  SaveOutline,
  ShieldCheckmarkOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import { useAccountsStore } from '@/stores/accounts'
import { useUpdaterStore } from '@/stores/updater'
import {
  BilibiliLogout,
  CanRestartAsAdmin,
  ClearLogs,
  GetLogDir,
  GetLogSize,
  IsAdmin,
  OpenCertDir,
  OpenLogDir,
  RestartAsAdmin,
  SetBilibiliSessData,
} from '../../wailsjs/go/main/App'
import { Environment } from '../../wailsjs/runtime/runtime'
import type { BilibiliUserInfo, DouyinCLIStatus, ProxyMode, YuanbaoAccountStatus } from '@/types'
import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import { getErrorMessage, isPermissionError } from '@/utils/errors'
import BilibiliLogin from '@/components/BilibiliLogin.vue'
import DouyinLogin from '@/components/DouyinLogin.vue'
import YuanbaoLogin from '@/components/YuanbaoLogin.vue'

type SettingsSection = 'general' | 'accounts' | 'proxy' | 'system'

const store = useAppStore()
const accounts = useAccountsStore()
const updater = useUpdaterStore()
const message = useMessage()
const dialog = useDialog()

const activeSection = ref<SettingsSection>('general')
const installing = ref(false)
const uninstalling = ref(false)
const installingFFmpeg = ref(false)
const installingDouyinCLI = ref(false)
const showBilibiliLogin = ref(false)
const showDouyinLogin = ref(false)
const showYuanbaoLogin = ref(false)
const sessData = ref('')
const savingSessData = ref(false)
const resettingSessData = ref(false)
const logDir = ref('')
const logSize = ref(0)
const clearingLogs = ref(false)
const upstreamProxyInput = ref('')
const proxyModeValue = ref<ProxyMode>('global')
const proxyDebug = ref(false)
const closeAction = ref<'' | 'exit' | 'minimize'>('')
const showAdminDialog = ref(false)
const restarting = ref(false)
const adminDialogAction = ref<'install' | 'uninstall'>('install')
const platform = ref('')

const canInstallFFmpeg = computed(() => platform.value === 'darwin')
const restartRequirementText = computed(() =>
  store.restartRequirements
    .map((requirement) => `${requirement.fields.join('、')}: ${requirement.reason}`)
    .join('；')
)

let lastSyncedUpstreamProxy = ''

const navSections = [
  { key: 'general' as const, label: '常规与存储', icon: FolderOpenOutline },
  { key: 'accounts' as const, label: '账号与组件', icon: KeyOutline },
  { key: 'proxy' as const, label: '视频号代理与证书', icon: ShieldCheckmarkOutline },
  { key: 'system' as const, label: '日志与关于', icon: DesktopOutline },
]

watch(
  () => store.settings,
  (snapshot) => {
    if (!snapshot) return
    if (upstreamProxyInput.value === lastSyncedUpstreamProxy) {
      upstreamProxyInput.value = snapshot.upstreamProxy || ''
    }
    lastSyncedUpstreamProxy = snapshot.upstreamProxy || ''
    proxyModeValue.value = snapshot.proxyMode
    proxyDebug.value = snapshot.proxyDebug
    closeAction.value = snapshot.closeAction
  },
  { immediate: true }
)

const closeActionOptions = [
  { label: '每次询问', value: '' },
  { label: '最小化到托盘', value: 'minimize' },
  { label: '退出应用', value: 'exit' },
]

const proxyModeOptions: { label: string; value: ProxyMode }[] = [
  { label: '全局代理（自动继承已有上游代理）', value: 'global' },
  { label: 'PAC 分流（仅代理视频号域名，兼容 TUN）', value: 'pac' },
  { label: '仅监听本地端口（不改系统代理，零弹窗）', value: 'manual' },
]

const hasOrphanCert = computed(
  () => !store.certInstalled && Boolean(store.certStatus?.hasOrphan)
)

const certTrustDomainLabel = computed(() => {
  const domain = store.certStatus?.trustDomain
  if (domain === 'user') return '用户钥匙串'
  if (domain === 'admin' || domain === 'system') return '系统钥匙串'
  return ''
})

const canUninstallOrCleanupCert = computed(
  () => (store.certInstalled || hasOrphanCert.value) && !store.proxyRunning
)

watch(activeSection, (section) => {
  if (section === 'proxy') {
    void store.refreshCertStatus()
  }
})

onMounted(async () => {
  try {
    platform.value = (await Environment()).platform
  } catch (e) {
    console.error('Failed to get runtime environment:', e)
  }

  void accounts.refreshAll()
  void store.refreshCertStatus()

  try {
    logDir.value = await GetLogDir()
  } catch (e) {
    console.error('Failed to get log dir:', e)
  }

  try {
    logSize.value = await GetLogSize()
  } catch (e) {
    console.error('Failed to get log size:', e)
  }
})

async function installCert() {
  installing.value = true
  try {
    await store.installCertificate()
    message.success('证书安装成功')
  } catch (e) {
    const errorMsg = getErrorMessage(e, '证书安装失败')
    const permissionError = isPermissionError(errorMsg)
    let isAdmin = false
    try {
      isAdmin = await IsAdmin()
    } catch {
      message.error(errorMsg)
      return
    }

    if (permissionError && !isAdmin) {
      let canRestart = false
      try {
        canRestart = await CanRestartAsAdmin()
      } catch {
        message.error(errorMsg)
        return
      }
      if (canRestart) {
        adminDialogAction.value = 'install'
        showAdminDialog.value = true
        return
      }
    }

    message.error(errorMsg)
  } finally {
    installing.value = false
  }
}

async function uninstallCert() {
  if (store.proxyRunning) {
    message.warning('请先停止代理服务再卸载 CA 证书')
    return
  }
  const wasOrphanCleanup = hasOrphanCert.value
  uninstalling.value = true
  try {
    await store.uninstallCertificate()
    message.success(wasOrphanCleanup ? '残留证书已清理' : '证书卸载成功')
  } catch (e) {
    const errorMsg = getErrorMessage(e, '证书卸载失败')
    const permissionError = isPermissionError(errorMsg)
    let isAdmin = false
    try {
      isAdmin = await IsAdmin()
    } catch {
      message.error(errorMsg)
      return
    }

    if (permissionError && !isAdmin) {
      let canRestart = false
      try {
        canRestart = await CanRestartAsAdmin()
      } catch {
        message.error(errorMsg)
        return
      }
      if (canRestart) {
        adminDialogAction.value = 'uninstall'
        showAdminDialog.value = true
        return
      }
    }

    message.error(errorMsg)
  } finally {
    uninstalling.value = false
  }
}

async function installFFmpeg() {
  installingFFmpeg.value = true
  try {
    const path = await store.installFFmpeg()
    message.success(path ? `FFmpeg 已就绪: ${path}` : 'FFmpeg 已就绪')
  } catch (e) {
    message.error(getErrorMessage(e, 'FFmpeg 安装失败'))
  } finally {
    installingFFmpeg.value = false
  }
}

async function installDouyinCLI() {
  installingDouyinCLI.value = true
  try {
    const path = await store.installDouyinCLI()
    await accounts.refreshDouyin()
    message.success(path ? `抖音 Open CLI 已就绪: ${path}` : '抖音 Open CLI 已就绪')
  } catch (e) {
    message.error(getErrorMessage(e, '抖音 Open CLI 安装失败'))
  } finally {
    installingDouyinCLI.value = false
  }
}

function handleBilibiliLogin(info: BilibiliUserInfo) {
  accounts.setBilibiliUser(info)
  showBilibiliLogin.value = false
}

function handleBilibiliLogout() {
  accounts.clearBilibili()
}

function handleDouyinLogin(status: DouyinCLIStatus) {
  accounts.setDouyinStatus(status)
  showDouyinLogin.value = false
}

function handleDouyinLogout() {
  accounts.clearDouyinAuth()
}

function handleYuanbaoLogin(status: YuanbaoAccountStatus) {
  accounts.setYuanbaoStatus(status)
  showYuanbaoLogin.value = false
}

function handleYuanbaoLogout() {
  accounts.clearYuanbao()
}

async function openCertDirectory() {
  try {
    await OpenCertDir()
  } catch (e) {
    message.error(getErrorMessage(e, '打开证书目录失败'))
  }
}

async function handleProxyModeChange(mode: ProxyMode) {
  try {
    await store.updateSettings({ proxyMode: mode })
    proxyModeValue.value = mode
    message.success(
      store.proxyRunning
        ? '代理模式已保存，重启代理后生效'
        : '代理接管模式已更新'
    )
  } catch (e) {
    message.error(getErrorMessage(e, '更新代理模式失败'))
  }
}

async function restartAsAdmin() {
  restarting.value = true
  try {
    await RestartAsAdmin()
  } catch (e) {
    message.error('无法以管理员身份重启: ' + getErrorMessage(e, '未知错误'))
    showAdminDialog.value = false
  } finally {
    restarting.value = false
  }
}

function cancelAdminRestart() {
  showAdminDialog.value = false
}

async function selectFolder() {
  try {
    const dir = await store.selectFolder()
    if (dir) {
      message.success('下载目录已更新')
    }
  } catch (e) {
    message.error(getErrorMessage(e, '选择目录失败'))
  }
}

async function saveSessData() {
  const trimmed = sessData.value.trim()
  if (!trimmed) {
    message.warning('请输入 SESSDATA')
    return
  }
  savingSessData.value = true
  try {
    await SetBilibiliSessData(trimmed)
    sessData.value = ''
    await accounts.refreshBilibili()
    message.success('SESSDATA 已保存到安全存储')
  } catch (e) {
    message.error(getErrorMessage(e, '保存失败'))
  } finally {
    savingSessData.value = false
  }
}

async function resetSessData() {
  resettingSessData.value = true
  try {
    await BilibiliLogout()
    accounts.clearBilibili()
    sessData.value = ''
    message.success('SESSDATA 已清除')
  } catch (e) {
    message.error(getErrorMessage(e, '清除失败'))
  } finally {
    resettingSessData.value = false
  }
}

async function openLogDirectory() {
  try {
    await OpenLogDir()
  } catch (e) {
    message.error(getErrorMessage(e, '打开日志目录失败'))
  }
}

async function toggleShowNotification(value: boolean) {
  try {
    await store.setShowNotification(value)
  } catch (e) {
    message.error(getErrorMessage(e, '设置失败'))
  }
}

async function toggleAutoCheckUpdate(value: boolean) {
  try {
    await store.setAutoCheckUpdate(value)
  } catch (e) {
    message.error(getErrorMessage(e, '设置失败'))
  }
}

async function handleCheckForUpdates() {
  try {
    const result = await updater.checkForUpdates()
    if (result.status === 'up_to_date') {
      message.success(`当前已是最新版本（v${result.currentVersion || store.appInfo?.version || '2.1.0'}）`)
      return
    }
    if (result.update) {
      updater.showModal = true
    }
  } catch (e) {
    message.error(getErrorMessage(e, '检查更新失败'))
  }
}

async function handleCloseActionChange(action: '' | 'exit' | 'minimize') {
  try {
    await store.setCloseBehavior(action)
    closeAction.value = action
    message.success('关闭行为已更新')
  } catch (e) {
    message.error(getErrorMessage(e, '设置失败'))
  }
}

async function toggleUseUpstreamProxy(value: boolean) {
  try {
    await store.setUseUpstreamProxy(value, upstreamProxyInput.value)
  } catch (e) {
    message.error(getErrorMessage(e, '设置失败'))
  }
}

async function toggleProxyDebug(value: boolean) {
  try {
    await store.setProxyDebug(value)
    proxyDebug.value = value
    message.success(
      value ? '代理调试已开启（请复现一次问题后导出日志）' : '代理调试已关闭'
    )
  } catch (e) {
    message.error(getErrorMessage(e, '设置失败'))
  }
}

async function saveUpstreamProxy() {
  try {
    await store.setUpstreamProxy(upstreamProxyInput.value)
    message.success('上游代理已保存')
  } catch (e) {
    message.error(getErrorMessage(e, '保存失败'))
  }
}

function formatFileSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return '--'
  if (bytes === 0) return '0 B'
  const k = 1024
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1)
  return parseFloat((bytes / Math.pow(k, i)).toFixed(2)) + ' ' + sizes[i]
}

async function clearLogs() {
  dialog.warning({
    title: '确认清空日志',
    content: '此操作将删除所有日志文件，无法恢复。确定要继续吗？',
    positiveText: '确定清空',
    negativeText: '取消',
    onPositiveClick: async () => {
      clearingLogs.value = true
      try {
        await ClearLogs()
        logSize.value = await GetLogSize()
        message.success('日志已清空')
      } catch (e) {
        message.error(getErrorMessage(e, '清空日志失败'))
      } finally {
        clearingLogs.value = false
      }
    },
  })
}
</script>

<template>
  <div class="settings-page h-full overflow-y-auto px-6 py-6">
    <div class="max-w-[920px] mx-auto">
      <!-- Transaction Diagnostic / Warning Banners -->
      <div
        v-if="
          store.settingsDiagnostic ||
          store.restartRequirements.length > 0 ||
          store.settingsWarnings.length > 0
        "
        class="space-y-2.5 mb-5"
      >
        <NAlert
          v-if="store.settingsDiagnostic"
          type="error"
          title="设置回滚未完整完成"
          closable
          :bordered="false"
          @close="store.dismissSettingsDiagnostic"
        >
          {{ store.settingsDiagnostic.message }}
        </NAlert>

        <NAlert
          v-if="store.restartRequirements.length > 0"
          type="warning"
          title="需要重启后生效"
          closable
          :bordered="false"
          @close="store.dismissRestartRequirements"
        >
          {{ restartRequirementText }}
        </NAlert>

        <NAlert
          v-for="(warning, warningIndex) in store.settingsWarnings"
          :key="`${warning.code}:${warning.effect || ''}:${warningIndex}`"
          type="warning"
          title="设置已保存，但部分同步失败"
          closable
          :bordered="false"
          @close="store.dismissSettingsWarning(warning)"
        >
          {{ warning.message }}
        </NAlert>
      </div>

      <!-- Two-Column Preference Layout -->
      <div class="flex flex-col md:flex-row gap-6 items-start">
        <!-- Left Category Rail -->
        <aside class="w-full md:w-[196px] flex-shrink-0">
          <div class="flex md:flex-col gap-1 overflow-x-auto pb-1 md:pb-0">
            <button
              v-for="item in navSections"
              :key="item.key"
              type="button"
              class="settings-nav-btn flex items-center gap-2.5 px-3 py-2 rounded-[10px] text-[13px] font-medium border-0 cursor-pointer transition-colors whitespace-nowrap text-left"
              :class="activeSection === item.key ? 'is-active' : 'is-idle'"
              @click="activeSection = item.key"
            >
              <component :is="item.icon" class="w-4 h-4 flex-shrink-0" />
              <span>{{ item.label }}</span>
            </button>
          </div>
        </aside>

        <!-- Right Preference Content -->
        <div class="flex-1 min-w-0 w-full space-y-4 pb-8">
          <!-- 1. General & Storage -->
          <template v-if="activeSection === 'general'">
            <div class="ed-card divide-y divide-border">
              <div class="p-5 flex items-center justify-between gap-4">
                <div class="min-w-0">
                  <div class="text-sm font-semibold">下载保存目录</div>
                  <div
                    class="text-xs text-text-secondary font-mono truncate mt-1"
                    :title="store.downloadDir"
                  >
                    {{ store.downloadDir || '未设置' }}
                  </div>
                </div>
                <NButton size="small" @click="selectFolder">
                  <template #icon>
                    <FolderOpenOutline class="w-4 h-4" />
                  </template>
                  选择目录
                </NButton>
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">关闭窗口时的行为</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    选择点击关闭按钮时的默认操作
                  </div>
                </div>
                <NSelect
                  :value="closeAction"
                  :options="closeActionOptions"
                  size="small"
                  style="width: 152px"
                  @update:value="handleCloseActionChange"
                />
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">下载完成通知</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    队列中的任务完成时发送系统桌面通知
                  </div>
                </div>
                <NSwitch
                  :value="store.showNotification"
                  @update:value="toggleShowNotification"
                />
              </div>
            </div>
          </template>

          <!-- 2. Accounts & Components -->
          <template v-else-if="activeSection === 'accounts'">
            <!-- Components Card -->
            <div class="ed-card divide-y divide-border">
              <div class="p-5 space-y-3">
                <div class="flex items-center justify-between gap-4 flex-wrap">
                  <div class="min-w-0">
                    <div class="text-sm font-semibold">FFmpeg 音视频混流</div>
                    <div class="text-xs text-text-secondary mt-0.5">
                      用于合并 B站高清视频与音频流
                    </div>
                    <div
                      v-if="store.appInfo?.ffmpegPath"
                      class="text-xs text-text-tertiary font-mono truncate mt-1"
                      :title="store.appInfo?.ffmpegPath"
                    >
                      {{ store.appInfo?.ffmpegPath }}
                    </div>
                  </div>
                  <NSpace align="center">
                    <NTag :type="store.ffmpegAvailable ? 'success' : 'warning'" size="small">
                      {{ store.ffmpegAvailable ? '已就绪' : '未检测到' }}
                    </NTag>
                    <NButton
                      v-if="!store.ffmpegAvailable && canInstallFFmpeg"
                      size="small"
                      type="primary"
                      :loading="installingFFmpeg"
                      @click="installFFmpeg"
                    >
                      安装 FFmpeg
                    </NButton>
                  </NSpace>
                </div>

                <NAlert v-if="!store.ffmpegAvailable" type="info" :bordered="false">
                  {{
                    canInstallFFmpeg
                      ? 'macOS 下会优先使用应用内置或系统现有的 FFmpeg；若不存在可一键自动安装。'
                      : '当前平台请手动安装 FFmpeg 并确保 ffmpeg 在系统 PATH 中可用。'
                  }}
                </NAlert>
              </div>

              <!-- 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了评论与用户资料等命令，暂不在设置页显示此项 -->
              <div v-if="DOUYIN_CLI_COMMENTS_ENABLED" class="p-5 flex items-center justify-between gap-4 flex-wrap">
                <div class="min-w-0">
                  <div class="flex items-center gap-2">
                    <span class="text-sm font-semibold">抖音 Open CLI</span>
                    <span class="ed-pill ed-pill-douyin">评论区无水印原图</span>
                  </div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    直接复用官方 CLI 登录态，用于抓取抖音评论区与楼中楼无水印原图
                  </div>
                  <div
                    v-if="store.appInfo?.douyinCliPath"
                    class="text-xs text-text-tertiary font-mono truncate mt-1"
                    :title="store.appInfo?.douyinCliPath"
                  >
                    {{ store.appInfo?.douyinCliPath }}
                  </div>
                </div>
                <NSpace align="center">
                  <NTag :type="store.douyinCliAvailable ? 'success' : 'warning'" size="small">
                    {{ store.douyinCliAvailable ? '已安装' : '未检测到' }}
                  </NTag>
                  <NTag v-if="accounts.douyinReady" type="success" size="small">
                    {{
                      accounts.douyinStatus?.nickname
                        ? `已登录: ${accounts.douyinStatus.nickname}`
                        : '已授权'
                    }}
                  </NTag>
                  <NButton
                    v-if="store.douyinCliAvailable"
                    size="small"
                    :type="accounts.douyinReady ? 'default' : 'primary'"
                    @click="showDouyinLogin = true"
                  >
                    {{ accounts.douyinReady ? '管理账号' : '扫码授权' }}
                  </NButton>
                  <NButton
                    v-else
                    size="small"
                    type="primary"
                    :loading="installingDouyinCLI"
                    @click="installDouyinCLI"
                  >
                    安装抖音 CLI
                  </NButton>
                </NSpace>
              </div>
            </div>

            <!-- Bilibili Account & SESSDATA Card -->
            <div class="ed-card p-5 space-y-4">
              <div class="flex items-center justify-between gap-4 flex-wrap">
                <div>
                  <div class="flex items-center gap-2">
                    <span class="text-sm font-semibold">B站账号与 SESSDATA</span>
                    <NTag v-if="accounts.hasBilibiliSessData" type="success" size="tiny">已设置</NTag>
                    <NTag v-else size="tiny">未设置</NTag>
                  </div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    {{
                      accounts.bilibiliLoggedIn
                        ? `当前账号：${accounts.bilibiliUser?.username} (UID ${accounts.bilibiliUser?.uid})`
                        : 'B站对未登录用户限制画质（最高 480P），扫码登录后可解锁 1080P / 4K'
                    }}
                  </div>
                </div>
                <NButton
                  size="small"
                  :type="accounts.bilibiliLoggedIn ? 'default' : 'primary'"
                  @click="showBilibiliLogin = true"
                >
                  {{ accounts.bilibiliLoggedIn ? '管理 B站账号' : '扫码登录 B站' }}
                </NButton>
              </div>

              <NAlert type="info" :bordered="false">
                <template #icon>
                  <InformationCircleOutline class="w-4 h-4" />
                </template>
                推荐使用扫码登录自动保存凭据；如需手动配置，也可在下方覆盖 SESSDATA（安全存储于系统凭据管理器）。
              </NAlert>

              <div class="flex gap-2">
                <NInput
                  v-model:value="sessData"
                  type="password"
                  size="small"
                  :placeholder="
                    accounts.hasBilibiliSessData
                      ? '输入新的 SESSDATA 以覆盖'
                      : '手动输入 SESSDATA Cookie（可选）'
                  "
                  show-password-on="click"
                  autocomplete="off"
                  class="flex-1"
                />
                <NButton
                  type="primary"
                  size="small"
                  :loading="savingSessData"
                  @click="saveSessData"
                >
                  <template #icon>
                    <SaveOutline class="w-4 h-4" />
                  </template>
                  保存
                </NButton>
                <NButton
                  v-if="accounts.hasBilibiliSessData"
                  type="error"
                  secondary
                  size="small"
                  :loading="resettingSessData"
                  @click="resetSessData"
                >
                  清除
                </NButton>
              </div>
            </div>

            <!-- Tencent Yuanbao Account Card -->
            <div v-if="WECHAT_YUANBAO_LINK_ENABLED" class="ed-card p-5 space-y-3">
              <div class="flex items-center justify-between gap-4 flex-wrap">
                <div>
                  <div class="flex items-center gap-2">
                    <span class="text-sm font-semibold">腾讯元宝（视频号免证书直下）</span>
                    <NTag v-if="accounts.yuanbaoLoggedIn" type="success" size="tiny">已登录</NTag>
                    <NTag v-else size="tiny">未登录</NTag>
                  </div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    {{
                      accounts.yuanbaoLoggedIn
                        ? `${accounts.yuanbaoStatus?.maskedUserId ? `账号 ${accounts.yuanbaoStatus.maskedUserId} · ` : ''}已保存个人腾讯元宝凭据，支持首页粘贴 weixin.qq.com/sph/... 短链免证书直下`
                        : '登录个人腾讯元宝账号（建议小号）后，可在首页直接下载视频号明文 MP4 / 图集 / BGM'
                    }}
                  </div>
                </div>
                <NButton
                  size="small"
                  :type="accounts.yuanbaoLoggedIn ? 'default' : 'primary'"
                  @click="showYuanbaoLogin = true"
                >
                  {{ accounts.yuanbaoLoggedIn ? '管理元宝账号' : '登录腾讯元宝' }}
                </NButton>
              </div>
            </div>
          </template>

          <!-- 3. WeChat Proxy & CA Certificate -->
          <template v-else-if="activeSection === 'proxy'">
            <!-- CA Cert Card -->
            <div class="ed-card p-5 space-y-4">
              <div class="flex items-center justify-between gap-4 flex-wrap">
                <div class="min-w-0">
                  <div class="flex items-center gap-2 flex-wrap">
                    <span class="text-sm font-semibold">CA 根证书管理</span>
                    <NTag v-if="store.certInstalled" type="success" size="tiny">已信任</NTag>
                    <NTag v-if="store.certInstalled && certTrustDomainLabel" type="info" size="tiny">
                      {{ certTrustDomainLabel }}
                    </NTag>
                    <NTag v-if="hasOrphanCert" type="warning" size="tiny">
                      检测到未信任残留证书
                    </NTag>
                    <NTag v-else-if="!store.certInstalled" type="warning" size="tiny">
                      未安装
                    </NTag>
                  </div>
                  <div
                    class="text-xs text-text-tertiary font-mono truncate mt-1"
                    :title="store.certStatus?.certPath || store.appInfo?.certPath"
                  >
                    {{ store.certStatus?.certPath || store.appInfo?.certPath || '按需生成' }}
                  </div>
                </div>
                <NSpace>
                  <NButton size="small" quaternary @click="openCertDirectory">
                    <template #icon>
                      <FolderOpenOutline class="w-4 h-4" />
                    </template>
                    打开证书目录
                  </NButton>
                  <NButton
                    type="primary"
                    size="small"
                    :loading="installing"
                    :disabled="store.certInstalled"
                    @click="installCert"
                  >
                    {{ store.certInstalled ? '已安装' : '安装证书' }}
                  </NButton>
                  <NButton
                    type="error"
                    secondary
                    size="small"
                    :loading="uninstalling"
                    :disabled="!canUninstallOrCleanupCert"
                    @click="uninstallCert"
                  >
                    {{ hasOrphanCert ? '清理残留证书' : '卸载证书' }}
                  </NButton>
                </NSpace>
              </div>

              <NAlert type="info" :bordered="false">
                <template #icon>
                  <ShieldCheckmarkOutline class="w-4 h-4" />
                </template>
                仅用于「视频号」嗅探微信 HTTPS 流量。Windows 下需管理员权限；macOS 下将弹出系统 Touch ID / 密码框以写入当前用户钥匙串信任（单次授权）。
              </NAlert>
            </div>

            <!-- Proxy Service Card -->
            <div class="ed-card divide-y divide-border">
              <div class="p-5 flex items-center justify-between gap-4 flex-wrap">
                <div>
                  <div class="text-sm font-semibold">代理接管模式</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    选择启动视频号代理时对系统代理的接管方式
                  </div>
                </div>
                <NSelect
                  :value="proxyModeValue"
                  :options="proxyModeOptions"
                  size="small"
                  style="width: 310px"
                  @update:value="handleProxyModeChange"
                />
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">代理监听端口</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    本地 MITM 代理与内部 API 监听端口
                  </div>
                </div>
                <div class="flex items-center gap-2">
                  <NTag :type="store.proxyRunning ? 'success' : 'default'" size="small">
                    {{ store.proxyRunning ? '运行中' : '已停止' }}
                  </NTag>
                  <span class="ed-pill font-mono tabular-nums">
                    代理 :{{ store.settings?.proxyPort || 8899 }} · API :{{ store.settings?.apiPort || 18899 }}
                  </span>
                </div>
              </div>

              <div class="p-5 space-y-3">
                <div class="flex items-center justify-between gap-4">
                  <div>
                    <div class="text-sm font-semibold">启用上游代理</div>
                    <div class="text-xs text-text-secondary mt-0.5">
                      将本地代理流量链式转发至外部代理（如 Clash / VPN）
                    </div>
                  </div>
                  <NSwitch
                    :value="store.useUpstreamProxy"
                    @update:value="toggleUseUpstreamProxy"
                  />
                </div>

                <div class="flex gap-2">
                  <NInput
                    v-model:value="upstreamProxyInput"
                    size="small"
                    placeholder="http://127.0.0.1:7890 或 socks5://127.0.0.1:1080"
                    class="flex-1"
                  />
                  <NButton type="primary" size="small" @click="saveUpstreamProxy">
                    保存
                  </NButton>
                </div>
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">代理调试诊断日志</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    记录 CONNECT、编码与改写详情到日志，用于排查视频号加载问题
                  </div>
                </div>
                <NSwitch :value="proxyDebug" @update:value="toggleProxyDebug" />
              </div>
            </div>
          </template>

          <!-- 4. Logs & About -->
          <template v-else>
            <div class="ed-card divide-y divide-border">
              <div class="p-5 flex items-center justify-between gap-4">
                <div class="min-w-0">
                  <div class="text-sm font-semibold">日志目录</div>
                  <div class="text-xs text-text-secondary font-mono truncate mt-1" :title="logDir">
                    {{ logDir || '--' }}
                  </div>
                </div>
                <NButton size="small" @click="openLogDirectory">
                  <template #icon>
                    <DocumentTextOutline class="w-4 h-4" />
                  </template>
                  打开目录
                </NButton>
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">日志文件占用</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    当前本地运行日志大小
                  </div>
                </div>
                <div class="flex items-center gap-3">
                  <span class="text-xs text-text-secondary font-mono tabular-nums">
                    {{ formatFileSize(logSize) }}
                  </span>
                  <NButton
                    type="error"
                    secondary
                    size="small"
                    :loading="clearingLogs"
                    @click="clearLogs"
                  >
                    清空日志
                  </NButton>
                </div>
              </div>
            </div>

            <div class="ed-card divide-y divide-border">
              <div class="p-5 flex items-center justify-between gap-4 flex-wrap">
                <div>
                  <div class="flex items-center gap-2">
                    <span class="text-sm font-semibold">关于 EasyDownload</span>
                    <NTag
                      v-if="updater.state.status === 'ready'"
                      type="success"
                      size="tiny"
                      :bordered="false"
                    >
                      v{{ updater.state.update?.version }} 已就绪
                    </NTag>
                    <NTag
                      v-else-if="updater.hasUpdate"
                      type="info"
                      size="tiny"
                      :bordered="false"
                    >
                      发现新版本 v{{ updater.state.update?.version }}
                    </NTag>
                    <NTag
                      v-else-if="updater.state.status === 'up_to_date'"
                      type="success"
                      size="tiny"
                      :bordered="false"
                    >
                      已是最新
                    </NTag>
                  </div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    当前版本 <span class="font-mono tabular-nums">v{{ store.appInfo?.version || '2.1.0' }}</span> · Wails v2 · Go · Vue 3
                  </div>
                </div>
                <NSpace size="small">
                  <NButton
                    v-if="updater.hasUpdate"
                    type="primary"
                    size="small"
                    @click="updater.showModal = true"
                  >
                    <template #icon>
                      <ArrowUpCircleOutline class="w-4 h-4" />
                    </template>
                    {{ updater.isReady ? (updater.state.update?.canAutoInstall ? '重启并更新' : '打开安装包') : '查看更新' }}
                  </NButton>
                  <NButton
                    size="small"
                    :loading="updater.isChecking"
                    :disabled="updater.isDownloading || updater.isApplying"
                    @click="handleCheckForUpdates"
                  >
                    <template #icon>
                      <RefreshOutline class="w-4 h-4" />
                    </template>
                    检查更新
                  </NButton>
                  <NButton
                    size="small"
                    quaternary
                    @click="updater.openReleasePage()"
                  >
                    <template #icon>
                      <OpenOutline class="w-4 h-4" />
                    </template>
                    发布页
                  </NButton>
                </NSpace>
              </div>

              <div class="p-5 flex items-center justify-between gap-4">
                <div>
                  <div class="text-sm font-semibold">启动时自动检查更新</div>
                  <div class="text-xs text-text-secondary mt-0.5">
                    从 GitHub Releases 静默检查新版本（自动复用应用上游代理与系统代理）
                  </div>
                </div>
                <NSwitch
                  :value="store.autoCheckUpdate"
                  @update:value="toggleAutoCheckUpdate"
                />
              </div>
            </div>
          </template>
        </div>
      </div>
    </div>

    <!-- Admin Restart Dialog -->
    <NModal
      v-model:show="showAdminDialog"
      preset="dialog"
      title="需要管理员权限"
      positive-text="以管理员身份重启"
      negative-text="取消"
      :positive-button-props="{ loading: restarting }"
      @positive-click="restartAsAdmin"
      @negative-click="cancelAdminRestart"
    >
      <p class="text-sm">
        {{ adminDialogAction === 'install' ? '安装' : '卸载' }}证书需要管理员权限，是否以管理员身份重启？
      </p>
      <p class="text-text-secondary text-xs mt-2">
        系统将弹出 UAC 提示。
      </p>
    </NModal>

    <BilibiliLogin
      v-model:show="showBilibiliLogin"
      @login="handleBilibiliLogin"
      @logout="handleBilibiliLogout"
    />

    <YuanbaoLogin
      v-if="WECHAT_YUANBAO_LINK_ENABLED"
      v-model:show="showYuanbaoLogin"
      @login="handleYuanbaoLogin"
      @logout="handleYuanbaoLogout"
    />

    <!-- 临时短路（有待观察）：douyin-open-cli 暂时移除了评论与用户资料命令，保留组件暂不挂载 -->
    <DouyinLogin
      v-if="DOUYIN_CLI_COMMENTS_ENABLED"
      v-model:show="showDouyinLogin"
      @login="handleDouyinLogin"
      @logout="handleDouyinLogout"
    />
  </div>
</template>

<style scoped>
.settings-nav-btn.is-idle {
  background: transparent;
  color: var(--text-secondary);
}

.settings-nav-btn.is-idle:hover {
  background: var(--bg-surface-2);
  color: var(--text-primary);
}

.settings-nav-btn.is-active {
  background: var(--bg-surface);
  color: var(--text-primary);
  font-weight: 600;
  box-shadow: 0 0 0 1px var(--border-subtle);
}
</style>
