<script setup lang="ts">
// 临时短路说明（有待观察）：抖音官方 douyin-open-cli 在 v1.0.12 版本中移除了
// comment list / comment reply-list / video get / user profile 等核心命令，
// 当前所有前端入口已通过 DOUYIN_CLI_COMMENTS_ENABLED 开关隐藏，本登录弹窗组件暂予保留待观察。
import { ref, onMounted, onUnmounted, watch } from 'vue'
import { NModal, NButton, NSpin, NTag, NSpace, NAlert, useMessage } from 'naive-ui'
import {
  LogOutOutline,
  RefreshOutline,
  CheckmarkCircleOutline,
  DownloadOutline,
  LogoTiktok,
  PersonCircleOutline
} from '@vicons/ionicons5'
import QRCode from 'qrcode'
import ProxiedImage from '@/components/ProxiedImage.vue'
import type { DouyinCLIStatus } from '@/types'
import { useAppStore } from '@/stores/app'
import {
  GetDouyinCLIStatus,
  BeginDouyinLogin,
  PollDouyinLogin,
  DouyinLogout
} from '../../wailsjs/go/main/App'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'login', status: DouyinCLIStatus): void
  (e: 'logout'): void
}>()

const store = useAppStore()
const message = useMessage()

const loading = ref(false)
const checkingStatus = ref(false)
const installing = ref(false)
const cliStatus = ref<DouyinCLIStatus | null>(null)
const qrCodeImage = ref('')
const qrStatus = ref<'idle' | 'loading' | 'ready' | 'expired' | 'success'>('idle')
const errorText = ref('')
const logoutSuccess = ref(false)
const pollTimer = ref<number | null>(null)
let modalSessionId = 0

function isSessionActive(sessionId: number) {
  return sessionId === modalSessionId && props.show
}

function formatExpiry(raw?: string) {
  if (!raw) return ''
  const parsed = new Date(raw)
  if (Number.isNaN(parsed.getTime())) return raw
  return parsed.toLocaleString()
}

async function refreshStatus(sessionId: number): Promise<DouyinCLIStatus | null> {
  checkingStatus.value = true
  try {
    const status = await GetDouyinCLIStatus()
    if (!isSessionActive(sessionId)) return null
    cliStatus.value = status
    if (status.cliAvailable) {
      store.douyinCliAvailable = true
      if (store.appInfo) {
        store.appInfo.douyinCliAvailable = true
        if (status.cliPath) {
          store.appInfo.douyinCliPath = status.cliPath
        }
      }
    }
    return status
  } catch (e) {
    if (!isSessionActive(sessionId)) return null
    errorText.value = getErrorMessage(e, '检查抖音 CLI 状态失败')
    return null
  } finally {
    if (sessionId === modalSessionId) {
      checkingStatus.value = false
    }
  }
}

async function handleInstallCLI() {
  const sessionId = ++modalSessionId
  installing.value = true
  errorText.value = ''
  try {
    await store.installDouyinCLI()
    if (!isSessionActive(sessionId)) return
    message.success('抖音 Open CLI 安装成功')
    const status = await refreshStatus(sessionId)
    if (!isSessionActive(sessionId)) return
    if (status?.cliAvailable && !status.loggedIn) {
      await startQRLogin(sessionId)
    }
  } catch (e) {
    if (!isSessionActive(sessionId)) return
    errorText.value = getErrorMessage(e, '安装抖音 Open CLI 失败')
    message.error(errorText.value)
  } finally {
    if (sessionId === modalSessionId) {
      installing.value = false
    }
  }
}

