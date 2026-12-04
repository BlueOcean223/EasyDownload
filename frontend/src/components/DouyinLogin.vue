<script setup lang="ts">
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
const installing = ref(false)
const cliStatus = ref<DouyinCLIStatus | null>(null)
const qrCodeImage = ref('')
const qrStatus = ref<'idle' | 'loading' | 'ready' | 'expired' | 'success'>('idle')
const errorText = ref('')
const logoutSuccess = ref(false)
const pollTimer = ref<number | null>(null)

function formatExpiry(raw?: string) {
  if (!raw) return ''
  const parsed = new Date(raw)
  if (Number.isNaN(parsed.getTime())) return raw
  return parsed.toLocaleString()
}

async function refreshStatus(): Promise<DouyinCLIStatus | null> {
  try {
    const status = await GetDouyinCLIStatus()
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
    errorText.value = getErrorMessage(e, '检查抖音 CLI 状态失败')
    return null
  }
}

async function handleInstallCLI() {
  installing.value = true
  errorText.value = ''
  try {
    await store.installDouyinCLI()
    message.success('抖音 Open CLI 安装成功')
    const status = await refreshStatus()
    if (status?.cliAvailable && !status.commentsReady) {
      await startQRLogin()
    }
  } catch (e) {
    errorText.value = getErrorMessage(e, '安装抖音 Open CLI 失败')
    message.error(errorText.value)
  } finally {
    installing.value = false
  }
}

async function startQRLogin() {
  stopPolling()
  loading.value = true
  qrStatus.value = 'loading'
  qrCodeImage.value = ''
  errorText.value = ''
  logoutSuccess.value = false

  try {
    const session = await BeginDouyinLogin()
    if (session.loggedIn) {
      qrStatus.value = 'success'
      const status = await refreshStatus()
      if (status) {
        emit('login', status)
      }
      return
    }
    if (session.qrImageDataUrl) {
      qrCodeImage.value = session.qrImageDataUrl
    } else if (session.verificationUrl) {
      qrCodeImage.value = await QRCode.toDataURL(session.verificationUrl, {
        width: 220,
        margin: 2,
        color: { dark: '#000000', light: '#ffffff' }
      })
    } else {
      throw new Error('未收到抖音登录二维码')
    }
    qrStatus.value = 'ready'
    const intervalMs = Math.max(1500, (session.retryAfterSeconds || 2) * 1000)
    startPolling(intervalMs)
  } catch (e) {
    errorText.value = getErrorMessage(e, '生成抖音登录二维码失败')
    qrStatus.value = 'expired'
    message.error(errorText.value)
  } finally {
    loading.value = false
  }
}

function startPolling(intervalMs: number) {
  stopPolling()
  let inFlight = false
  pollTimer.value = window.setInterval(async () => {
    if (inFlight) return
    inFlight = true
    try {
      const result = await PollDouyinLogin()
      if (result.loggedIn) {
        stopPolling()
        qrStatus.value = 'success'
        message.success('抖音 CLI 登录成功')
        const status = await refreshStatus()
        if (status) {
          emit('login', status)
        }
      } else if (result.status === 'expired' || result.status === 'failed') {
        stopPolling()
        qrStatus.value = 'expired'
      }
    } catch (e) {
      console.error('Poll Douyin login error:', e)
    } finally {
      inFlight = false
    }
  }, intervalMs)
}

function stopPolling() {
  if (pollTimer.value) {
    clearInterval(pollTimer.value)
    pollTimer.value = null
  }
}

async function handleLogout() {
  stopPolling()
  errorText.value = ''
  try {
    await DouyinLogout()
    logoutSuccess.value = true
    await refreshStatus()
    emit('logout')
    message.success('已退出抖音 CLI 登录')
  } catch (e) {
    errorText.value = getErrorMessage(e, '退出登录失败')
    message.error(errorText.value)
  }
}

function close() {
  stopPolling()
  emit('update:show', false)
}

async function initializeModal() {
  errorText.value = ''
  logoutSuccess.value = false
  const status = await refreshStatus()
  if (status?.cliAvailable && !status.commentsReady) {
    await startQRLogin()
  }
}

watch(() => props.show, async (newVal) => {
  if (newVal) {
    await initializeModal()
  } else {
    stopPolling()
  }
})

onMounted(async () => {
  if (props.show) {
    await initializeModal()
  }
})

onUnmounted(() => {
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

      <!-- CLI Not Installed -->
      <div v-if="cliStatus && !cliStatus.cliAvailable" class="text-center w-full py-2">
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

      <!-- Logged In -->
      <div v-else-if="cliStatus && cliStatus.commentsReady" class="text-center w-full py-2">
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

      <!-- Logout Success -->
      <div v-else-if="logoutSuccess" class="text-center w-full py-2">
        <CheckmarkCircleOutline class="w-14 h-14 mx-auto mb-3 text-success" />
        <h3 class="text-lg font-semibold mb-2">已退出登录</h3>
        <p class="text-sm text-text-secondary mb-4">重新扫码授权后即可继续获取评论区图片</p>
        <NButton type="primary" @click="startQRLogin">重新扫码登录</NButton>
      </div>

      <!-- QR Code Login -->
      <div v-else class="text-center w-full">
        <p class="text-sm text-text-secondary mb-4">
          使用抖音 App「扫一扫」扫描下方二维码，授权后即可获取评论区无水印原图
        </p>

        <div class="qr-container relative inline-block mb-4">
          <div v-if="loading" class="w-[220px] h-[220px] flex items-center justify-center bg-tertiary rounded">
            <NSpin size="large" />
          </div>
          <template v-else>
            <img
              v-if="qrCodeImage"
              :src="qrCodeImage"
              alt="Douyin Login QR Code"
              class="w-[220px] h-[220px] rounded object-contain"
              :class="{ 'opacity-30': qrStatus === 'expired' }"
            />
            <div
              v-if="qrStatus === 'expired'"
              class="absolute inset-0 flex flex-col items-center justify-center bg-black/50 rounded"
            >
              <p class="text-white mb-2">二维码已过期</p>
              <NButton size="small" @click="startQRLogin">
                <template #icon>
                  <RefreshOutline class="w-4 h-4" />
                </template>
                刷新二维码
              </NButton>
            </div>
          </template>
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
