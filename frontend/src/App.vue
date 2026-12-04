<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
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
  CloudDownloadOutline,
  LinkOutline,
  MoonOutline,
  RadioOutline,
  SettingsOutline,
  SunnyOutline,
} from '@vicons/ionicons5'
import { useAppStore } from '@/stores/app'
import { useAccountsStore } from '@/stores/accounts'
import { darkThemeOverrides, lightThemeOverrides } from '@/theme/naive'
import AccountHubModal from '@/components/AccountHubModal.vue'
import CloseConfirmDialog from '@/components/CloseConfirmDialog.vue'
import { EventsOff, EventsOn } from '../wailsjs/runtime/runtime'

const router = useRouter()
const route = useRoute()
const store = useAppStore()
const accounts = useAccountsStore()

const showAccountHub = ref(false)
const showCloseDialog = ref(false)

const activeKey = computed(() => (route.name as string) || 'Home')
const currentTheme = computed(() => (store.theme === 'light' ? lightTheme : darkTheme))
const currentThemeOverrides = computed(() =>
  store.theme === 'light' ? lightThemeOverrides : darkThemeOverrides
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
  if (accounts.bilibiliLoggedIn && accounts.douyinReady) return 'B站 · 抖音'
  if (accounts.bilibiliLoggedIn) return accounts.bilibiliUser?.username || 'B站已连'
  if (accounts.douyinReady) return accounts.douyinStatus?.nickname || '抖音已连'
  return '平台账号'
})

function navigateTo(name: string) {
  if (activeKey.value !== name) {
    void router.push({ name })
  }
}

