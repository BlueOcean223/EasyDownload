<script setup lang="ts">
import { ref, computed, watch, onUnmounted } from 'vue'
import { useAppStore } from '@/stores/app'
import { PlayCircleOutline } from '@vicons/ionicons5'
import { LogFrontend } from '../../wailsjs/go/main/App'

const props = defineProps<{
  src: string
  alt?: string
  class?: string
}>()

const MAX_CACHE_ENTRIES = 500

const store = useAppStore()
const hasError = ref(false)
const isLoading = ref(true)
const isVisible = ref(false)
let loadRAF: number | null = null

// Bounded global cache for successfully loaded proxied image URLs only.
// Transient errors are not permanently cached so retries / late token init recover cleanly.
const globalImageCache = (() => {
  const key = '__proxied_image_cache__'
  if (!(window as unknown as Record<string, unknown>)[key]) {
    ;(window as unknown as Record<string, unknown>)[key] = new Set<string>()
  }
  return (window as unknown as Record<string, unknown>)[key] as Set<string>
})()

function rememberLoaded(url: string) {
  if (!url) return
  if (globalImageCache.has(url)) return
  if (globalImageCache.size >= MAX_CACHE_ENTRIES) {
    const oldest = globalImageCache.values().next().value
    if (oldest !== undefined) {
      globalImageCache.delete(oldest)
    }
  }
  globalImageCache.add(url)
}

function cancelPendingReveal() {
  if (loadRAF !== null) {
    cancelAnimationFrame(loadRAF)
    loadRAF = null
  }
}

// Wait until runtime appInfo is available so requests always include the
// internal API port and per-process auth token instead of failing with 401.
const apiPort = computed(() => store.appInfo?.apiPort || 18899)
const apiToken = computed(() => store.appInfo?.apiToken || '')

const proxiedSrc = computed(() => {
  if (!props.src || !store.appInfo) return ''
  const tokenParam = apiToken.value ? `&token=${encodeURIComponent(apiToken.value)}` : ''
  return `http://127.0.0.1:${apiPort.value}/api/proxy-image?url=${encodeURIComponent(props.src)}${tokenParam}`
})

function syncStateForSrc(url: string) {
  cancelPendingReveal()
  if (!url) {
    isLoading.value = true
    hasError.value = false
    isVisible.value = false
    return
  }

  if (globalImageCache.has(url)) {
    isLoading.value = false
    hasError.value = false
    isVisible.value = true
  } else {
    isLoading.value = true
    hasError.value = false
    isVisible.value = false
  }
}

watch(
  proxiedSrc,
  (url) => {
    syncStateForSrc(url)
  },
  { immediate: true }
)

function handleError() {
  cancelPendingReveal()
  hasError.value = true
  isLoading.value = false
  isVisible.value = false
  if (proxiedSrc.value) {
    globalImageCache.delete(proxiedSrc.value)
  }
  Promise.resolve(LogFrontend(`[ProxiedImage] ERROR: ${props.src.substring(0, 60)}...`)).catch(() => {})
}

function handleLoad() {
  const loadedUrl = proxiedSrc.value
  isLoading.value = false
  hasError.value = false
  if (loadedUrl) {
    rememberLoaded(loadedUrl)
  }
  cancelPendingReveal()
  loadRAF = requestAnimationFrame(() => {
    loadRAF = null
    if (proxiedSrc.value === loadedUrl) {
      isVisible.value = true
    }
  })
}

onUnmounted(() => {
  cancelPendingReveal()
})
</script>

<template>
  <div class="proxied-image-container" :class="props.class">
    <div
      class="placeholder w-full h-full flex items-center justify-center bg-inset transition-opacity duration-150"
      :class="{ 'opacity-0 pointer-events-none': isVisible }"
    >
      <slot name="placeholder">
        <PlayCircleOutline class="w-10 h-10 text-text-tertiary opacity-50" />
      </slot>
    </div>

    <img
      v-if="proxiedSrc"
      :src="proxiedSrc"
      :alt="alt || ''"
      class="absolute inset-0 w-full h-full object-cover transition-opacity duration-150"
      :class="isVisible ? 'opacity-100' : 'opacity-0'"
      @error="handleError"
      @load="handleLoad"
      decoding="async"
    />
  </div>
</template>

<style scoped>
.proxied-image-container {
  position: relative;
  overflow: hidden;
}
</style>
