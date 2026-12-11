// Package wechat provides video downloading functionality for WeChat Channels (视频号).
//
// Detection keeps signed media URLs, headers, decode keys, and platform content
// identifiers private on the backend. Wails receives only an opaque candidate ID;
// adapter-owned PlatformData contains the complete restartable execution input.
//
// RunTask uses the TaskExecutionContext Fetcher with a logical ResourceIdentity.Key
// derived from stable URL parameters and fileFormat, enabling resumable sequential
// and 4 MiB / 8 MiB-threshold multipart downloads into a validated encrypted
// temporary file. HTTP 401/403/404/410 failures map to wechat.resource_expired and
// HTTP 429 maps to wechat.risk_control.
//
// When decryption is needed, RunTask first calls DecryptPrefix to validate and
// decrypt the leading prefix in memory (failing fast with wechat.decrypt_failed on
// an invalid decode key without copying large files), then streams the decrypted
// prefix and remaining tail in a single constant-memory pass to a separate derived
// temporary while computing SHA-256. Any decrypt failure leaves the trusted
// encrypted temporary intact for retry. Only PublishFinal may expose the verified
// result at the manager-reserved final path.
//
// Pause and shutdown preserve partials, sidecars, and .multipart directories;
// cancel and removal clean task-owned encrypted/derived temporaries, .resume.json,
// .assemble.tmp, and .multipart directories only after the worker has exited.
// The adapter rejects an unknown PlatformDataVersion before decoding PlatformData.
//
// See docs/wechat-channels-download-principle.md for the complete flow.
package wechat
