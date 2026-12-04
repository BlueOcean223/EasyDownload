/** @type {import('tailwindcss').Config} */
export default {
  content: [
    "./index.html",
    "./src/**/*.{vue,js,ts,jsx,tsx}",
  ],
  theme: {
    extend: {
      colors: {
        'canvas': 'rgb(var(--bg-canvas-rgb) / <alpha-value>)',
        'chrome': 'rgb(var(--bg-chrome-rgb) / <alpha-value>)',
        'surface': 'var(--bg-surface)',
        'surface-hover': 'var(--bg-surface-hover)',
        'surface-2': 'var(--bg-surface-2)',
        'inset': 'var(--bg-inset)',
        // Legacy semantic aliases mapped to the new Scheme A system
        'primary': 'rgb(var(--bg-canvas-rgb) / <alpha-value>)',
        'secondary': 'var(--bg-surface)',
        'tertiary': 'var(--bg-surface-2)',
        'accent': {
          DEFAULT: 'var(--accent)',
          hover: 'var(--accent-hover)',
          soft: 'var(--accent-soft)',
        },
        'brand': {
          DEFAULT: 'var(--brand)',
          fg: 'var(--brand-fg)',
        },
        'text': {
          primary: 'var(--text-primary)',
          secondary: 'var(--text-secondary)',
          tertiary: 'var(--text-tertiary)',
        },
        'border': {
          DEFAULT: 'var(--border-subtle)',
          default: 'var(--border-default)',
          strong: 'var(--border-strong)',
        },
        'success': 'var(--success)',
        'warning': 'var(--warning)',
        'danger': 'var(--danger)',
      },
      fontFamily: {
        sans: [
          '-apple-system',
          'BlinkMacSystemFont',
          '"SF Pro Text"',
          '"PingFang SC"',
          '"Hiragino Sans GB"',
          '"Microsoft YaHei"',
          '"Segoe UI"',
          'sans-serif',
        ],
        mono: [
          'ui-monospace',
          'SFMono-Regular',
          'Menlo',
          'Monaco',
          'Consolas',
          'monospace',
        ],
      },
      borderRadius: {
        'xl': '14px',
        '2xl': '18px',
      },
    },
  },
  plugins: [],
  corePlugins: {
    preflight: false,
  }
}
