// Package api exposes the localhost-only HTTP API used by the desktop frontend
// and injected browser scripts.
//
// Browser-facing routes use a per-process random token. Read/write API routes
// (/api/detect, /api/videos, /api/clear) strictly require the X-EasyDownload-Token
// header (rejecting query tokens), and /api/detect enforces a 1 MiB request body
// cap. Media proxy routes (/api/proxy-image, /api/proxy-media) accept either
// X-EasyDownload-Token or a ?token= query parameter for <img>/<video> elements.
// /api/health is unauthenticated for local liveness checks. CORS is restricted
// to local desktop/development origins and known injected origins.
//
// Both /api/proxy-image and /api/proxy-media enforce SSRF checks before and
// during dialing: loopback, private, link-local, multicast, unspecified, and
// CGNAT addresses are blocked and redirects are revalidated. /api/proxy-image
// allows only safe bitmap MIME types (explicitly blocking image/svg+xml), caps
// response size at 20 MiB, and sets X-Content-Type-Options: nosniff plus a
// sandbox Content-Security-Policy. /api/proxy-media restricts upstream hosts
// (and up to 5 redirect hops) to known Douyin/ByteDance media domains, checks
// media Content-Type, sets nosniff, and forwards Range requests.
package api
