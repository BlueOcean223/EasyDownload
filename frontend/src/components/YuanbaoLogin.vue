<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import {
  NAlert,
  NButton,
  NInput,
  NModal,
  NSpace,
  NSpin,
  NTabPane,
  NTabs,
  NTag,
  useMessage,
} from 'naive-ui'
import {
  CheckmarkCircleOutline,
  KeyOutline,
  LogOutOutline,
  QrCodeOutline,
  RefreshOutline,
  ShieldCheckmarkOutline,
  TimeOutline,
} from '@vicons/ionicons5'
import type { YuanbaoAccountStatus, YuanbaoQRSession } from '@/types'
import {
  CancelYuanbaoQRLogin,
  GetYuanbaoAccountStatus,
  LogoutYuanbao,
  PollYuanbaoQRLogin,
  SaveYuanbaoCookie,
  StartYuanbaoQRLogin,
} from '../../wailsjs/go/main/App'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  show: boolean
  forceRelogin?: boolean
}>()

const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'login', status: YuanbaoAccountStatus): void
  (e: 'logout'): void
}>()

const message = useMessage()

const checkingStatus = ref(false)
const status = ref<YuanbaoAccountStatus | null>(null)
const replacingCredentials = ref(false)
const activeTab = ref<'qr' | 'cookie'>('qr')

// QR login state
const qrLoading = ref(false)
const qrSession = ref<YuanbaoQRSession | null>(null)
const qrError = ref('')
const remainingSeconds = ref<number | null>(null)
let activeQRSessionId: string | null = null
let pollTimer: number | null = null
let countdownTimer: number | null = null
let modalSessionSeq = 0

// Cookie / cURL login state
const cookieInput = ref('')
const savingCookie = ref(false)
const cookieError = ref('')
const loggingOut = ref(false)

const isLoggedInView = computed(
  () => Boolean(status.value?.loggedIn) && !replacingCredentials.value
)

const qrStatus = computed(() => qrSession.value?.status || (qrLoading.value ? 'loading' : 'idle'))

const qrStage = computed(() => qrSession.value?.stage || qrStatus.value)

const isSyncingStage = computed(() => qrStage.value === 'syncing')

const isScannedStage = computed(() => qrStatus.value === 'scanned' && !isSyncingStage.value)

const showCookieFallbackLink = computed(
  () =>
    qrStatus.value === 'ready' ||
    qrStatus.value === 'loading' ||
    qrStatus.value === 'error' ||
    qrStatus.value === 'expired'
)

const qrLoadingStageText = computed(() => {
  switch (qrStage.value) {
    case 'launching':
      return '正在启动本地浏览器...'
    case 'loading_page':
      return '正在加载腾讯元宝页面...'
    case 'fetching_qr':
      return '正在获取微信登录二维码...'
    default:
      return '正在加载二维码...'
  }
})

const qrStatusText = computed(() => {
  if (isSyncingStage.value) {
    return qrSession.value?.message || '手机已确认，正在同步登录态...'
  }
  if (qrSession.value?.message) return qrSession.value.message
  switch (qrStatus.value) {
    case 'loading':
      return qrLoadingStageText.value
    case 'ready':
      return '请使用微信扫描二维码登录腾讯元宝'
    case 'scanned':
      return '已扫码，请在微信手机端确认'
    case 'confirmed':
      return '登录成功，凭据已保存至本机系统凭据库'
    case 'expired':
      return '二维码已过期，请点击刷新重新获取'
    case 'error':
      return qrError.value || '扫码登录异常，请刷新重试或改用 Cookie / cURL'
    default:
      return ''
  }
})

function isModalActive(seq: number) {
  return seq === modalSessionSeq && props.show
}

function getPollDelayMs(snapshot?: YuanbaoQRSession | null): number {
  if (!snapshot) return 400
  if (snapshot.status === 'loading' || snapshot.stage === 'syncing') {
    return 400
  }
  return 1000
}

