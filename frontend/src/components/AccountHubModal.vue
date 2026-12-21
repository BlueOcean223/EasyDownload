<script setup lang="ts">
import { ref, watch } from 'vue'
import { NButton, NModal, NTag, useMessage } from 'naive-ui'
import {
  CheckmarkCircleOutline,
  LogInOutline,
  LogoTiktok,
  PersonCircleOutline,
  SparklesOutline,
} from '@vicons/ionicons5'
import { useAccountsStore } from '@/stores/accounts'
import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import type { BilibiliUserInfo, DouyinCLIStatus, YuanbaoAccountStatus } from '@/types'
import BilibiliIcon from '@/components/BilibiliIcon.vue'
import BilibiliLogin from '@/components/BilibiliLogin.vue'
import DouyinLogin from '@/components/DouyinLogin.vue'
import YuanbaoLogin from '@/components/YuanbaoLogin.vue'
import ProxiedImage from '@/components/ProxiedImage.vue'

const props = defineProps<{
  show: boolean
}>()

const emit = defineEmits<{
  (e: 'update:show', value: boolean): void
  (e: 'bilibili-login', info: BilibiliUserInfo): void
  (e: 'douyin-login', status: DouyinCLIStatus): void
  (e: 'yuanbao-login', status: YuanbaoAccountStatus): void
}>()

const accounts = useAccountsStore()
const message = useMessage()

const showBilibiliModal = ref(false)
const showDouyinModal = ref(false)
const showYuanbaoModal = ref(false)

watch(
  () => props.show,
  (visible) => {
    if (visible) {
      void accounts.refreshAll()
    } else {
      showBilibiliModal.value = false
      showDouyinModal.value = false
      showYuanbaoModal.value = false
    }
  }
)

function handleBilibiliLogin(info: BilibiliUserInfo) {
  accounts.setBilibiliUser(info)
  showBilibiliModal.value = false
  emit('bilibili-login', info)
}

function handleBilibiliLogout() {
  accounts.clearBilibili()
  message.info('已退出 B站账号')
}

function handleDouyinLogin(status: DouyinCLIStatus) {
  accounts.setDouyinStatus(status)
  showDouyinModal.value = false
  emit('douyin-login', status)
}

function handleDouyinLogout() {
  accounts.clearDouyinAuth()
}

function handleYuanbaoLogin(status: YuanbaoAccountStatus) {
  accounts.setYuanbaoStatus(status)
  showYuanbaoModal.value = false
  emit('yuanbao-login', status)
}

function handleYuanbaoLogout() {
  accounts.clearYuanbao()
}
</script>

