<script setup lang="ts">
import { ref, onMounted, onUnmounted, watch } from 'vue'
import { NModal, NButton, NSpin, NTag, NSpace, useMessage } from 'naive-ui'
import { LogOutOutline, RefreshOutline, CheckmarkCircleOutline, PersonCircleOutline } from '@vicons/ionicons5'
import type { BilibiliUserInfo, BilibiliQRCode } from '@/types'
import {
  GetBilibiliQRCode,
  PollBilibiliQRCode,
  GetBilibiliUserInfo,
  BilibiliLogout,
  HasBilibiliSessData
} from '../../wailsjs/go/main/App'
import QRCode from 'qrcode'
import ProxiedImage from '@/components/ProxiedImage.vue'
import { getErrorMessage } from '@/utils/errors'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'login', userInfo: BilibiliUserInfo): void
  (e: 'logout'): void
}>()

const message = useMessage()
const loading = ref(false)
const qrCodeData = ref<BilibiliQRCode | null>(null)
const qrCodeImage = ref('')
const userInfo = ref<BilibiliUserInfo | null>(null)
const pollTimer = ref<number | null>(null)
const qrStatus = ref<'loading' | 'ready' | 'scanned' | 'expired' | 'success'>('loading')
const logoutSuccess = ref(false)
let modalSessionId = 0

function isSessionActive(sessionId: number) {
  return sessionId === modalSessionId && props.show
}

// Check if already logged in
async function checkLoginStatus(sessionId: number) {
  try {
    // Use HasBilibiliSessData instead of GetBilibiliSessData for security
    // This only checks if credentials exist without exposing the actual value
    const hasSessData = await HasBilibiliSessData()
    if (!isSessionActive(sessionId)) return false
    if (hasSessData) {
      const info = await GetBilibiliUserInfo()
      if (!isSessionActive(sessionId)) return false
      if (info && info.isLogin) {
        userInfo.value = info
        return true
      }
    }
    userInfo.value = null
  } catch (e) {
    console.error('Failed to check login status:', e)
  }
  return false
}

// Generate QR code
async function generateQRCode(existingSessionId?: number) {
  const sessionId = existingSessionId ?? ++modalSessionId
  stopPolling()
  loading.value = true
  qrStatus.value = 'loading'
  qrCodeImage.value = ''
  logoutSuccess.value = false

  try {
    const qr = await GetBilibiliQRCode()
    if (!isSessionActive(sessionId)) return
    qrCodeData.value = qr

    // Generate QR code image
    const dataUrl = await QRCode.toDataURL(qr.url, {
      width: 200,
      margin: 2,
      color: {
        dark: '#000000',
        light: '#ffffff'
      }
    })
    if (!isSessionActive(sessionId)) return
    qrCodeImage.value = dataUrl

    qrStatus.value = 'ready'

    // Start polling
    startPolling(sessionId)
  } catch (e) {
    if (!isSessionActive(sessionId)) return
    message.error(getErrorMessage(e, '生成二维码失败'))
    qrStatus.value = 'expired'
  } finally {
    if (sessionId === modalSessionId) {
      loading.value = false
    }
  }
}

// Poll QR code status
function startPolling(sessionId: number) {
  stopPolling()
  let inFlight = false
  let consecutiveErrors = 0

  pollTimer.value = window.setInterval(async () => {
    if (!isSessionActive(sessionId)) {
      stopPolling()
      return
    }
    if (inFlight || !qrCodeData.value) return
    inFlight = true

    try {
      const status = await PollBilibiliQRCode(qrCodeData.value.qrcodeKey)
      if (!isSessionActive(sessionId)) {
        stopPolling()
        return
      }
      consecutiveErrors = 0

      switch (status.code) {
        case 0: { // Success
          qrStatus.value = 'success'
          stopPolling()
          message.success('登录成功')
          const info = await GetBilibiliUserInfo()
          if (!isSessionActive(sessionId)) return
          userInfo.value = info
          emit('login', info)
          break
        }
        case 86090: // Scanned, waiting confirm
          qrStatus.value = 'scanned'
          break
        case 86038: // Expired
          qrStatus.value = 'expired'
          stopPolling()
          break
        case 86101: // Not scanned
          // Keep waiting
          break
      }
    } catch (e) {
      if (!isSessionActive(sessionId)) {
        stopPolling()
        return
      }
      console.error('Poll error:', e)
      consecutiveErrors++
      if (consecutiveErrors >= 3) {
        stopPolling()
        qrStatus.value = 'expired'
        message.error(getErrorMessage(e, '检查扫码状态失败，请刷新重试'))
      }
    } finally {
      inFlight = false
    }
  }, 2000)
}

function stopPolling() {
  if (pollTimer.value !== null) {
    clearInterval(pollTimer.value)
    pollTimer.value = null
  }
}

async function handleLogout() {
  modalSessionId++
  stopPolling()
  try {
    await BilibiliLogout()
    userInfo.value = null
    logoutSuccess.value = true
    emit('logout')
  } catch (e) {
    message.error(getErrorMessage(e, '退出失败'))
  }
}

function close() {
  modalSessionId++
  stopPolling()
  emit('update:show', false)
}

