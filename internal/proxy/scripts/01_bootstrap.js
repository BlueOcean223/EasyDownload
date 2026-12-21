  // Prevent multiple injections
  if (window.__easydownload_injected__) return;
  window.__easydownload_injected__ = true;

  // Diagnostic heartbeat so backend logs and diagnostics UI can confirm script execution.
  function __ed_ping() {
    try {
      fetch("/res-downloader/wechat?type=ping", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
        },
        body: JSON.stringify({
          ts: Date.now(),
          href: (function() { try { return location.href; } catch (e) { return ""; } })()
        })
      }).catch(function() {});
    } catch (e) {}
  }
  __ed_ping();

  // Store for current video info - only keeps the current video, not all videos
  window.__easydownload_store__ = {
    currentVideo: null,
    lastVideoId: null,
    contact: null,
    worker: null,
    lastMetaById: {},
    lastEmitById: {},
    recentAccepted: {},
    // Last accepted DOM title (used to avoid binding worker-preload URLs to previous video's title)
    lastDomTitle: '',
    lastDomTitleTs: 0,
    // Context gating to avoid reporting preloaded/offscreen videos
    pageKey: '',
    lastHref: '',
    lastFocusTs: 0,
    // Last time we saw an active video start playing (used for "play-start window" gating)
    lastPlayStartTs: 0,
    // Last time we saw an active video actively playing (used as a focus/visibility proxy)
    lastPlayTs: 0,
    // Home feed: accept at most one "new video id" per play-start window
    lastPlayAcceptedId: '',
    lastPlayAcceptedTs: 0,
    // Home feed: accept at most one new video id per slide (blocks next-video prefetch)
    lastSlideAcceptedId: '',
    lastSlideChangeTs: 0,
    lastSlideIndex: -1,
    acceptedByPageKey: {},
    noKeyAccepted: { id: '', ts: 0 },
    lastEmitTs: 0,
    liveSkippedUrls: {}
  };

  // Pending queue for delayed presentation (encfilekey+m keyed)
  window.__ed_pendingVideos__ = window.__ed_pendingVideos__ || new Map();

  // Debug logger (enabled via backend proxyDebug flag or localStorage override)
  function __ed_isDebug() {
    try {
      if (window.__easydownload_debug__ === true) return true;
      return localStorage.getItem('__easydownload_debug__') === '1';
    } catch (e) {
      return window.__easydownload_debug__ === true;
    }
  }
  function __ed_log() {
    try {
      if (__ed_isDebug() && console && console.log) {
        console.log.apply(console, arguments);
      }
    } catch (e) {}
  }

  // Low-frequency trace helper for backend logs (strictly gated behind window.__easydownload_debug__)
  window.__easydownload_trace__ = (function() {
    var lastTs = 0;
    var count = 0;
    return function(eventName, data) {
      if (!window.__easydownload_debug__) return;
      try {
        if (!eventName) return;
        var now = Date.now();
        if (now - lastTs < 300) return;
        if (count >= 80) return;
        lastTs = now;
        count++;
        fetch("/res-downloader/wechat?type=trace", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
          },
          body: JSON.stringify({
            ts: now,
            event: String(eventName),
            href: (function() { try { return location.href; } catch (e) { return ""; } })(),
            data: data || null
          })
        }).catch(function() {});
      } catch (e) {}
    };
  })();

  // Gate-specific trace helper (strictly gated behind window.__easydownload_debug__)
  window.__easydownload_trace_gate__ = (function() {
    var lastTs = 0;
    var count = 0;
    return function(reason, data) {
      if (!window.__easydownload_debug__) return;
      try {
        if (!reason) return;
        var now = Date.now();
        if (now - lastTs < 120) return;
        if (count >= 200) return;
        lastTs = now;
        count++;
        fetch("/res-downloader/wechat?type=trace", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
          },
          body: JSON.stringify({
            ts: now,
            event: String(reason),
            href: (function() { try { return location.href; } catch (e) { return ""; } })(),
            data: data || null
          })
        }).catch(function() {});
      } catch (e) {}
    };
  })();

  function __ed_trim(s) {
    try { return (s == null) ? '' : String(s).trim(); } catch (e) { return ''; }
  }

  function __ed_now() {
    try { return Date.now(); } catch (e) { return 0; }
  }

  function __ed_getHrefSafe() {
    try { return (location && location.href) ? String(location.href) : ''; } catch (e) { return ''; }
  }

  function __ed_parseQueryParam(href, key) {
    try {
      href = String(href || '');
      var re = new RegExp('[?&]' + key + '=([^&#]+)', 'i');
      var m = href.match(re);
      if (m && m[1]) return decodeURIComponent(m[1]);
    } catch (e) {}
    return '';
  }

  function __ed_getPageKeyFromHref(href) {
    href = href || __ed_getHrefSafe();
    var oid = __ed_parseQueryParam(href, 'oid');
    var nid = __ed_parseQueryParam(href, 'nid');
    if (!oid && !nid) return '';
    return String(oid || '') + ':' + String(nid || '');
  }

  function __ed_refreshPageKey() {
    try {
      var s = window.__easydownload_store__;
      if (!s) return '';
      var href = __ed_getHrefSafe();
      if (href && href !== s.lastHref) {
        s.lastHref = href;
        s.pageKey = __ed_getPageKeyFromHref(href);
      } else if (!s.pageKey) {
        s.pageKey = __ed_getPageKeyFromHref(href);
      }
      return s.pageKey || '';
    } catch (e) { return ''; }
  }

  function __ed_getPageKey() {
    try {
      var s = window.__easydownload_store__;
      if (!s) return '';
      if (!s.pageKey) __ed_refreshPageKey();
      return s.pageKey || '';
    } catch (e) { return ''; }
  }

  function __ed_normText(s) {
    s = __ed_trim(s);
    if (!s) return '';
    try { s = String(s).replace(/\s+/g, ' '); } catch (e) {}
    try { s = s.replace(/\s*(展开|收起)\s*$/g, '').trim(); } catch (e) {}
    return s;
  }

  function __ed_titleLooksLikeSame(a, b) {
    a = __ed_normText(a);
    b = __ed_normText(b);
    if (!a || !b) return false;
    if (a === b) return true;
    if (a.indexOf(b) !== -1 || b.indexOf(a) !== -1) return true;
    if (a.length >= 12 && b.length >= 12) {
      var ap = a.slice(0, 12);
      var bp = b.slice(0, 12);
      if (a.indexOf(bp) === 0 || b.indexOf(ap) === 0) return true;
    }
    return false;
  }

  function __ed_normalizeUrl(u) {
    u = __ed_trim(u);
    if (!u) return '';
    if (u.indexOf('//') === 0) return 'https:' + u;
    if (u.indexOf('/') === 0) {
      try { return (location && location.origin ? location.origin : '') + u; } catch (e) { return u; }
    }
    if (u.indexOf('http://') === 0 || u.indexOf('https://') === 0) return u;
    return '';
  }

  function __ed_isValidHttpUrl(u) {
    return !!__ed_normalizeUrl(u);
  }

  function __ed_extractEncfileKey(u) {
    try {
      u = __ed_normalizeUrl(u || '');
      if (!u) return { key: '', m: '' };
      var U = new URL(u, (location && location.origin) ? location.origin : undefined);
      var key = '', m = '';
      U.searchParams.forEach(function(v, k) {
        k = String(k || '').toLowerCase();
        if (k === 'encfilekey') key = String(v || '');
        if (k === 'm') m = String(v || '');
      });
      return { key: key, m: m };
    } catch (e) { return { key: '', m: '' }; }
  }
