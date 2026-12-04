import { createRouter, createWebHashHistory, RouteRecordRaw } from 'vue-router'

const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: 'Home',
    component: () => import('@/views/Home.vue'),
    meta: { title: '链接下载' },
  },
  {
    path: '/wechat',
    name: 'Wechat',
    component: () => import('@/views/WechatChannels.vue'),
    meta: { title: '视频号' },
  },
  {
    path: '/downloads',
    name: 'Downloads',
    component: () => import('@/views/Downloads.vue'),
    meta: { title: '下载队列' },
  },
  {
    path: '/settings',
    name: 'Settings',
    component: () => import('@/views/Settings.vue'),
    meta: { title: '设置' },
  },
  // Legacy route redirects for backward compatibility
  {
    path: '/sniffer',
    redirect: '/wechat',
  },
  {
    path: '/bilibili',
    redirect: '/',
  },
  {
    path: '/douyin',
    redirect: '/',
  },
  {
    path: '/xiaohongshu',
    redirect: '/',
  },
]

const router = createRouter({
  history: createWebHashHistory(),
  routes,
})

export default router
