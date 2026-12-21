import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import type { BilibiliUserInfo, DouyinCLIStatus, YuanbaoAccountStatus } from '@/types'
import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import {
  GetBilibiliUserInfo,
  GetDouyinCLIStatus,
  GetYuanbaoAccountStatus,
  HasBilibiliSessData,
} from '../../wailsjs/go/main/App'

export const useAccountsStore = defineStore('accounts', () => {
  const bilibiliUser = ref<BilibiliUserInfo | null>(null)
  const hasBilibiliSessData = ref(false)
  const douyinStatus = ref<DouyinCLIStatus | null>(null)
  const yuanbaoStatus = ref<YuanbaoAccountStatus | null>(null)
  const yuanbaoLoginRevision = ref(0)
  const initialized = ref(false)

  const bilibiliLoggedIn = computed(() => Boolean(bilibiliUser.value?.isLogin))
  // 临时短路（有待观察）：抖音官方 douyin-open-cli 暂时移除了评论与用户资料命令，前端暂停展示该状态。
  const douyinReady = computed(() => DOUYIN_CLI_COMMENTS_ENABLED && Boolean(douyinStatus.value?.commentsReady))
  const yuanbaoLoggedIn = computed(() => WECHAT_YUANBAO_LINK_ENABLED && Boolean(yuanbaoStatus.value?.loggedIn))
  const connectedCount = computed(
    () => (bilibiliLoggedIn.value ? 1 : 0) + (douyinReady.value ? 1 : 0) + (yuanbaoLoggedIn.value ? 1 : 0)
  )

  let bilibiliRefreshSeq = 0
  let douyinRefreshSeq = 0
  let yuanbaoRefreshSeq = 0

  async function refreshBilibili() {
    const seq = ++bilibiliRefreshSeq
    try {
      const hasSess = await HasBilibiliSessData()
      if (seq !== bilibiliRefreshSeq) return bilibiliUser.value
      hasBilibiliSessData.value = hasSess
      if (hasSess) {
        const info = await GetBilibiliUserInfo()
        if (seq !== bilibiliRefreshSeq) return bilibiliUser.value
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
    // 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了评论与用户资料命令，
    // 启动和打开弹窗时不再触发外部 CLI 状态探测；实现暂予保留。
    if (!DOUYIN_CLI_COMMENTS_ENABLED) {
      douyinStatus.value = null
      return null
    }
    const seq = ++douyinRefreshSeq
    try {
      const status = await GetDouyinCLIStatus()
      if (seq !== douyinRefreshSeq) return douyinStatus.value
      douyinStatus.value = status
    } catch (e) {
      console.error('Failed to refresh Douyin CLI status:', e)
    }
    return douyinStatus.value
  }

  async function refreshYuanbao() {
    if (!WECHAT_YUANBAO_LINK_ENABLED) {
      yuanbaoStatus.value = null
      return null
    }
    const seq = ++yuanbaoRefreshSeq
    try {
      const status = await GetYuanbaoAccountStatus()
      if (seq !== yuanbaoRefreshSeq) return yuanbaoStatus.value
      yuanbaoStatus.value = status
    } catch (e) {
      console.error('Failed to refresh Yuanbao account status:', e)
    }
    return yuanbaoStatus.value
  }

  async function refreshAll() {
    await Promise.all([refreshBilibili(), refreshDouyin(), refreshYuanbao()])
    initialized.value = true
  }

  function setBilibiliUser(info: BilibiliUserInfo | null) {
    bilibiliRefreshSeq++
    bilibiliUser.value = info && info.isLogin ? info : null
    hasBilibiliSessData.value = Boolean(info?.isLogin)
  }

  function clearBilibili() {
    bilibiliRefreshSeq++
    bilibiliUser.value = null
    hasBilibiliSessData.value = false
  }

  function setDouyinStatus(status: DouyinCLIStatus | null) {
    douyinRefreshSeq++
    douyinStatus.value = status
  }

  function clearDouyinAuth() {
    douyinRefreshSeq++
    if (douyinStatus.value) {
      douyinStatus.value = {
        ...douyinStatus.value,
        loggedIn: false,
        commentsReady: false,
        credentialStatus: '',
        expiresAt: '',
        openId: '',
        nickname: '',
        avatar: '',
        uniqueId: '',
        missingScopes: [],
      }
    }
  }

  function setYuanbaoStatus(status: YuanbaoAccountStatus | null) {
    yuanbaoRefreshSeq++
    yuanbaoStatus.value = status
    if (status?.loggedIn) {
      yuanbaoLoginRevision.value++
    }
  }

  function clearYuanbao() {
    yuanbaoRefreshSeq++
    if (yuanbaoStatus.value) {
      yuanbaoStatus.value = {
        ...yuanbaoStatus.value,
        loggedIn: false,
        hasCookie: false,
        maskedUserId: '',
      }
    }
  }

  return {
    bilibiliUser,
    hasBilibiliSessData,
    douyinStatus,
    yuanbaoStatus,
    yuanbaoLoginRevision,
    initialized,
    bilibiliLoggedIn,
    douyinReady,
    yuanbaoLoggedIn,
    connectedCount,
    refreshBilibili,
    refreshDouyin,
    refreshYuanbao,
    refreshAll,
    setBilibiliUser,
    clearBilibili,
    setDouyinStatus,
    clearDouyinAuth,
    setYuanbaoStatus,
    clearYuanbao,
  }
})