async function openModalSession() {
  const sessionId = ++modalSessionId
  stopPolling()
  logoutSuccess.value = false
  const isLoggedIn = await checkLoginStatus(sessionId)
  if (!isSessionActive(sessionId)) return
  if (!isLoggedIn) {
    await generateQRCode(sessionId)
  }
}

// Watch show prop
watch(() => props.show, async (newVal) => {
  if (newVal) {
    await openModalSession()
  } else {
    modalSessionId++
    stopPolling()
  }
})

onMounted(async () => {
  if (props.show) {
    await openModalSession()
  }
})

onUnmounted(() => {
  modalSessionId++
  stopPolling()
})

function getVipLabel(userInfo: BilibiliUserInfo): string {
  // Only show VIP label if actually has active VIP
  if (!userInfo.isVip) {
    return '普通用户'
  }
  switch (userInfo.vipType) {
    case 1: return '月度大会员'
    case 2: return '年度大会员'
    default: return '大会员'
  }
}

</script>

<template>
  <NModal
    :show="show"
    preset="card"
    style="width: 400px"
    title="B站账号"
    :mask-closable="true"
    @update:show="emit('update:show', $event)"
  >
    <div class="bilibili-login">
      <!-- Logged in state -->
      <div v-if="userInfo && userInfo.isLogin" class="logged-in text-center w-full">
        <!-- Avatar with fallback using ProxiedImage -->
        <div class="avatar-wrapper mb-4">
          <div class="avatar-container">
            <ProxiedImage 
              v-if="userInfo.face"
              :src="userInfo.face"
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
        
        <h3 class="text-lg font-semibold mb-2">{{ userInfo.username }}</h3>
        <NSpace justify="center" class="mb-4">
          <NTag :type="userInfo.isVip ? 'warning' : 'default'" size="small">
            {{ getVipLabel(userInfo) }}
          </NTag>
          <NTag type="info" size="small">UID: {{ userInfo.uid }}</NTag>
        </NSpace>
        <p class="text-sm text-text-secondary mb-4">
          {{ userInfo.isVip ? '已解锁全部画质' : '登录后可下载1080P，大会员可下载更高画质' }}
        </p>
      </div>

      <!-- Logout success state -->
      <div v-else-if="logoutSuccess" class="logout-success text-center">
        <div class="success-icon mb-4">
          <CheckmarkCircleOutline class="w-16 h-16 text-success" />
        </div>
        <h3 class="text-lg font-semibold mb-2">退出登录成功</h3>
        <p class="text-sm text-text-secondary mb-4">
          您已成功退出B站账号
        </p>
        <NButton type="primary" @click="generateQRCode()">
          重新登录
        </NButton>
      </div>

      <!-- QR code login -->
      <div v-else class="qr-login text-center">
        <p class="text-sm text-text-secondary mb-4">
          使用B站APP扫码登录，解锁高清画质
        </p>
        
        <!-- QR Code -->
        <div class="qr-container relative inline-block mb-4">
          <div class="relative w-[200px] h-[200px]">
            <div v-if="loading" class="qr-placeholder w-full h-full flex items-center justify-center bg-tertiary rounded">
              <NSpin size="large" />
            </div>
            <template v-else>
              <img
                v-if="qrCodeImage"
                :src="qrCodeImage"
                alt="QR Code"
                class="w-full h-full rounded"
                :class="{ 'opacity-30': qrStatus === 'expired' || qrStatus === 'scanned' }"
              />

              <!-- Overlay for expired/scanned -->
              <div
                v-if="qrStatus === 'expired'"
                class="absolute inset-0 flex flex-col items-center justify-center bg-black/60 rounded"
              >
                <p class="text-white mb-2">二维码已过期</p>
                <NButton size="small" @click="generateQRCode()">
                  <template #icon>
                    <RefreshOutline class="w-4 h-4" />
                  </template>
                  刷新
                </NButton>
              </div>

              <div
                v-if="qrStatus === 'scanned'"
                class="absolute inset-0 flex items-center justify-center bg-black/60 rounded"
              >
                <p class="text-white">请在手机上确认登录</p>
              </div>
            </template>
          </div>
        </div>

        <!-- Status text -->
        <p class="text-sm text-text-secondary">
          <template v-if="qrStatus === 'ready'">
            打开B站APP扫描二维码
          </template>
          <template v-else-if="qrStatus === 'scanned'">
            扫描成功，请在手机上确认
          </template>
          <template v-else-if="qrStatus === 'expired'">
            二维码已过期，请刷新
          </template>
          <template v-else-if="qrStatus === 'success'">
            登录成功！
          </template>
        </p>
        
        <!-- Disclaimer -->
        <p class="text-xs text-text-tertiary mt-4 px-4">
          画质限制为 B站官方策略，与本应用无关。
        </p>
      </div>
    </div>

    <template #footer>
      <div class="flex justify-between items-center">
        <!-- Logout button on the left (only when logged in) -->
        <div>
          <NButton 
            v-if="userInfo && userInfo.isLogin" 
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
        
        <!-- Close button on the right -->
        <NButton @click="close">关闭</NButton>
      </div>
    </template>
  </NModal>
</template>

<style scoped>
.bilibili-login {
  min-height: 250px;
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
