  function __ed_touchFocus(reason, target) {
    try {
      var s = window.__easydownload_store__;
      if (!s) return;
      var now = __ed_now();
      s.lastFocusTs = now;

      // Only treat "play start" signals from the active (visible/playing) <video> element as a
      // new play window. Offscreen/preloaded <video> tags can emit events and must not reset gating.
      if (reason === 'playStart' || reason === 'playTick') {
        try {
          if (target && target.tagName && String(target.tagName).toLowerCase() === 'video') {
            var vAct = __ed_getActiveVideoEl();
            var actStarted = false;
            try { actStarted = !!(vAct && vAct.readyState >= 2 && (vAct.currentTime > 0 || !vAct.paused)); } catch (e0) { actStarted = false; }
            if (actStarted && vAct && target !== vAct) return;
          }
        } catch (e1) {}
      }

      if (reason === 'playStart') {
        s.lastPlayStartTs = now;
        s.lastPlayTs = now;
        s.lastPlayAcceptedId = '';
        s.lastPlayAcceptedTs = 0;
      } else if (reason === 'playTick') {
        s.lastPlayTs = now;
      }
    } catch (e) {}
  }

  function __ed_recentlyFocused() {
    try {
      var s = window.__easydownload_store__;
      if (!s) return false;
      var now = __ed_now();
      var f = Number(s.lastFocusTs || 0);
      var p = Number(s.lastPlayTs || 0);
      if (now - p <= 3500) return true;
      if (now - f <= 2500) return true;
    } catch (e) {}
    return false;
  }

  function __ed_getCurrentDomTitle() {
    try {
      var dm = __ed_collectDomMeta();
      if (dm && dm.title) return __ed_normText(dm.title);
    } catch (e) {}
    return '';
  }

  function __ed_computeVideoId(objectDesc) {
    try {
      if (!objectDesc || !objectDesc.media || !objectDesc.media.length) return '';
      var media = objectDesc.media[0];
      var parts = [];

      function __ed_extractStableUrlId(u) {
        u = __ed_normalizeUrl(u);
        if (!u) return '';
        try {
          var U = new URL(u, (location && location.origin) ? location.origin : undefined);
          var host = (U.hostname || '').toLowerCase();
          if (host.indexOf('finder.video.qq.com') === -1 && host.indexOf('findermp.video.qq.com') === -1) {
            return u;
          }
          var encfilekey = '';
          var m = '';
          try {
            U.searchParams.forEach(function(v, k) {
              try { k = String(k || '').toLowerCase(); } catch (e) { k = ''; }
              if (k === 'encfilekey') encfilekey = String(v || '');
              if (k === 'm') m = String(v || '');
            });
          } catch (e3) {}
          if (encfilekey) {
            return 'encfilekey:' + encfilekey + (m ? ':m:' + m : '');
          }
          if (m) {
            return U.pathname + ':m:' + m;
          }
          return U.origin + U.pathname;
        } catch (e) {
          return u;
        }
      }

      try {
        if (objectDesc.id) parts.push(String(objectDesc.id));
        if (objectDesc.objectNonceId) parts.push(String(objectDesc.objectNonceId));
      } catch (e) {}

      if (!parts.length && media && (media.url || media.urlToken)) {
        var raw = '';
        try { raw = String(media.url || '') + String(media.urlToken || ''); } catch (e) { raw = String(media.url || ''); }
        var stableId = __ed_extractStableUrlId(raw);
        parts.push(stableId || raw || String(media.url || ''));
      }

      return parts.join(':') || (media && media.url ? String(media.url) : '');
    } catch (e) { return ''; }
  }

  function __ed_shouldAcceptUpdate(objectDesc, videoId, meta) {
    try {
      var s = window.__easydownload_store__;
      if (!s) return false;
      var reject = function(reason, extra) {
        try {
          if (window.__easydownload_trace_gate__) {
            window.__easydownload_trace_gate__(reason, Object.assign({
              id: videoId || '',
              lastId: (s && s.lastVideoId) ? s.lastVideoId : '',
              source: (meta && meta.source) ? String(meta.source) : '',
              pageKey: __ed_getPageKey() || '',
              isHome: isHome
            }, extra || {}));
          }
        } catch (e) {}
        return false;
      };

      var now = __ed_now();
      var source = (meta && meta.source) ? String(meta.source) : '';
      var strong = (source === 'media_getter' || source === 'comment');
      var pageKey = __ed_getPageKey();
      var isHome = false;
      try {
        var path = (location && location.pathname) ? String(location.pathname) : '';
        isHome = path.indexOf('/pages/home') !== -1 || path.indexOf('/lite/home') !== -1;
        if (isHome) pageKey = '';
      } catch (e) {}
      var focused = __ed_recentlyFocused();
      var domTitle = __ed_getCurrentDomTitle();
      var odTitle = __ed_normText(objectDesc && objectDesc.description ? objectDesc.description : '');
      var playAge = 999999;
      try {
        var ps = Number(s.lastPlayStartTs || 0) || Number(s.lastPlayTs || 0);
        playAge = now - ps;
      } catch (e0) { playAge = 999999; }
      var inPlayWindow = playAge >= 0 && playAge <= 1200;

      // Home feed: even strong sources (media_getter/comment) should not surface a different id
      // until a real slide change occurs. This blocks "next video" prefetch on the same slide.
      try {
        if (isHome && strong && videoId && s.lastVideoId && videoId !== s.lastVideoId) {
          var lastSlideId = s.lastSlideAcceptedId || '';
          if (lastSlideId && lastSlideId !== videoId) {
            var vSlide = __ed_getActiveVideoEl();
            var ctSlide = 999;
            try { ctSlide = vSlide ? Number(vSlide.currentTime || 0) : 999; } catch (eCt) { ctSlide = 999; }
            var allowImplicit = (ctSlide >= 0 && ctSlide <= 0.8) || (inPlayWindow && ctSlide >= 0 && ctSlide <= 1.5);
            if (allowImplicit) {
              try {
                if (window.__easydownload_trace_gate__) {
                  window.__easydownload_trace_gate__('strong_allow_implicit_slide', { ct: ctSlide, playAge: playAge, lastSlideId: lastSlideId });
                }
                s.lastSlideAcceptedId = '';
                s.lastSlideChangeTs = now;
              } catch (e2) {}
            } else {
              return reject('strong_same_slide_other_id', { lastSlideId: lastSlideId, ct: ctSlide, playAge: playAge });
            }
          }
        }
      } catch (e00) {}

      // Home feed: for non-strong sources (worker/fetch/xhr/payload), only accept a NEW id
      // right after playback starts or a slide change, and accept at most one id per play window.
      try {
        if (isHome && videoId && (!s.lastVideoId || videoId !== s.lastVideoId) && !strong) {
          if (source === 'worker' || source === 'fetch' || source === 'xhr' || source === 'payload') {
            var recentlySwiped0 = false;
            try { recentlySwiped0 = (now - Number(s.lastSlideChangeTs || 0)) <= 2600; } catch (e0x) { recentlySwiped0 = false; }
            if (!inPlayWindow && !recentlySwiped0) {
              if (window.__easydownload_trace__) {
                window.__easydownload_trace__('video:reject', { reason: 'home_outside_play', id: videoId || '', src: source || '', playAge: playAge });
              }
              return reject('home_outside_play', { playAge: playAge });
            }
            if (s.lastPlayAcceptedId && s.lastPlayAcceptedId !== videoId) {
              if (window.__easydownload_trace__) {
                window.__easydownload_trace__('video:reject', { reason: 'home_play_already_accepted', id: videoId || '', kept: s.lastPlayAcceptedId || '', src: source || '' });
              }
              return reject('home_play_already_accepted', { kept: s.lastPlayAcceptedId || '' });
            }
          }
        }
      } catch (e01) {}

      var titleOk = __ed_titleLooksLikeSame(domTitle, odTitle);
      try {
        if (!domTitle && odTitle && !__ed_isBadTitle(odTitle)) titleOk = true;
      } catch (e0) {}

      // Prefetch defense: if videoId changes but user didn't just swipe/switch, reject worker/network hints.
      try {
        if (videoId && s.lastVideoId && videoId !== s.lastVideoId && !strong) {
          var recentlySwiped = false;
          try { recentlySwiped = (now - Number(s.lastSlideChangeTs || 0)) <= 2200; } catch (e1) { recentlySwiped = false; }
          var activeTime = 999;
          try {
            var vAct = __ed_getActiveVideoEl();
            activeTime = vAct ? Number(vAct.currentTime || 0) : 999;
          } catch (e2) { activeTime = 999; }
          var isLikelySwitchMoment = recentlySwiped || (!isHome && (activeTime >= 0 && activeTime <= 1.5));
          if ((source === 'worker' || source === 'fetch' || source === 'xhr' || source === 'payload') && !isLikelySwitchMoment) {
            if (isHome && source === 'worker' && window.__easydownload_trace__) {
              window.__easydownload_trace__('video:reject', { reason: 'home_no_swipe', id: videoId || '', lastId: s.lastVideoId || '', ct: activeTime || 0 });
            }
            return reject('worker_no_switch', { ct: activeTime || 0, playAge: playAge });
          }
        }
      } catch (e3) {}

      try {
        if (source === 'worker' && videoId && s.lastVideoId && videoId !== s.lastVideoId) {
          var vw = __ed_getActiveVideoEl();
          var startedW = false;
          try { startedW = !!(vw && vw.readyState >= 2 && (vw.currentTime > 0 || !vw.paused)); } catch (e) { startedW = false; }
          if (!startedW) return reject('worker_not_started', { ct: (vw && vw.currentTime) ? vw.currentTime : 0 });
        }
      } catch (e4) {}

      if (!isHome && !titleOk && source === 'worker' && !!domTitle && !odTitle) {
        var lastDom = __ed_normText(s.lastDomTitle || '');
        if (!s.lastVideoId) {
          titleOk = true;
        } else if (lastDom && !__ed_titleLooksLikeSame(domTitle, lastDom)) {
          titleOk = true;
        } else if (!lastDom) {
          titleOk = true;
        }
      }
      if (!titleOk && !!domTitle && !odTitle && focused && source !== 'worker') {
        var same = !!(videoId && s.lastVideoId && videoId === s.lastVideoId);
        if (!(strong || same)) {
          return reject('title_guard_dom_only', { domTitle: domTitle.slice(0, 80), odTitle: odTitle.slice(0, 80) });
        }
        try {
          var v0 = __ed_getActiveVideoEl();
          var started0 = false;
          try { started0 = !!(v0 && v0.readyState >= 2); } catch (e) { started0 = false; }
          if (started0) titleOk = true;
        } catch (e) {}
      }

      if (videoId) {
        if (!s.lastEmitById) s.lastEmitById = {};
        var lastById = Number(s.lastEmitById[videoId] || 0);
        if (videoId !== s.lastVideoId && lastById && (now - lastById) < 2000) return reject('per_id_throttle', { lastById: lastById });
      }

      if (videoId && s.lastVideoId && videoId === s.lastVideoId) return true;

      if (now - Number(s.lastEmitTs || 0) < 350) {
        return reject('global_throttle', { lastEmitTs: Number(s.lastEmitTs || 0) });
      }

      if (pageKey) {
        var recent = s.recentAccepted && s.recentAccepted[pageKey] ? s.recentAccepted[pageKey] : null;
        if (recent && recent.id && videoId && recent.id === videoId && (now - Number(recent.ts || 0)) < 8000) {
          return reject('pageKey_recent_same', { recentTs: Number(recent.ts || 0), accepted: recent.id || '' });
        }
        var accepted = s.acceptedByPageKey ? s.acceptedByPageKey[pageKey] : '';
        if (accepted) {
          if (videoId && accepted === videoId) return true;
          return reject('pageKey_locked', { accepted: accepted || '' });
        }

        if (!focused) return reject('pageKey_no_focus', {});

        if (source && source !== 'worker') {
          if (!titleOk) return reject('pageKey_title_mismatch', { domTitle: domTitle.slice(0, 80), odTitle: odTitle.slice(0, 80) });
        } else {
          var v = __ed_getActiveVideoEl();
          var started = false;
          try { started = !!(v && v.readyState >= 2); } catch (e) { started = false; }
          if (!started) return reject('pageKey_worker_not_started', {});
          if (!titleOk) {
            var swOk = false;
            try {
              var rs = (now - Number(s.lastSlideChangeTs || 0)) <= 2200;
              var ct = 999;
              try { ct = v ? Number(v.currentTime || 0) : 999; } catch (e2) { ct = 999; }
              swOk = rs || (ct >= 0 && ct <= 1.5);
            } catch (e3) { swOk = false; }
            if (!swOk) return reject('pageKey_worker_no_switch', { ct: ct, rs: rs });
          }
        }

        if (!s.acceptedByPageKey) s.acceptedByPageKey = {};
        s.acceptedByPageKey[pageKey] = videoId || 'unknown';
        if (!s.recentAccepted) s.recentAccepted = {};
        s.recentAccepted[pageKey] = { id: videoId || 'unknown', ts: now };
        return true;
      }

      if (!focused) return reject('nokey_no_focus', {});
      if (!titleOk) {
        var swOk2 = false;
        try {
          var rs2 = (now - Number(s.lastSlideChangeTs || 0)) <= 2200;
          var v2 = __ed_getActiveVideoEl();
          var ct2 = 999;
          try { ct2 = v2 ? Number(v2.currentTime || 0) : 999; } catch (e4) { ct2 = 999; }
          var firstHomeOk = false;
          try { firstHomeOk = !!(isHome && !s.lastVideoId && inPlayWindow); } catch (e5) { firstHomeOk = false; }
          swOk2 = rs2 || (!isHome && (ct2 >= 0 && ct2 <= 1.5)) || firstHomeOk;
        } catch (e5) { swOk2 = false; }
        if (!swOk2) return reject('nokey_title_guard', { rs: rs2, ct: ct2 });
      }
      if (!s.noKeyAccepted) s.noKeyAccepted = { id: '', ts: 0 };
      if (s.noKeyAccepted.id && s.noKeyAccepted.id === videoId && now - Number(s.noKeyAccepted.ts || 0) < 8000) {
        return reject('nokey_recent_same', { lastTs: Number(s.noKeyAccepted.ts || 0) });
      }
      s.noKeyAccepted.id = videoId || 'unknown';
      s.noKeyAccepted.ts = now;
      try {
        var rs3 = false;
        try { rs3 = (now - Number(s.lastSlideChangeTs || 0)) <= 2600; } catch (e7) { rs3 = false; }
        if (isHome && videoId && (!s.lastVideoId || videoId !== s.lastVideoId) && (inPlayWindow || rs3) && !strong) {
          s.lastPlayAcceptedId = videoId;
          s.lastPlayAcceptedTs = now;
        }
      } catch (e6) {}
      return true;
    } catch (e) {
      return false;
    }
  }

  // Keep pageKey fresh even when SPA updates URL via history.replaceState
  (function __ed_startPageKeyPoll() {
    try {
      var s = window.__easydownload_store__;
      __ed_refreshPageKey();
      var lastKey = __ed_getPageKey();
      setInterval(function() {
        try {
          var prev = lastKey;
          var k = __ed_refreshPageKey();
          if (k) lastKey = k;
          if (k && prev && k !== prev) {
            __ed_touchFocus('page');
            try {
              if (s && s.noKeyAccepted) s.noKeyAccepted = { id: '', ts: 0 };
              if (s) {
                s.lastSlideAcceptedId = '';
                s.lastSlideChangeTs = __ed_now();
              }
            } catch (e) {}
          }
        } catch (e) {}
      }, 500);
    } catch (e) {}
  })();

  // Update focus and playback confirmation signals (scroll-direction agnostic so macOS
  // Natural Scrolling and upward/downward swipes always confirm and present videos).
  (function __ed_bindFocusSignals() {
    try {
      var touch = function() { __ed_touchFocus('ui'); };
      window.addEventListener('wheel', touch, { passive: true });
      window.addEventListener('scroll', touch, { passive: true });
      window.addEventListener('pointerdown', touch, { passive: true });
      window.addEventListener('touchstart', touch, { passive: true });
      window.addEventListener('keydown', touch, { passive: true });

      // Media events do not bubble, so listen in capture phase.
      document.addEventListener('play', function(e) {
        __ed_touchFocus('playStart', e && e.target);
        __ed_tryPresentIfConfirmed();
      }, true);
      document.addEventListener('playing', function(e) {
        __ed_touchFocus('playStart', e && e.target);
        __ed_tryPresentIfConfirmed();
      }, true);
      document.addEventListener('loadeddata', function(e) {
        var v = e && e.target;
        if (v && v.tagName === 'VIDEO') {
          __ed_touchFocus('playTick', v);
          __ed_tryPresentIfConfirmed();
        }
      }, true);
      document.addEventListener('canplay', function(e) {
        var v = e && e.target;
        if (v && v.tagName === 'VIDEO') {
          __ed_touchFocus('playTick', v);
          __ed_tryPresentIfConfirmed();
        }
      }, true);
      document.addEventListener('timeupdate', function(e) {
        var v = e && e.target;
        __ed_touchFocus('playTick', v);
        try {
          if (v && v.tagName === 'VIDEO' && (v.currentTime > 0.2 || v.readyState >= 2)) {
            __ed_onPlayConfirmed();
          }
        } catch (err) {}
      }, true);
    } catch (e) {}
  })();

  function __ed_getPendingKeyFromObjectDesc(obj) {
    try {
      var media = obj && obj.media && obj.media[0];
      if (!media) return '';
      var raw = '' + (media.url || '') + (media.urlToken || '');
      var parsed = __ed_extractEncfileKey(raw);
      if (parsed.key) return 'encfilekey:' + parsed.key + (parsed.m ? ':m:' + parsed.m : '');
      var vid = __ed_computeVideoId(obj);
      if (vid) return vid;
      if (media.decodeKey) return 'decodeKey:' + media.decodeKey;
      if (media.url) return media.url;
    } catch (e) {}
    return '';
  }

  function __ed_cleanupPending() {
    try {
      if (!window.__ed_pendingVideos__) return;
      var now = __ed_now();
      var expired = [];
      window.__ed_pendingVideos__.forEach(function(v, k) {
        if (now - Number(v && v.captureTs || 0) > 120000) expired.push(k);
      });
      expired.forEach(function(k) { window.__ed_pendingVideos__.delete(k); });
    } catch (e) {}
  }
  setInterval(__ed_cleanupPending, 10000);

  function __ed_enqueuePending(key, payload, forceRepublish) {
    if (!key) return;
    try {
      if (!window.__ed_pendingVideos__) window.__ed_pendingVideos__ = new Map();
      var prev = window.__ed_pendingVideos__.get(key) || {};
      window.__ed_pendingVideos__.set(key, {
        info: payload,
        captureTs: __ed_now(),
        presented: forceRepublish ? false : !!prev.presented
      });
    } catch (e) {}
  }

  function __ed_postVideoInfo(payload) {
    fetch("/res-downloader/wechat?type=1", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
      },
      body: JSON.stringify(payload)
    }).catch(function(err) {
      if (window.__easydownload_trace__) window.__easydownload_trace__('video:send:fail', { err: String(err || '') });
    });
  }

  function __ed_findMatchingPending(domTitle) {
    var now = __ed_now();
    var candidates = [];
    try {
      if (!window.__ed_pendingVideos__) return null;
      window.__ed_pendingVideos__.forEach(function(v, id) {
        if (!v || v.presented) return;
        // Relaxed 60s window so paused or slow-buffering videos are not silently dropped.
        if (now - Number(v.captureTs || 0) > 60000) return;
        var titleMatch = __ed_titleLooksLikeSame(domTitle, v.info && v.info.description);
        candidates.push({ id: id, v: v, titleMatch: titleMatch ? 1 : 0, age: now - Number(v.captureTs || 0) });
      });
    } catch (e) {}
    candidates.sort(function(a, b) {
      if (a.titleMatch !== b.titleMatch) return b.titleMatch - a.titleMatch;
      return a.age - b.age;
    });
    return candidates[0] ? candidates[0].v : null;
  }

  // Post confirmed video switches regardless of scroll direction (supports macOS Natural Scrolling
  // and scrolling back up to revisit previous videos).
  function __ed_onPlayConfirmed() {
    var domTitle = __ed_getCurrentDomTitle();
    var matched = __ed_findMatchingPending(domTitle);
    if (matched && !matched.presented) {
      matched.presented = true;
      try {
        if (matched.info && matched.info.id && window.__easydownload_store__) {
          window.__easydownload_store__.lastVideoId = matched.info.id;
        }
      } catch (e) {}
      __ed_postVideoInfo(matched.info);
    }
  }

  // Present confirmed current video even when paused or buffering as long as the active video
  // has loaded metadata/current frame or started playback.
  function __ed_tryPresentIfConfirmed() {
    try {
      var v = __ed_getActiveVideoEl();
      if (v && (v.currentTime > 0.2 || v.readyState >= 2)) {
        __ed_onPlayConfirmed();
      }
    } catch (e) {}
  }

  function __ed_getActiveVideoEl() {
    try {
      var vids = document.querySelectorAll('video');
      if (!vids || !vids.length) return null;
      // Prefer a playing/started video
      for (var i = 0; i < vids.length; i++) {
        var v = vids[i];
        try {
          if (!v) continue;
          if (v.readyState >= 2 && !v.paused && v.currentTime > 0) return v;
        } catch (e) {}
      }
      // Next prefer any loaded/buffered video (including paused)
      for (var j = 0; j < vids.length; j++) {
        var v2 = vids[j];
        try {
          if (!v2) continue;
          if (v2.readyState >= 2) return v2;
        } catch (e) {}
      }
      return vids[0] || null;
    } catch (e) {
      return null;
    }
  }