async function startQRLogin(existingSessionId?: number) {
  const sessionId = existingSessionId ?? ++modalSessionId
  stopPolling()
  loading.value = true
  qrStatus.value = 'loading'
  qrCodeImage.value = ''
  errorText.value = ''
  logoutSuccess.value = false

  try {
    const session = await BeginDouyinLogin()
    if (!isSessionActive(sessionId)) return
    if (session.loggedIn) {
      qrStatus.value = 'success'
      const status = await refreshStatus(sessionId)
      if (!isSessionActive(sessionId)) return
      if (status?.commentsReady) {
        emit('login', status)
      }
      return
    }
    if (session.qrImageDataUrl) {
      qrCodeImage.value = session.qrImageDataUrl
    } else if (session.verificationUrl) {
      const dataUrl = await QRCode.toDataURL(session.verificationUrl, {
        width: 220,
        margin: 2,
        color: { dark: '#000000', light: '#ffffff' }
      })
      if (!isSessionActive(sessionId)) return
      qrCodeImage.value = dataUrl
    } else {
      throw new Error('未收到抖音登录二维码')
    }
    qrStatus.value = 'ready'
    const intervalMs = Math.max(1500, (session.retryAfterSeconds || 2) * 1000)
    startPolling(intervalMs, sessionId)
  } catch (e) {
    if (!isSessionActive(sessionId)) return
    errorText.value = getErrorMessage(e, '生成抖音登录二维码失败')
    qrStatus.value = 'expired'
    message.error(errorText.value)
  } finally {
    if (sessionId === modalSessionId) {
      loading.value = false
    }
  }
}

function startPolling(intervalMs: number, sessionId: number) {
  stopPolling()
  let inFlight = false
  let consecutiveErrors = 0
  pollTimer.value = window.setInterval(async () => {
    if (!isSessionActive(sessionId)) {
      stopPolling()
      return
    }
    if (inFlight) return
    inFlight = true
    try {
      const result = await PollDouyinLogin()
      if (!isSessionActive(sessionId)) {
        stopPolling()
        return
      }
      consecutiveErrors = 0
      if (result.loggedIn) {
        stopPolling()
        qrStatus.value = 'success'
        message.success('抖音 CLI 登录成功')
        const status = await refreshStatus(sessionId)
        if (!isSessionActive(sessionId)) return
        if (status?.commentsReady) {
          emit('login', status)
        }
      } else if (result.status === 'expired' || result.status === 'failed') {
        stopPolling()
        qrStatus.value = 'expired'
      }
    } catch (e) {
      if (!isSessionActive(sessionId)) {
        stopPolling()
        return
      }
      console.error('Poll Douyin login error:', e)
      consecutiveErrors++
      if (consecutiveErrors >= 3) {
        stopPolling()
        qrStatus.value = 'expired'
        errorText.value = getErrorMessage(e, '检查抖音扫码状态失败，请刷新重试')
      }
    } finally {
      inFlight = false
    }
  }, intervalMs)
}

function stopPolling() {
  if (pollTimer.value !== null) {
    clearInterval(pollTimer.value)
    pollTimer.value = null
  }
}

async function handleLogout() {
  const sessionId = ++modalSessionId
  stopPolling()
  errorText.value = ''
  try {
    await DouyinLogout()
    if (!isSessionActive(sessionId)) return
    logoutSuccess.value = true
    await refreshStatus(sessionId)
    if (!isSessionActive(sessionId)) return
    emit('logout')
    message.success('已退出抖音 CLI 登录')
  } catch (e) {
    if (!isSessionActive(sessionId)) return
    errorText.value = getErrorMessage(e, '退出登录失败')
    message.error(errorText.value)
  }
}

function close() {
  modalSessionId++
  stopPolling()
  emit('update:show', false)
}

async function initializeModal() {
  const sessionId = ++modalSessionId
  stopPolling()
  errorText.value = ''
  logoutSuccess.value = false
  const status = await refreshStatus(sessionId)
  if (!isSessionActive(sessionId)) return
  if (status?.cliAvailable && !status.loggedIn) {
    await startQRLogin(sessionId)
  }
}

watch(() => props.show, async (newVal) => {
  if (newVal) {
    await initializeModal()
  } else {
    modalSessionId++
    stopPolling()
  }
})