<template>
  <NModal
    :show="show"
    preset="card"
    style="width: 480px"
    title="平台账号中心"
    :mask-closable="true"
    @update:show="emit('update:show', $event)"
  >
    <div class="space-y-3">
      <p class="text-xs text-text-secondary">
        {{
          DOUYIN_CLI_COMMENTS_ENABLED
            ? '按需授权平台账号，凭据均交由系统凭据库或官方 CLI 安全托管。'
            : '按需授权平台账号，凭据交由系统凭据库安全托管。'
        }}
      </p>

      <!-- Bilibili Account Card -->
      <div class="ed-inset p-4 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-3">
          <div class="flex items-center gap-3 min-w-0">
            <div class="w-10 h-10 rounded-full overflow-hidden flex-shrink-0 flex items-center justify-center bg-[var(--plat-bilibili-soft)] text-[var(--plat-bilibili)]">
              <ProxiedImage
                v-if="accounts.bilibiliUser?.face"
                :src="accounts.bilibiliUser.face"
                alt="Bilibili avatar"
                class="w-full h-full"
              >
                <template #placeholder>
                  <BilibiliIcon class="w-5 h-5" />
                </template>
              </ProxiedImage>
              <BilibiliIcon v-else class="w-5 h-5" />
            </div>

            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <span class="text-sm font-semibold truncate">
                  {{ accounts.bilibiliLoggedIn ? accounts.bilibiliUser?.username : '哔哩哔哩' }}
                </span>
                <NTag v-if="accounts.bilibiliUser?.isVip" type="warning" size="tiny">大会员</NTag>
                <NTag v-else-if="accounts.bilibiliLoggedIn" type="success" size="tiny">已登录</NTag>
                <NTag v-else size="tiny">未登录</NTag>
              </div>
              <p class="text-xs text-text-secondary mt-0.5 truncate">
                {{
                  accounts.bilibiliLoggedIn
                    ? `UID ${accounts.bilibiliUser?.uid} · ${accounts.bilibiliUser?.isVip ? '已解锁全部高清与大会员流' : '已解锁 1080P 画质'}`
                    : '扫码登录以解锁 1080P / 4K 高清与大会员剧集'
                }}
              </p>
            </div>
          </div>

          <NButton
            size="small"
            :type="accounts.bilibiliLoggedIn ? 'default' : 'primary'"
            @click="showBilibiliModal = true"
          >
            <template v-if="!accounts.bilibiliLoggedIn" #icon>
              <LogInOutline class="w-4 h-4" />
            </template>
            {{ accounts.bilibiliLoggedIn ? '管理' : '扫码登录' }}
          </NButton>
        </div>
      </div>

      <!-- Tencent Yuanbao Account Card (Zero-cert WeChat Channels Share Link) -->
      <div v-if="WECHAT_YUANBAO_LINK_ENABLED" class="ed-inset p-4 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-3">
          <div class="flex items-center gap-3 min-w-0">
            <div class="w-10 h-10 rounded-full overflow-hidden flex-shrink-0 flex items-center justify-center bg-[var(--plat-wechat-soft)] text-[var(--plat-wechat)]">
              <SparklesOutline class="w-5 h-5" />
            </div>

            <div class="min-w-0">
              <div class="flex items-center gap-2 flex-wrap">
                <span class="text-sm font-semibold truncate">
                  腾讯元宝（视频号免证书直下）
                </span>
                <NTag v-if="accounts.yuanbaoLoggedIn" type="success" size="tiny">
                  <template #icon>
                    <CheckmarkCircleOutline class="w-3 h-3" />
                  </template>
                  已登录
                </NTag>
                <NTag v-else size="tiny">未登录</NTag>
              </div>
              <p class="text-xs text-text-secondary mt-0.5 truncate">
                {{
                  accounts.yuanbaoLoggedIn
                    ? `${accounts.yuanbaoStatus?.maskedUserId ? `账号 ${accounts.yuanbaoStatus.maskedUserId} · ` : ''}凭据已存于系统凭据库，首页粘贴视频号短链即可免证书直下`
                    : '登录个人腾讯元宝账号，免装 CA 证书直下视频号明文 MP4 / 图集 / BGM'
                }}
              </p>
            </div>
          </div>

          <NButton
            size="small"
            :type="accounts.yuanbaoLoggedIn ? 'default' : 'primary'"
            @click="showYuanbaoModal = true"
          >
            <template v-if="!accounts.yuanbaoLoggedIn" #icon>
              <LogInOutline class="w-4 h-4" />
            </template>
            {{ accounts.yuanbaoLoggedIn ? '管理' : '登录' }}
          </NButton>
        </div>
      </div>

      <!-- Douyin CLI Account Card -->
      <!-- 临时短路（有待观察）：抖音官方 douyin-open-cli（v1.0.12）暂时移除了评论与用户资料等命令，暂不在前端显示此卡片 -->
      <div v-if="DOUYIN_CLI_COMMENTS_ENABLED" class="ed-inset p-4 flex flex-col gap-3">
        <div class="flex items-center justify-between gap-3">
          <div class="flex items-center gap-3 min-w-0">
            <div class="w-10 h-10 rounded-full overflow-hidden flex-shrink-0 flex items-center justify-center bg-[var(--plat-douyin-soft)] text-[var(--plat-douyin)]">
              <ProxiedImage
                v-if="accounts.douyinStatus?.avatar"
                :src="accounts.douyinStatus.avatar"
                alt="Douyin avatar"
                class="w-full h-full"
              >
                <template #placeholder>
                  <PersonCircleOutline class="w-5 h-5" />
                </template>
              </ProxiedImage>
              <LogoTiktok v-else class="w-5 h-5" />
            </div>

            <div class="min-w-0">
              <div class="flex items-center gap-2">
                <span class="text-sm font-semibold truncate">
                  {{ accounts.douyinReady ? (accounts.douyinStatus?.nickname || '抖音个人账号') : '抖音（CLI 授权）' }}
                </span>
                <NTag v-if="accounts.douyinReady" type="success" size="tiny">
                  <template #icon>
                    <CheckmarkCircleOutline class="w-3 h-3" />
                  </template>
                  评论图就绪
                </NTag>
                <NTag v-else-if="accounts.douyinStatus && !accounts.douyinStatus.cliAvailable" type="warning" size="tiny">
                  未安装 CLI
                </NTag>
                <NTag v-else size="tiny">未授权</NTag>
              </div>
              <p class="text-xs text-text-secondary mt-0.5 truncate">
                {{
                  accounts.douyinReady
                    ? `${accounts.douyinStatus?.uniqueId ? `抖音号 ${accounts.douyinStatus.uniqueId} · ` : ''}直接复用 douyin-open-cli 登录态`
                    : '仅抓取评论区与楼中楼无水印原图时需要，直接复用官方 CLI 授权'
                }}
              </p>
            </div>
          </div>

          <NButton
            size="small"
            :type="accounts.douyinReady ? 'default' : 'primary'"
            @click="showDouyinModal = true"
          >
            <template v-if="!accounts.douyinReady" #icon>
              <LogInOutline class="w-4 h-4" />
            </template>
            {{
              accounts.douyinReady
                ? '管理'
                : accounts.douyinStatus && !accounts.douyinStatus.cliAvailable
                  ? '安装 CLI'
                  : '扫码授权'
            }}
          </NButton>
        </div>
      </div>

      <!-- Xiaohongshu / Douyin note -->
      <div class="flex items-center justify-between px-1 pt-1 text-xs text-text-tertiary">
        <span>
          {{
            DOUYIN_CLI_COMMENTS_ENABLED
              ? '小红书解析默认免登录直连，无需额外配置账号。'
              : '抖音视频/图集与小红书解析默认免登录直连，无需额外配置账号。'
          }}
        </span>
      </div>
    </div>

    <BilibiliLogin
      v-model:show="showBilibiliModal"
      @login="handleBilibiliLogin"
      @logout="handleBilibiliLogout"
    />

    <YuanbaoLogin
      v-if="WECHAT_YUANBAO_LINK_ENABLED"
      v-model:show="showYuanbaoModal"
      @login="handleYuanbaoLogin"
      @logout="handleYuanbaoLogout"
    />

    <!-- 临时短路（有待观察）：douyin-open-cli 暂时移除了评论与用户资料命令，保留组件暂不挂载 -->
    <DouyinLogin
      v-if="DOUYIN_CLI_COMMENTS_ENABLED"
      v-model:show="showDouyinModal"
      @login="handleDouyinLogin"
      @logout="handleDouyinLogout"
    />
  </NModal>
</template>