function handleGlobalKeydown(e: KeyboardEvent) {
  if (!(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey) return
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

async function toggleTheme(event?: MouseEvent) {
  const isDark = store.theme === 'dark'
  const newTheme = isDark ? 'light' : 'dark'

  if (!(document as any).startViewTransition) {
    await store.setAppTheme(newTheme)
    return
  }

  const x = event ? event.clientX : window.innerWidth - 28
  const y = event ? event.clientY : 28

  const transition = (document as any).startViewTransition(async () => {
    await store.setAppTheme(newTheme)
  })

  transition.ready.then(() => {
    const endRadius = Math.hypot(
      Math.max(x, window.innerWidth - x),
      Math.max(y, window.innerHeight - y)
    )

    document.documentElement.animate(
      {
        clipPath: [
          `circle(0px at ${x}px ${y}px)`,
          `circle(${endRadius}px at ${x}px ${y}px)`,
        ],
      },
      {
        duration: 420,
        easing: 'cubic-bezier(0.22, 1, 0.36, 1)',
        pseudoElement: '::view-transition-new(root)',
      }
    )
  })
}

onMounted(async () => {
  await store.initApp()
  void accounts.refreshAll()

  window.addEventListener('keydown', handleGlobalKeydown)

  EventsOn('navigate:settings', () => {
    void router.push({ name: 'Settings' })
  })

  EventsOn('app:beforeClose', () => {
    showCloseDialog.value = true
  })
})

onUnmounted(() => {
  window.removeEventListener('keydown', handleGlobalKeydown)
  EventsOff('navigate:settings')
  EventsOff('app:beforeClose')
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
          <!-- Scheme A: Precision Native Top Segmented Header -->
          <header class="top-header h-14 flex-shrink-0 px-5 flex items-center justify-between gap-4 bg-chrome border-b border-border select-none">
            <!-- Left: Brand Identity -->
            <button
              type="button"
              class="brand-trigger flex items-center gap-2.5 bg-transparent border-0 p-0 cursor-pointer text-text-primary no-drag"
              @click="navigateTo('Home')"
            >
              <span class="brand-mark w-7 h-7 rounded-[8px] flex items-center justify-center text-xs font-extrabold tracking-tight bg-brand text-brand-fg">
                ED
              </span>
              <span class="text-[15px] font-semibold tracking-tight hidden sm:inline">
                EasyDownload
              </span>
            </button>

            <!-- Center: Segmented 4-Route Switcher -->
            <nav
              class="nav-segmented flex items-center gap-0.5 p-[3px] rounded-[11px] bg-inset border border-border no-drag"
              aria-label="主导航"
            >
              <button
                v-for="item in navItems"
                :key="item.key"
                type="button"
                class="nav-seg-btn flex items-center gap-1.5 px-3.5 py-1.5 rounded-[8px] text-[13px] font-medium border-0 cursor-pointer transition-all duration-150"
                :class="activeKey === item.key ? 'is-active' : 'is-idle'"
                @click="navigateTo(item.key)"
              >
                <component :is="item.icon" class="w-4 h-4 flex-shrink-0" />
                <span>{{ item.label }}</span>
                <span
                  v-if="item.badge && item.badge > 0"
                  class="ml-0.5 min-w-[18px] h-[18px] px-1.5 rounded-full text-[11px] font-semibold inline-flex items-center justify-center tabular-nums bg-[var(--accent-soft)] text-accent"
                >
                  {{ item.badge }}
                </span>
              </button>
            </nav>

            <!-- Right: Context Capsules (Proxy only when active + Account Hub + Theme) -->
            <div class="flex items-center gap-2 no-drag">
              <NTooltip v-if="store.proxyRunning">
                <template #trigger>
                  <button
                    type="button"
                    class="proxy-active-pill flex items-center gap-2 px-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-colors"
                    @click="navigateTo('Wechat')"
                  >
                    <span class="ed-pulse-dot" />
                    <span class="hidden md:inline">代理运行中</span>
                  </button>
                </template>
                视频号本地代理正在监听中，点击前往视频号页管理或停止
              </NTooltip>

              <NTooltip>
                <template #trigger>
                  <button
                    type="button"
                    class="account-capsule flex items-center gap-2 pl-1.5 pr-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-colors"
                    @click="showAccountHub = true"
                  >
                    <span class="flex items-center">
                      <span
                        class="mini-badge"
                        :class="accounts.bilibiliLoggedIn ? 'is-bili' : 'is-off'"
                      >
                        B
                      </span>
                      <span
                        class="mini-badge -ml-1.5"
                        :class="accounts.douyinReady ? 'is-douyin' : 'is-off'"
                      >
                        抖
                      </span>
                    </span>
                    <span class="max-w-[92px] truncate hidden sm:inline">{{ accountSummaryLabel }}</span>
                  </button>
                </template>
                管理 B站账号 与 抖音 CLI 授权状态
              </NTooltip>

              <NTooltip>
                <template #trigger>
                  <button
                    type="button"
                    class="theme-icon-btn w-8 h-8 rounded-[9px] flex items-center justify-center cursor-pointer transition-colors"
                    :aria-label="store.theme === 'dark' ? '切换浅色模式' : '切换深色模式'"
                    @click="toggleTheme"
                  >
                    <SunnyOutline v-if="store.theme === 'dark'" class="w-4 h-4" />
                    <MoonOutline v-else class="w-4 h-4" />
                  </button>
                </template>
                {{ store.theme === 'dark' ? '切换浅色主题' : '切换深色主题' }}
              </NTooltip>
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

.account-capsule {
  background: var(--bg-surface-2);
  border: 1px solid var(--border-subtle);
  color: var(--text-primary);
}

.account-capsule:hover {
  border-color: var(--border-strong);
  background: var(--bg-surface-hover);
}

.mini-badge {
  width: 20px;
  height: 20px;
  border-radius: 999px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 10px;
  font-weight: 700;
  color: #ffffff;
  border: 1.5px solid var(--bg-chrome);
}

.mini-badge.is-bili {
  background: var(--plat-bilibili);
}

.mini-badge.is-douyin {
  background: var(--plat-douyin);
  color: #061817;
}

.mini-badge.is-off {
  background: var(--text-tertiary);
  opacity: 0.7;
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
</style>