onMounted(async () => {
  if (props.show) {
    await initializeModal()
  }
})

onUnmounted(() => {
  modalSessionId++
  stopPolling()
})
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    style="width: 420px"
    title="抖音账号（复用 douyin-open-cli）"
    :mask-closable="true"
    @update:show="emit('update:show', $event)"
  >
    <div class="douyin-login">
      <NAlert v-if="errorText" type="error" class="w-full mb-4" :show-icon="true">
        {{ errorText }}
      </NAlert>

      <!-- Status loading / check failed -->
      <div v-if="!cliStatus && checkingStatus" class="text-center w-full py-8">
        <NSpin size="large" />
        <p class="text-sm text-text-secondary mt-3">正在检查抖音 CLI 状态...</p>
      </div>

      <div v-else-if="!cliStatus" class="text-center w-full py-4">
        <p class="text-sm text-text-secondary mb-4">无法获取抖音 Open CLI 状态，请重试。</p>
        <NButton type="primary" @click="initializeModal">重试检查</NButton>
      </div>

      <!-- CLI Not Installed -->
      <div v-else-if="!cliStatus.cliAvailable" class="text-center w-full py-2">
        <LogoTiktok class="w-12 h-12 mx-auto mb-3 text-text-secondary" />
        <h3 class="text-base font-semibold mb-2">尚未检测到 douyin-open-cli</h3>
        <p class="text-sm text-text-secondary mb-4">
          获取抖音评论区与楼中楼无水印原图需要官方 <code>douyin-open-cli</code> 支持。点击下方按钮自动下载官方安装脚本完成安装。
        </p>
        <NButton type="primary" :loading="installing" @click="handleInstallCLI">
          <template #icon>
            <DownloadOutline class="w-4 h-4" />
          </template>
          一键安装抖音 CLI
        </NButton>
      </div>

      <!-- Logged In & Ready -->
      <div v-else-if="cliStatus.commentsReady" class="text-center w-full py-2">
        <div class="avatar-wrapper mb-3">
          <div class="avatar-container">
            <ProxiedImage
              v-if="cliStatus.avatar"
              :src="cliStatus.avatar"
              alt="avatar"
              class="avatar-img-wrapper"
            >
              <template #placeholder>
                <PersonCircleOutline class="fallback-icon" />
              </template>
            </ProxiedImage>
            <div v-else class="avatar-fallback">
              <PersonCircleOutline class="fallback-icon" />
            </div>
          </div>
        </div>
        <h3 class="text-lg font-semibold mb-2">{{ cliStatus.nickname || '抖音个人账号' }}</h3>
        <NSpace justify="center" class="mb-3">
          <NTag type="success" size="small">已授权 · 可抓评论区原图</NTag>
          <NTag v-if="cliStatus.uniqueId" type="info" size="small">抖音号: {{ cliStatus.uniqueId }}</NTag>
        </NSpace>
        <p v-if="cliStatus.expiresAt" class="text-xs text-text-secondary mb-2">
          凭证有效期至：{{ formatExpiry(cliStatus.expiresAt) }}
        </p>
        <p class="text-xs text-text-tertiary">
          直接复用官方 douyin-open-cli 登录态（系统钥匙串/凭据库托管），仅用于获取评论区无水印原图，过期后重新扫码即可。
        </p>
      </div>

      <!-- Logged In but Missing Scope or Expired Credentials -->
      <div v-else-if="cliStatus.loggedIn && !logoutSuccess && qrStatus === 'idle'" class="text-center w-full py-2">
        <h3 class="text-base font-semibold mb-2">当前抖音登录态缺少评论区权限或已失效</h3>
        <p v-if="cliStatus.missingScopes && cliStatus.missingScopes.length > 0" class="text-xs text-text-secondary mb-2">
          缺少权限范围：<code class="font-mono">{{ cliStatus.missingScopes.join(', ') }}</code>
        </p>
        <p v-if="cliStatus.credentialStatus" class="text-xs text-text-tertiary mb-4">
          凭证状态：{{ cliStatus.credentialStatus }}
        </p>
        <NSpace justify="center">
          <NButton type="primary" @click="startQRLogin()">重新扫码授权</NButton>
          <NButton @click="handleLogout">退出登录</NButton>
        </NSpace>
      </div>

      <!-- Logout Success -->
      <div v-else-if="logoutSuccess" class="text-center w-full py-2">
        <CheckmarkCircleOutline class="w-14 h-14 mx-auto mb-3 text-success" />
        <h3 class="text-lg font-semibold mb-2">已退出登录</h3>
        <p class="text-sm text-text-secondary mb-4">重新扫码授权后即可继续获取评论区图片</p>
        <NButton type="primary" @click="startQRLogin()">重新扫码登录</NButton>
      </div>

      <!-- QR Code Login -->
      <div v-else class="text-center w-full">
        <p class="text-sm text-text-secondary mb-4">
          使用抖音 App「扫一扫」扫描下方二维码，授权后即可获取评论区无水印原图
        </p>

        <div class="qr-container relative inline-block mb-4">
          <div class="relative w-[220px] h-[220px]">
            <div v-if="loading" class="w-full h-full flex items-center justify-center bg-tertiary rounded">
              <NSpin size="large" />
            </div>
            <template v-else>
              <img
                v-if="qrCodeImage"
                :src="qrCodeImage"
                alt="Douyin Login QR Code"
                class="w-full h-full rounded object-contain"
                :class="{ 'opacity-30': qrStatus === 'expired' }"
              />
              <div
                v-if="qrStatus === 'expired'"
                class="absolute inset-0 flex flex-col items-center justify-center bg-black/60 rounded"
              >
                <p class="text-white mb-2">二维码已过期</p>
                <NButton size="small" @click="startQRLogin()">
                  <template #icon>
                    <RefreshOutline class="w-4 h-4" />
                  </template>
                  刷新二维码
                </NButton>
              </div>
            </template>
          </div>
        </div>

        <p class="text-sm text-text-secondary">
          <template v-if="qrStatus === 'ready'">打开抖音 App 扫描二维码并在手机上确认</template>
          <template v-else-if="qrStatus === 'expired'">二维码已过期或加载失败，请刷新</template>
          <template v-else-if="qrStatus === 'success'">登录成功！</template>
        </p>
        <p class="text-xs text-text-tertiary mt-3 px-2">
          仅支持抖音个人账号，登录凭证约 1 天有效；本应用不存储您的抖音凭据。
        </p>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-between items-center">
        <div>
          <NButton
            v-if="cliStatus && cliStatus.loggedIn"
            type="error"
            text
            @click="handleLogout"
          >
            <template #icon>
              <LogOutOutline class="w-4 h-4" />
            </template>
            退出登录
          </NButton>
        </div>
        <NButton @click="close">关闭</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.douyin-login {
  min-height: 240px;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
}

.qr-container {
  border: 1px solid var(--border-default);
  border-radius: 12px;
  padding: 10px;
  background: #ffffff;
}

.text-success {
  color: var(--success);
}

.avatar-wrapper {
  display: flex;
  justify-content: center;
}

.avatar-container {
  width: 76px;
  height: 76px;
  border-radius: 50%;
  overflow: hidden;
  border: 1px solid var(--border-default);
  background: var(--bg-inset);
}

.avatar-img-wrapper {
  width: 100%;
  height: 100%;
}

.avatar-img-wrapper :deep(img) {
  border-radius: 50%;
}

.avatar-fallback {
  width: 100%;
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  background: var(--bg-inset);
}

.fallback-icon {
  width: 44px;
  height: 44px;
  color: var(--text-tertiary);
}
</style>