function normalizeExpiresAtMs(expiresAt?: number): number | null {
  if (!expiresAt || !Number.isFinite(expiresAt) || expiresAt <= 0) return null
  return expiresAt > 1e12 ? expiresAt : expiresAt * 1000
}

function stopPolling() {
  if (pollTimer !== null) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

function stopCountdown() {
  if (countdownTimer !== null) {
    window.clearInterval(countdownTimer)
    countdownTimer = null
  }
}

function updateRemainingSeconds() {
  const expiresAtMs = normalizeExpiresAtMs(qrSession.value?.expiresAt)
  if (expiresAtMs === null || qrSession.value?.status !== 'ready') {
    remainingSeconds.value = null
    stopCountdown()
    return
  }
  const secs = Math.max(0, Math.ceil((expiresAtMs - Date.now()) / 1000))
  remainingSeconds.value = secs
  if (secs <= 0) {
    stopCountdown()
  }
}

function syncCountdownFromSession(session?: YuanbaoQRSession | null) {
  stopCountdown()
  const expiresAtMs = normalizeExpiresAtMs(session?.expiresAt)
  if (!session || session.status !== 'ready' || expiresAtMs === null) {
    remainingSeconds.value = null
    return
  }
  updateRemainingSeconds()
  if ((remainingSeconds.value ?? 0) > 0) {
    countdownTimer = window.setInterval(() => {
      updateRemainingSeconds()
    }, 1000)
  }
}

function cancelActiveQRSession() {
  stopPolling()
  stopCountdown()
  remainingSeconds.value = null
  const sessionId = activeQRSessionId
  activeQRSessionId = null
  if (sessionId) {
    void CancelYuanbaoQRLogin(sessionId).catch(() => {
      // Ignore best-effort cancellation errors
    })
  }
}

async function fetchStatus(seq: number): Promise<YuanbaoAccountStatus | null> {
  checkingStatus.value = true
  try {
    const next = await GetYuanbaoAccountStatus()
    if (!isModalActive(seq)) return null
    status.value = next
    return next
  } catch (e) {
    if (!isModalActive(seq)) return null
    message.error(getErrorMessage(e, '获取腾讯元宝账号状态失败'))
    return null
  } finally {
    if (seq === modalSessionSeq) {
      checkingStatus.value = false
    }
  }
}

async function startQRLogin(existingSeq?: number) {
  const seq = existingSeq ?? ++modalSessionSeq
  cancelActiveQRSession()
  qrLoading.value = true
  qrError.value = ''
  qrSession.value = {
    sessionId: '',
    status: 'loading',
    stage: 'launching',
    message: '正在启动本地浏览器...',
  }

  try {
    const session = await StartYuanbaoQRLogin()
    if (!isModalActive(seq)) {
      if (session?.sessionId) {
        void CancelYuanbaoQRLogin(session.sessionId).catch(() => {})
      }
      return
    }
    qrSession.value = session
    syncCountdownFromSession(session)
    if (session.sessionId) {
      activeQRSessionId = session.sessionId
    }
    if (session.status === 'confirmed') {
      activeQRSessionId = null
      stopCountdown()
      await handleQRConfirmed(seq)
      return
    }
    if (session.status === 'loading' || session.status === 'ready' || session.status === 'scanned') {
      if (session.sessionId) {
        startPolling(session.sessionId, seq, session)
      }
    } else {
      activeQRSessionId = null
      if (session.status === 'error') {
        qrError.value = session.message || '启动扫码登录失败'
      }
    }
  } catch (e) {
    if (!isModalActive(seq)) return
    const errMsg = getErrorMessage(e, '启动本机浏览器扫码失败')
    qrError.value = errMsg
    qrSession.value = {
      sessionId: '',
      status: 'error',
      stage: 'error',
      message: errMsg,
    }
  } finally {
    if (seq === modalSessionSeq) {
      qrLoading.value = false
    }
  }
}

function startPolling(sessionId: string, seq: number, initialSnapshot?: YuanbaoQRSession | null) {
  stopPolling()
  let consecutiveErrors = 0

  const scheduleNext = (delayMs: number) => {
    stopPolling()
    if (!isModalActive(seq) || activeQRSessionId !== sessionId) {
      return
    }
    pollTimer = window.setTimeout(async () => {
      pollTimer = null
      if (!isModalActive(seq) || activeQRSessionId !== sessionId) {
        return
      }
      try {
        const snapshot = await PollYuanbaoQRLogin(sessionId)
        if (!isModalActive(seq) || activeQRSessionId !== sessionId) {
          return
        }
        consecutiveErrors = 0
        qrSession.value = snapshot
        syncCountdownFromSession(snapshot)

        if (snapshot.status === 'confirmed') {
          activeQRSessionId = null
          stopPolling()
          stopCountdown()
          await handleQRConfirmed(seq)
          return
        }
        if (snapshot.status === 'expired' || snapshot.status === 'error') {
          activeQRSessionId = null
          stopPolling()
          stopCountdown()
          if (snapshot.status === 'error') {
            qrError.value = snapshot.message || '扫码登录失败'
          }
          return
        }
        scheduleNext(getPollDelayMs(snapshot))
      } catch (e) {
        if (!isModalActive(seq) || activeQRSessionId !== sessionId) {
          stopPolling()
          return
        }
        consecutiveErrors++
        if (consecutiveErrors >= 3) {
          cancelActiveQRSession()
          qrError.value = getErrorMessage(e, '轮询扫码状态失败，请刷新重试')
          qrSession.value = {
            sessionId,
            status: 'error',
            stage: 'error',
            message: qrError.value,
          }
          return
        }
        scheduleNext(getPollDelayMs(qrSession.value))
      }
    }, delayMs)
  }

  scheduleNext(getPollDelayMs(initialSnapshot))
}

async function handleQRConfirmed(seq: number) {
  message.success('腾讯元宝登录成功')
  const latest = await fetchStatus(seq)
  if (!isModalActive(seq)) return
  replacingCredentials.value = false
  if (latest) {
    emit('login', latest)
  }
}

async function handleSaveCookie() {
  const raw = cookieInput.value.trim()
  if (!raw) {
    cookieError.value = '请粘贴包含 hy_user 与 hy_token 的 Cookie 或浏览器 Copy as cURL 内容'
    return
  }
  const seq = ++modalSessionSeq
  qrLoading.value = false
  cancelActiveQRSession()
  savingCookie.value = true
  cookieError.value = ''
  try {
    await SaveYuanbaoCookie(raw)
    if (!isModalActive(seq)) return
    cookieInput.value = ''
    replacingCredentials.value = false
    const latest = await fetchStatus(seq)
    if (!isModalActive(seq)) return
    message.success('腾讯元宝凭据已安全保存')
    if (latest) {
      emit('login', latest)
    }
  } catch (e) {
    if (!isModalActive(seq)) return
    cookieError.value = getErrorMessage(e, '保存凭据失败，请确认内容包含 hy_user 与 hy_token')
  } finally {
    if (seq === modalSessionSeq) {
      savingCookie.value = false
    }
  }
}

async function handleLogout() {
  const seq = ++modalSessionSeq
  cancelActiveQRSession()
  loggingOut.value = true
  try {
    await LogoutYuanbao()
    if (!isModalActive(seq)) return
    replacingCredentials.value = false
    cookieInput.value = ''
    cookieError.value = ''
    qrSession.value = null
    qrError.value = ''
    await fetchStatus(seq)
    if (!isModalActive(seq)) return
    emit('logout')
    message.success('已退出腾讯元宝账号')
    if (activeTab.value === 'qr' && status.value?.chromeAvailable) {
      await startQRLogin(seq)
    }
  } catch (e) {
    if (!isModalActive(seq)) return
    message.error(getErrorMessage(e, '退出腾讯元宝账号失败'))
  } finally {
    if (seq === modalSessionSeq) {
      loggingOut.value = false
    }
  }
}

function enterReplaceCredentials() {
  replacingCredentials.value = true
  cookieError.value = ''
  qrError.value = ''
  if (status.value?.chromeAvailable) {
    activeTab.value = 'qr'
    void startQRLogin()
  } else {
    modalSessionSeq++
    qrLoading.value = false
    cancelActiveQRSession()
    activeTab.value = 'cookie'
  }
}

function cancelReplaceCredentials() {
  modalSessionSeq++
  qrLoading.value = false
  cancelActiveQRSession()
  replacingCredentials.value = false
}

function handleTabChange(nextTab: string | number) {
  const tab: 'qr' | 'cookie' = nextTab === 'cookie' ? 'cookie' : 'qr'
  if (tab === activeTab.value) return
  activeTab.value = tab
  if (!props.show || isLoggedInView.value) return
  if (tab === 'cookie') {
    modalSessionSeq++
    qrLoading.value = false
    cancelActiveQRSession()
  } else if (tab === 'qr' && status.value?.chromeAvailable && !activeQRSessionId && !qrLoading.value) {
    void startQRLogin()
  }
}

function close() {
  modalSessionSeq++
  qrLoading.value = false
  cancelActiveQRSession()
  emit('update:show', false)
}

async function openModalSession() {
  const seq = ++modalSessionSeq
  cancelActiveQRSession()
  replacingCredentials.value = Boolean(props.forceRelogin)
  cookieError.value = ''
  qrError.value = ''
  qrSession.value = null

  const latest = await fetchStatus(seq)
  if (!isModalActive(seq)) return
  if (!latest?.loggedIn || props.forceRelogin) {
    if (latest?.chromeAvailable) {
      activeTab.value = 'qr'
      await startQRLogin(seq)
    } else {
      activeTab.value = 'cookie'
    }
  }
}

watch(
  () => props.show,
  async (visible) => {
    if (visible) {
      await openModalSession()
    } else {
      modalSessionSeq++
      qrLoading.value = false
      cancelActiveQRSession()
    }
  }
)

onMounted(async () => {
  if (props.show) {
    await openModalSession()
  }
})

onUnmounted(() => {
  modalSessionSeq++
  cancelActiveQRSession()
})
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    style="width: 480px"
    title="腾讯元宝账号（视频号免证书直下）"
    :mask-closable="true"
    @update:show="emit('update:show', $event)"
  >
    <div class="yuanbao-login space-y-4">
      <NAlert type="info" :bordered="false" :show-icon="true">
        <template #icon>
          <ShieldCheckmarkOutline class="w-4 h-4" />
        </template>
        <span class="text-xs leading-relaxed">
          仅限使用个人腾讯元宝账号（建议小号）低频存档，凭据仅存于本机系统凭据库，绝不上传第三方服务器。
        </span>
      </NAlert>

      <!-- Initial status loading -->
      <div v-if="checkingStatus && !status" class="py-10 flex flex-col items-center gap-3">
        <NSpin size="large" />
        <p class="text-xs text-text-secondary">正在检查本地凭据与浏览器环境...</p>
      </div>

      <!-- Logged-in summary view -->
      <div v-else-if="isLoggedInView" class="ed-inset p-5 text-center space-y-3">
        <div class="w-12 h-12 rounded-full mx-auto flex items-center justify-center bg-[var(--plat-wechat-soft)] text-[var(--plat-wechat)]">
          <CheckmarkCircleOutline class="w-7 h-7" />
        </div>
        <div>
          <div class="flex items-center justify-center gap-2 mb-1 flex-wrap">
            <h3 class="text-base font-semibold">已连接腾讯元宝</h3>
            <NTag type="success" size="tiny">凭据已托管</NTag>
            <NTag v-if="status?.maskedUserId" size="tiny" class="font-mono">
              账号 {{ status.maskedUserId }}
            </NTag>
          </div>
          <p class="text-xs text-text-secondary">
            可在首页直接粘贴 <code class="font-mono">weixin.qq.com/sph/...</code> 分享链接免证书直下明文 MP4、图集与 BGM。
          </p>
        </div>

        <div class="text-xs text-text-tertiary pt-1">
          <template v-if="status?.chromeAvailable">
            本机扫码环境就绪：<span class="font-mono break-all">{{ status.chromePath }}</span>
          </template>
          <template v-else>
            未检测到本机 Chrome / Edge，后续更换凭据可使用 Cookie / cURL 导入。
          </template>
        </div>

        <NSpace justify="center" class="pt-2">
          <NButton size="small" @click="enterReplaceCredentials">
            <template #icon>
              <KeyOutline class="w-4 h-4" />
            </template>
            更换凭据
          </NButton>
          <NButton
            size="small"
            type="error"
            secondary
            :loading="loggingOut"
            @click="handleLogout"
          >
            <template #icon>
              <LogOutOutline class="w-4 h-4" />
            </template>
            退出元宝账号
          </NButton>
        </NSpace>
      </div>

      <!-- Logged-out or replacing credentials: 2-tab auth flow -->
      <div v-else>
        <NTabs :value="activeTab" type="segment" animated @update:value="handleTabChange">
          <NTabPane name="qr" tab="扫码登录 (本机浏览器)">
            <div class="pt-3 text-center space-y-3">
              <template v-if="status && !status.chromeAvailable">
                <NAlert type="warning" :bordered="false" class="text-left">
                  未检测到本机安装的 Chrome / Edge / Chromium 浏览器，无法启动本地扫码会话。请切换至「粘贴 Cookie / cURL」手动导入凭据。
                </NAlert>
                <NButton type="primary" size="small" @click="handleTabChange('cookie')">
                  前往粘贴 Cookie / cURL
                </NButton>
              </template>

              <template v-else>
                <div class="qr-container relative inline-block">
                  <div class="relative w-[210px] h-[210px] flex items-center justify-center">
                    <div
                      v-if="qrStatus === 'loading' && !qrSession?.qrDataUrl"
                      class="w-full h-full flex flex-col items-center justify-center gap-2.5 bg-inset rounded px-3"
                    >
                      <NSpin size="large" />
                      <span class="text-xs text-text-secondary">{{ qrLoadingStageText }}</span>
                    </div>

                    <template v-else>
                      <img
                        v-if="qrSession?.qrDataUrl"
                        :src="qrSession.qrDataUrl"
                        alt="腾讯元宝登录二维码"
                        class="w-full h-full rounded object-contain"
                        :class="{
                          'opacity-25':
                            qrStatus === 'expired' ||
                            isScannedStage ||
                            isSyncingStage ||
                            qrStatus === 'error',
                        }"
                      />
                      <div
                        v-else
                        class="w-full h-full flex flex-col items-center justify-center gap-2 bg-inset rounded text-text-tertiary"
                      >
                        <QrCodeOutline class="w-10 h-10 opacity-50" />
                      </div>

                      <div
                        v-if="isScannedStage"
                        class="absolute inset-0 flex flex-col items-center justify-center bg-black/60 rounded px-3 gap-2"
                      >
                        <span class="inline-flex items-center gap-1 px-2.5 py-1 rounded-full text-xs font-semibold bg-[var(--plat-wechat)] text-[#041a0d]">
                          <CheckmarkCircleOutline class="w-3.5 h-3.5" />
                          已扫码，请在微信手机端确认
                        </span>
                      </div>

                      <div
                        v-else-if="isSyncingStage"
                        class="absolute inset-0 flex flex-col items-center justify-center bg-black/65 rounded px-3 gap-2.5"
                      >
                        <NSpin size="medium" />
                        <p class="text-white text-xs font-medium">
                          手机已确认，正在同步登录态...
                        </p>
                      </div>

                      <div
                        v-else-if="qrStatus === 'expired' || qrStatus === 'error'"
                        class="absolute inset-0 flex flex-col items-center justify-center bg-black/70 rounded px-3 gap-2.5"
                      >
                        <p class="text-white text-xs font-medium">
                          {{ qrStatus === 'expired' ? '二维码已过期' : '获取二维码失败' }}
                        </p>
                        <NButton type="primary" size="small" @click="startQRLogin()">
                          <template #icon>
                            <RefreshOutline class="w-4 h-4" />
                          </template>
                          刷新二维码
                        </NButton>
                      </div>
                    </template>
                  </div>
                </div>

                <div class="space-y-1.5 px-2">
                  <div class="flex items-center justify-center gap-2 flex-wrap">
                    <p class="text-xs text-text-secondary">
                      {{ qrStatusText }}
                    </p>
                    <NTag
                      v-if="qrStatus === 'ready' && remainingSeconds !== null"
                      :type="remainingSeconds <= 30 ? 'warning' : 'default'"
                      size="tiny"
                      class="font-mono tabular-nums"
                    >
                      <template #icon>
                        <TimeOutline class="w-3 h-3" />
                      </template>
                      剩余 {{ remainingSeconds }} 秒
                    </NTag>
                  </div>

                  <div class="flex items-center justify-center gap-3 flex-wrap pt-0.5">
                    <NButton
                      size="tiny"
                      quaternary
                      :loading="qrLoading"
                      :disabled="isSyncingStage"
                      @click="startQRLogin()"
                    >
                      <template #icon>
                        <RefreshOutline class="w-3.5 h-3.5" />
                      </template>
                      重新获取
                    </NButton>
                    <button
                      v-if="showCookieFallbackLink"
                      type="button"
                      class="text-xs text-text-tertiary hover:text-accent bg-transparent border-0 p-0 cursor-pointer underline-offset-2 hover:underline transition-colors"
                      @click="handleTabChange('cookie')"
                    >
                      仍无法扫码？切换 Cookie / cURL
                    </button>
                  </div>
                </div>
              </template>
            </div>
          </NTabPane>

          <NTabPane name="cookie" tab="粘贴 Cookie / cURL">
            <div class="pt-3 space-y-3">
              <p class="text-xs text-text-secondary leading-relaxed">
                在浏览器打开 <code class="font-mono text-text-primary">yuanbao.tencent.com</code> 并登录后，按 F12 打开开发者工具 → Network，复制任意请求的
                <code class="font-mono text-text-primary">Copy as cURL</code> 或包含 <code class="font-mono text-text-primary">hy_user</code> 与 <code class="font-mono text-text-primary">hy_token</code> 的 Cookie 粘贴到下方：
              </p>

              <NInput
                v-model:value="cookieInput"
                type="textarea"
                :rows="5"
                placeholder="支持粘贴 hy_user=...; hy_token=... 、Cookie: 请求头或完整 Copy as cURL 命令"
              />

              <NAlert v-if="cookieError" type="error" :bordered="false" :show-icon="true">
                {{ cookieError }}
              </NAlert>

              <div class="flex justify-end gap-2">
                <NButton v-if="replacingCredentials" size="small" @click="cancelReplaceCredentials">
                  取消更换
                </NButton>
                <NButton
                  type="primary"
                  size="small"
                  :loading="savingCookie"
                  :disabled="!cookieInput.trim()"
                  @click="handleSaveCookie"
                >
                  保存凭据
                </NButton>
              </div>
            </div>
          </NTabPane>
        </NTabs>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-between items-center">
        <div>
          <NButton
            v-if="status?.loggedIn && replacingCredentials"
            size="small"
            quaternary
            @click="cancelReplaceCredentials"
          >
            返回账号信息
          </NButton>
        </div>
        <NButton @click="close">关闭</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.qr-container {
  border: 1px solid var(--border-default);
  border-radius: 12px;
  padding: 10px;
  background: #ffffff;
}
</style>
