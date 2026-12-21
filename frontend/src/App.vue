<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  NConfigProvider,
  NDialogProvider,
  NMessageProvider,
  NSpin,
  NTooltip,
  darkTheme,
  dateZhCN,
  lightTheme,
  zhCN,
} from 'naive-ui'
import {
  ArrowUpCircleOutline,
  CloseOutline,
  CloudDownloadOutline,
  LinkOutline,
  MoonOutline,
  RadioOutline,
  RemoveOutline,
  SettingsOutline,
  SquareOutline,
  SunnyOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import { useAccountsStore } from '@/stores/accounts'
import { useUpdaterStore } from '@/stores/updater'
import { DOUYIN_CLI_COMMENTS_ENABLED, WECHAT_YUANBAO_LINK_ENABLED } from '@/utils/features'
import { darkThemeOverrides, lightThemeOverrides } from '@/theme/naive'
import AccountHubModal from '@/components/AccountHubModal.vue'
import CloseConfirmDialog from '@/components/CloseConfirmDialog.vue'
import UpdateModal from '@/components/UpdateModal.vue'
import {
  Environment,
  EventsOn,
  Quit,
  WindowMinimise,
  WindowSetBackgroundColour,
  WindowToggleMaximise,
} from '../wailsjs/runtime/runtime'

const router = useRouter()
const route = useRoute()
const store = useAppStore()
const accounts = useAccountsStore()
const updater = useUpdaterStore()

const showAccountHub = ref(false)
const showCloseDialog = ref(false)
const osPlatform = ref('')
const displayTheme = ref<'dark' | 'light'>(store.theme)
let themeTransitioning = false
let themeFallbackTimer: number | null = null
let startupUpdateTimer: number | null = null
let unmounted = false
const appEventUnsubscribers: Array<() => void> = []

const isMac = computed(() => osPlatform.value === 'darwin')
const isWindows = computed(() => osPlatform.value === 'windows')

const activeKey = computed(() => (route.name as string) || 'Home')
const currentTheme = computed(() => (displayTheme.value === 'light' ? lightTheme : darkTheme))
const currentThemeOverrides = computed(() =>
  displayTheme.value === 'light' ? lightThemeOverrides : darkThemeOverrides
)

const navItems = computed(() => [
  { key: 'Home', label: '链接下载', icon: LinkOutline, shortcut: '1' },
  { key: 'Wechat', label: '视频号', icon: RadioOutline, shortcut: '2' },
  {
    key: 'Downloads',
    label: '下载队列',
    icon: CloudDownloadOutline,
    badge: store.pendingDownloads.length,
    shortcut: '3',
  },
  { key: 'Settings', label: '设置', icon: SettingsOutline, shortcut: '4' },
])

const accountSummaryLabel = computed(() => {
  const active: string[] = []
  if (accounts.bilibiliLoggedIn) active.push('B站')
  if (WECHAT_YUANBAO_LINK_ENABLED && accounts.yuanbaoLoggedIn) active.push('元宝')
  if (DOUYIN_CLI_COMMENTS_ENABLED && accounts.douyinReady) active.push('抖音')
  if (active.length > 1) return active.join(' · ')
  if (accounts.bilibiliLoggedIn) return accounts.bilibiliUser?.username || 'B站已连'
  if (WECHAT_YUANBAO_LINK_ENABLED && accounts.yuanbaoLoggedIn) {
    return accounts.yuanbaoStatus?.maskedUserId
      ? `元宝 ${accounts.yuanbaoStatus.maskedUserId}`
      : '元宝已连'
  }
  if (DOUYIN_CLI_COMMENTS_ENABLED && accounts.douyinReady) return accounts.douyinStatus?.nickname || '抖音已连'
  return '平台账号'
})

const updatePillLabel = computed(() => {
  const status = updater.state.status
  if (status === 'downloading') {
    const pct = Math.round(updater.state.progress?.percent ?? 0)
    return `更新 ${pct}%`
  }
  if (status === 'verifying') return '校验更新'
  if (status === 'ready') return updater.state.update?.canAutoInstall ? '重启更新' : '打开更新'
  if (status === 'applying') return '重启中'
  const ver = updater.state.update?.version
  return ver ? `v${ver}` : '新版本'
})

function syncNativeBackground(theme: 'dark' | 'light') {
  try {
    if (theme === 'light') {
      WindowSetBackgroundColour(247, 248, 250, 255)
    } else {
      WindowSetBackgroundColour(10, 11, 14, 255)
    }
  } catch {
    // Ignore outside Wails desktop runtime (e.g. unit tests / plain Vite preview)
  }
}

watch(
  () => store.theme,
  (theme) => {
    if (!themeTransitioning) {
      displayTheme.value = theme
      syncNativeBackground(theme)
    }
  },
  { immediate: true }
)

function navigateTo(name: string) {
  if (activeKey.value !== name) {
    void router.push({ name })
  }
}

function handleTitlebarDoubleClick(e: MouseEvent) {
  // Only toggle maximize when double-clicking empty draggable titlebar space
  const target = e.target as HTMLElement | null
  if (target?.closest('.no-drag')) return
  try {
    WindowToggleMaximise()
  } catch {
    // Ignore outside Wails runtime
  }
}

function minimizeWindow() {
  try {
    WindowMinimise()
  } catch {
    // Ignore outside Wails runtime
  }
}

function toggleMaximizeWindow() {
  try {
    WindowToggleMaximise()
  } catch {
    // Ignore outside Wails runtime
  }
}

function closeWindow() {
  try {
    Quit()
  } catch {
    // Ignore outside Wails runtime
  }
}

function isEditableTarget(target: EventTarget | null): boolean {
  const el = target as HTMLElement | null
  if (!el) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true
  return Boolean(el.isContentEditable)
}

function handleGlobalKeydown(e: KeyboardEvent) {
  if (e.isComposing || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return
  if (showAccountHub.value || showCloseDialog.value || updater.showModal) return
  if (isEditableTarget(e.target)) return
  if (typeof document !== 'undefined' && document.querySelector('[role="dialog"], .n-modal-mask')) return

  if (e.key === '1') {
    e.preventDefault()
    navigateTo('Home')
  } else if (e.key === '2') {
    e.preventDefault()
    navigateTo('Wechat')
  } else if (e.key === '3') {
    e.preventDefault()
    navigateTo('Downloads')
  } else if (e.key === '4') {
    e.preventDefault()
    navigateTo('Settings')
  }
}

async function toggleTheme() {
  if (themeTransitioning) return
  const prevTheme = displayTheme.value
  const newTheme: 'dark' | 'light' = prevTheme === 'dark' ? 'light' : 'dark'

  let persistSettled = false
  const persistTheme = () => {
    void store
      .setAppTheme(newTheme)
      .catch((err) => {
        console.error('Failed to persist theme:', err)
        if (!unmounted) {
          displayTheme.value = prevTheme
          document.documentElement.setAttribute('data-theme', prevTheme)
          syncNativeBackground(prevTheme)
        }
      })
      .finally(() => {
        persistSettled = true
      })
  }

  const prefersReducedMotion =
    typeof window !== 'undefined' &&
    window.matchMedia?.('(prefers-reduced-motion: reduce)').matches

  if (prefersReducedMotion) {
    displayTheme.value = newTheme
    document.documentElement.setAttribute('data-theme', newTheme)
    syncNativeBackground(newTheme)
    persistTheme()
    return
  }

  const startViewTransition = (document as unknown as {
    startViewTransition?: (cb: () => void | Promise<void>) => {
      ready?: Promise<unknown>
      finished?: Promise<unknown>
    }
  }).startViewTransition

  // Fallback for webviews without View Transitions API: timed smooth color fade
  if (typeof startViewTransition !== 'function') {
    themeTransitioning = true
    document.documentElement.classList.add('theme-fallback-fade')
    displayTheme.value = newTheme
    document.documentElement.setAttribute('data-theme', newTheme)
    persistTheme()
    if (themeFallbackTimer !== null) {
      window.clearTimeout(themeFallbackTimer)
    }
    themeFallbackTimer = window.setTimeout(() => {
      themeFallbackTimer = null
      document.documentElement.classList.remove('theme-fallback-fade')
      if (!unmounted) {
        if (persistSettled) {
          displayTheme.value = store.theme
          document.documentElement.setAttribute('data-theme', store.theme)
        }
        syncNativeBackground(displayTheme.value)
      }
      themeTransitioning = false
    }, 340)
    return
  }

  themeTransitioning = true
  document.documentElement.classList.add('theme-switching')

  try {
    // IMPORTANT: Never await requestAnimationFrame inside startViewTransition —
    // WebKit pauses frame rendering while the update callback is pending, which
    // would stall/abort the transition. nextTick() flushes Vue + Naive UI DOM cleanly.
    const transition = startViewTransition.call(document, async () => {
      displayTheme.value = newTheme
      document.documentElement.setAttribute('data-theme', newTheme)
      await nextTick()
    })

    // Prevent unhandled rejection warnings when transitions are skipped/aborted.
    transition?.ready?.catch(() => {})

    // Persist asynchronously so Go IPC / disk write never stalls the animation.
    persistTheme()

    await transition?.finished
  } catch {
    // Fallback cleanly if View Transition throws or aborts mid-fade.
    displayTheme.value = newTheme
    document.documentElement.setAttribute('data-theme', newTheme)
    if (!persistSettled) {
      persistTheme()
    }
  } finally {
    document.documentElement.classList.remove('theme-switching')
    if (!unmounted) {
      if (persistSettled) {
        displayTheme.value = store.theme
        document.documentElement.setAttribute('data-theme', store.theme)
      }
      syncNativeBackground(displayTheme.value)
    }
    themeTransitioning = false
  }
}

onMounted(async () => {
  // Register listeners synchronously before awaits so unmount always cleans up cleanly.
  window.addEventListener('keydown', handleGlobalKeydown)
  try {
    appEventUnsubscribers.push(
      EventsOn('navigate:settings', () => {
        void router.push({ name: 'Settings' })
      }),
      EventsOn('app:beforeClose', () => {
        showCloseDialog.value = true
      })
    )
  } catch {
    // Ignore outside Wails runtime
  }

  try {
    const env = await Environment()
    if (!unmounted) {
      osPlatform.value = env.platform
    }
  } catch {
    if (!unmounted) {
      // Fallback for plain browser preview
      osPlatform.value = /Mac/i.test(navigator.platform) ? 'darwin' : ''
    }
  }

  await store.initApp()
  if (unmounted) return
  syncNativeBackground(store.theme)
  void accounts.refreshAll()
  await updater.init()
  if (unmounted) return
  if (store.autoCheckUpdate) {
    startupUpdateTimer = window.setTimeout(() => {
      startupUpdateTimer = null
      if (!unmounted && store.autoCheckUpdate) {
        void updater.checkForUpdates().catch(() => {
          // Silent background check failures stay non-intrusive on startup
        })
      }
    }, 3000)
  }
})

onUnmounted(() => {
  unmounted = true
  window.removeEventListener('keydown', handleGlobalKeydown)
  updater.dispose()
  if (startupUpdateTimer !== null) {
    window.clearTimeout(startupUpdateTimer)
    startupUpdateTimer = null
  }
  while (appEventUnsubscribers.length > 0) {
    const unsubscribe = appEventUnsubscribers.pop()
    try {
      unsubscribe?.()
    } catch {
      // Ignore teardown errors
    }
  }
  if (themeFallbackTimer !== null) {
    window.clearTimeout(themeFallbackTimer)
    themeFallbackTimer = null
  }
  document.documentElement.classList.remove('theme-switching', 'theme-fallback-fade')
  themeTransitioning = false
})
</script>

<template>
  <NConfigProvider
    :theme="currentTheme"
    :theme-overrides="currentThemeOverrides"
    :locale="zhCN"
    :date-locale="dateZhCN"
  >
    <NMessageProvider placement="top">
      <NDialogProvider>
        <div class="app-shell h-screen flex flex-col bg-canvas text-text-primary">
          <!-- Unified Native-Integrated Titlebar & Navigation (Single 52px Bar) -->
          <header
            class="top-header h-[52px] flex-shrink-0 grid grid-cols-[1fr_auto_1fr] items-center gap-3 pr-4 bg-canvas border-b border-border select-none"
            :class="isMac ? 'pl-[84px]' : 'pl-4'"
            @dblclick="handleTitlebarDoubleClick"
          >
            <!-- Left: Empty draggable spacer (traffic lights sit here on macOS) -->
            <div class="min-w-0" />

            <!-- Center: Mathematically Centered 4-Route Segmented Switcher -->
            <nav
              class="nav-segmented flex items-center gap-0.5 p-[3px] rounded-[11px] bg-inset border border-border no-drag"
              aria-label="主导航"
            >
              <button
                v-for="item in navItems"
                :key="item.key"
                type="button"
                class="nav-seg-btn flex items-center gap-1.5 px-3 py-1 rounded-[8px] text-[13px] font-medium border-0 cursor-pointer transition-all duration-150"
                :class="activeKey === item.key ? 'is-active' : 'is-idle'"
                @click="navigateTo(item.key)"
              >
                <component :is="item.icon" class="w-3.5 h-3.5 flex-shrink-0" />
                <span>{{ item.label }}</span>
                <span
                  v-if="item.badge && item.badge > 0"
                  class="ml-0.5 min-w-[17px] h-[17px] px-1 rounded-full text-[11px] font-semibold inline-flex items-center justify-center tabular-nums bg-[var(--accent-soft)] text-accent"
                >
                  {{ item.badge }}
                </span>
              </button>
            </nav>

            <!-- Right: Context Capsules + Theme + Custom Windows Controls -->
            <div class="justify-self-end flex items-center gap-2 min-w-0 no-drag">
              <NTooltip v-if="updater.showHeaderIndicator">
                <template #trigger>
                  <button
                    type="button"
                    class="update-available-pill flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-colors"
                    @click="updater.showModal = true"
                  >
                    <ArrowUpCircleOutline class="w-3.5 h-3.5 flex-shrink-0" />
                    <span class="hidden md:inline font-mono tabular-nums">{{ updatePillLabel }}</span>
                  </button>
                </template>
                发现新版本 v{{ updater.state.update?.version }}，点击查看更新详情
              </NTooltip>

              <NTooltip v-if="store.proxyRunning">
                <template #trigger>
                  <button
                    type="button"
                    class="proxy-active-pill flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-colors"
                    @click="navigateTo('Wechat')"
                  >
                    <span class="ed-pulse-dot" />
                    <span class="hidden lg:inline">代理中</span>
                  </button>
                </template>
                视频号本地代理正在监听中，点击前往视频号页管理或停止
              </NTooltip>

              <NTooltip>
                <template #trigger>
                  <button
                    type="button"
                    class="account-capsule flex items-center gap-2 px-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-colors"
                    @click="showAccountHub = true"
                  >
                    <span class="flex items-center gap-1">
                      <span
                        class="status-pip"
                        :class="accounts.bilibiliLoggedIn ? 'is-bili' : 'is-off'"
                        title="B站"
                      />
                      <span
                        v-if="WECHAT_YUANBAO_LINK_ENABLED"
                        class="status-pip"
                        :class="accounts.yuanbaoLoggedIn ? 'is-wechat' : 'is-off'"
                        title="腾讯元宝（视频号直下）"
                      />
                      <!-- 临时短路（有待观察）：抖音官方 douyin-open-cli 暂时移除了评论等命令，隐藏抖音状态点 -->
                      <span
                        v-if="DOUYIN_CLI_COMMENTS_ENABLED"
                        class="status-pip"
                        :class="accounts.douyinReady ? 'is-douyin' : 'is-off'"
                        title="抖音 CLI"
                      />
                    </span>
                    <span class="max-w-[96px] truncate hidden sm:inline">{{ accountSummaryLabel }}</span>
                  </button>
                </template>
                {{
                  WECHAT_YUANBAO_LINK_ENABLED
                    ? '管理 B站账号 与 腾讯元宝（视频号直下）登录状态'
                    : DOUYIN_CLI_COMMENTS_ENABLED
                      ? '管理 B站账号 与 抖音 CLI 授权状态'
                      : '管理 B站账号登录状态'
                }}
              </NTooltip>

              <NTooltip>
                <template #trigger>
                  <button
                    type="button"
                    class="theme-icon-btn w-7 h-7 rounded-[8px] flex items-center justify-center cursor-pointer transition-colors"
                    :aria-label="displayTheme === 'dark' ? '切换浅色模式' : '切换深色模式'"
                    @click="toggleTheme"
                  >
                    <SunnyOutline v-if="displayTheme === 'dark'" class="w-4 h-4" />
                    <MoonOutline v-else class="w-4 h-4" />
                  </button>
                </template>
                {{ displayTheme === 'dark' ? '切换浅色主题' : '切换深色主题' }}
              </NTooltip>

              <!-- Frameless Windows Caption Buttons -->
              <div
                v-if="isWindows"
                class="flex items-center gap-0.5 pl-2 ml-1 border-l border-border"
              >
                <button
                  type="button"
                  class="win-ctrl-btn"
                  aria-label="最小化"
                  @click="minimizeWindow"
                >
                  <RemoveOutline class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  class="win-ctrl-btn"
                  aria-label="最大化或还原"
                  @click="toggleMaximizeWindow"
                >
                  <SquareOutline class="w-3 h-3" />
                </button>
                <button
                  type="button"
                  class="win-ctrl-btn win-ctrl-close"
                  aria-label="关闭窗口"
                  @click="closeWindow"
                >
                  <CloseOutline class="w-4 h-4" />
                </button>
              </div>
            </div>
          </header>

          <!-- Main Viewport -->
          <main class="relative flex-1 min-h-0 overflow-hidden bg-canvas">
            <div
              v-if="store.loading"
              class="absolute inset-0 bg-canvas/80 backdrop-blur-sm flex items-center justify-center z-40"
            >
              <NSpin size="large" />
            </div>

            <router-view v-slot="{ Component }">
              <transition name="fade" mode="out-in">
                <keep-alive :include="['Home']">
                  <component :is="Component" />
                </keep-alive>
              </transition>
            </router-view>
          </main>

          <!-- Unified Account Hub Modal -->
          <AccountHubModal v-model:show="showAccountHub" />

          <!-- Close Confirmation Dialog -->
          <CloseConfirmDialog v-model:show="showCloseDialog" />

          <!-- Auto-Update Dialog -->
          <UpdateModal v-model:show="updater.showModal" />
        </div>
      </NDialogProvider>
    </NMessageProvider>
  </NConfigProvider>
</template>

<style scoped>
.top-header {
  --wails-draggable: drag;
}

.no-drag {
  --wails-draggable: no-drag;
}

.nav-seg-btn.is-idle {
  background: transparent;
  color: var(--text-secondary);
}

.nav-seg-btn.is-idle:hover {
  color: var(--text-primary);
}

.nav-seg-btn.is-active {
  background: var(--bg-surface);
  color: var(--text-primary);
  box-shadow: 0 1px 3px rgba(0, 0, 0, 0.16), 0 0 0 1px var(--border-subtle);
}

.proxy-active-pill {
  background: var(--success-soft);
  border: 1px solid rgba(34, 197, 94, 0.34);
  color: var(--success);
}

.proxy-active-pill:hover {
  filter: brightness(1.08);
}

.update-available-pill {
  background: var(--accent-soft);
  border: 1px solid rgba(56, 189, 248, 0.36);
  color: var(--accent);
}

.update-available-pill:hover {
  filter: brightness(1.08);
}

.account-capsule {
  background: var(--bg-surface);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
}

.account-capsule:hover {
  border-color: var(--border-strong);
  background: var(--bg-surface-hover);
}

.status-pip {
  width: 7px;
  height: 7px;
  border-radius: 999px;
  display: inline-block;
  flex-shrink: 0;
}

.status-pip.is-bili {
  background: var(--plat-bilibili);
  box-shadow: 0 0 6px var(--plat-bilibili-soft);
}

.status-pip.is-douyin {
  background: var(--plat-douyin);
  box-shadow: 0 0 6px var(--plat-douyin-soft);
}

.status-pip.is-wechat {
  background: var(--plat-wechat);
  box-shadow: 0 0 6px var(--plat-wechat-soft);
}

.status-pip.is-off {
  background: var(--text-tertiary);
  opacity: 0.45;
}

.theme-icon-btn {
  background: transparent;
  border: 1px solid transparent;
  color: var(--text-secondary);
}

.theme-icon-btn:hover {
  background: var(--bg-surface-2);
  border-color: var(--border-subtle);
  color: var(--text-primary);
}

.win-ctrl-btn {
  width: 30px;
  height: 28px;
  border-radius: 7px;
  border: none;
  background: transparent;
  color: var(--text-secondary);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  transition: background-color 0.14s ease, color 0.14s ease;
}

.win-ctrl-btn:hover {
  background: var(--bg-surface-2);
  color: var(--text-primary);
}

.win-ctrl-close:hover {
  background: var(--danger);
  color: #ffffff;
}
</style>
