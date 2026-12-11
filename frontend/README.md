# EasyDownload Frontend

Vue 3 + TypeScript + Vite frontend for the EasyDownload Wails v2 desktop application (Naive UI, Pinia, Vue Router, Tailwind CSS).

## Requirements

- Node.js 20+
- Clean installs use `npm ci` (keep `package-lock.json` committed)

## Scripts

```bash
npm ci                 # Install locked dependencies
npm run dev            # Start Vite dev server (usually launched via `wails dev`)
npm run test           # Run Vitest unit & binding-contract tests once
npm run test:watch     # Run Vitest in watch mode
npm run typecheck      # Run vue-tsc --noEmit
npm run build          # Build production assets into frontend/dist/
```

## Directory Structure

- `src/views/`: 4 top-level pages (`Home.vue`, `WechatChannels.vue`, `Downloads.vue`, `Settings.vue`).
- `src/components/`: Reusable UI components and `platform/` result workspaces (`BilibiliResult.vue`, `DouyinResult.vue`, `XiaohongshuResult.vue`).
- `src/stores/`: Pinia stores (`app.ts`, `accounts.ts`, `updater.ts`). `app.ts` and `updater.ts` are the Wails DTO normalization boundaries.
- `src/theme/`: Naive UI dark/light theme overrides (`naive.ts`).
- `src/utils/`: Link platform detector (`platformDetector.ts`), feature gates (`features.ts`), and error helpers (`errors.ts`).
- `src/composables/`, `src/router/`, `src/types/`: Virtual grid composable, routes, and domain types.
- `wailsjs/`: Wails-generated Go RPC bindings. **Do not hand-edit.** Regenerate from the repository root with `go run github.com/wailsapp/wails/v2/cmd/wails@v2.11.0 generate module -nocolour`.

## Binding Contract Guardrails

- Keep `settings-bindings.denylist.txt` and `src/settings-bindings.test.ts` aligned whenever exported Wails settings, detection, download, or updater contracts change.
- Do not bypass generated Wails types with `as any` or `as unknown as`; normalize DTOs explicitly in `src/stores/`.
