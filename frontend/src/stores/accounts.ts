import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { BilibiliUserInfo, DouyinCLIStatus } from '@/types'
import {
  GetBilibiliUserInfo,
  GetDouyinCLIStatus,
  HasBilibiliSessData,
} from '../../wailsjs/go/main/App'

export const useAccountsStore = defineStore('accounts', () => {
  const bilibiliUser = ref<BilibiliUserInfo | null>(null)
  const hasBilibiliSessData = ref(false)
  const douyinStatus = ref<DouyinCLIStatus | null>(null)
  const initialized = ref(false)

  const bilibiliLoggedIn = computed(() => Boolean(bilibiliUser.value?.isLogin))
  const douyinReady = computed(() => Boolean(douyinStatus.value?.commentsReady))
  const connectedCount = computed(() => (bilibiliLoggedIn.value ? 1 : 0) + (douyinReady.value ? 1 : 0))

  async function refreshBilibili() {
    try {
      const hasSess = await HasBilibiliSessData()
      hasBilibiliSessData.value = hasSess
      if (hasSess) {
        const info = await GetBilibiliUserInfo()
        bilibiliUser.value = info && info.isLogin ? info : null
      } else {
        bilibiliUser.value = null
      }
    } catch (e) {
      console.error('Failed to refresh Bilibili account status:', e)
    }
    return bilibiliUser.value
  }

  async function refreshDouyin() {
    try {
      douyinStatus.value = await GetDouyinCLIStatus()
    } catch (e) {
      console.error('Failed to refresh Douyin CLI status:', e)
    }
    return douyinStatus.value
  }

  async function refreshAll() {
    await Promise.all([refreshBilibili(), refreshDouyin()])
    initialized.value = true
  }

  function setBilibiliUser(info: BilibiliUserInfo | null) {
    bilibiliUser.value = info && info.isLogin ? info : null
    hasBilibiliSessData.value = Boolean(info?.isLogin)
  }

  function clearBilibili() {
    bilibiliUser.value = null
    hasBilibiliSessData.value = false
  }

  function setDouyinStatus(status: DouyinCLIStatus | null) {
    douyinStatus.value = status
  }

  function clearDouyinAuth() {
    if (douyinStatus.value) {
      douyinStatus.value = {
        ...douyinStatus.value,
        loggedIn: false,
        commentsReady: false,
        nickname: '',
        avatar: '',
        uniqueId: '',
      }
    }
  }

  return {
    bilibiliUser,
    hasBilibiliSessData,
    douyinStatus,
    initialized,
    bilibiliLoggedIn,
    douyinReady,
    connectedCount,
    refreshBilibili,
    refreshDouyin,
    refreshAll,
    setBilibiliUser,
    clearBilibili,
    setDouyinStatus,
    clearDouyinAuth,
  }
})
