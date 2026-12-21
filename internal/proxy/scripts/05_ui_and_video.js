  // Utility: Find element with retry
  function findElement(selector, maxRetries) {
    maxRetries = maxRetries || 10;
    return new Promise(function(resolve) {
      var count = 0;
      var timer = setInterval(function() {
        count++;
        var elm = typeof selector === 'function' ? selector() : document.querySelector(selector);
        if (elm) {
          clearInterval(timer);
          resolve(elm);
          return;
        }
        if (count >= maxRetries) {
          clearInterval(timer);
          resolve(null);
        }
      }, 200);
    });
  }

  function __ed_notifyLiveSkipped(url) {
    try {
      var s = window.__easydownload_store__;
      if (!s) return;
      if (!s.liveSkippedUrls) s.liveSkippedUrls = {};
      var key = String(url || '').split('?')[0];
      if (!key || s.liveSkippedUrls[key]) return;
      s.liveSkippedUrls[key] = __ed_now();
      fetch("/res-downloader/wechat?type=live_skipped", {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
        },
        body: JSON.stringify({ ts: __ed_now(), url: key.slice(0, 200) })
      }).catch(function() {});
    } catch (e) {}
  }

  function __ed_countValidSpecs(specList) {
    if (!Array.isArray(specList) || !specList.length) return 0;
    var seen = {};
    var count = 0;
    for (var i = 0; i < specList.length; i++) {
      var item = specList[i];
      if (!item || typeof item !== 'object') continue;
      var fmt = __ed_trim(item.fileFormat || item.file_format || '');
      if (fmt && !seen[fmt]) {
        seen[fmt] = true;
        count++;
      }
    }
    return count;
  }

  // Update current video info - replaces previous video, doesn't accumulate
  function updateCurrentVideo(objectDesc, contact, meta) {
    if (!objectDesc || !objectDesc.media || objectDesc.media.length === 0) {
      return;
    }

    try {
      objectDesc = JSON.parse(JSON.stringify(objectDesc));
      if (contact) contact = JSON.parse(JSON.stringify(contact));
    } catch (e) {}

    try {
      if (__ed_isBadTitle(objectDesc.description || '')) {
        objectDesc.description = '';
      } else {
        objectDesc.description = __ed_trim(objectDesc.description || '');
      }
    } catch (e) {}

    var media = objectDesc.media[0];
    var m = meta || {};
    var source = m && m.source ? String(m.source) : '';
    var descFromDom = false;
    var hadDesc = false;
    try { hadDesc = !!__ed_trim(objectDesc.description); } catch (e) { hadDesc = false; }
    var isHome = false;
    try {
      var path0 = (location && location.pathname) ? String(location.pathname) : '';
      isHome = path0.indexOf('/pages/home') !== -1 || path0.indexOf('/lite/home') !== -1;
    } catch (e) { isHome = false; }
    var isStrong = (source === 'media_getter' || source === 'comment');

    // Guard: only surface likely VOD URLs; skip live streams and chunked partial URLs.
    try {
      var fullU = '';
      try { fullU = __ed_normalizeUrl(String((media && media.url) ? media.url : '') + String((media && media.urlToken) ? media.urlToken : '')); } catch (e) { fullU = ''; }
      if (fullU) {
        try {
          var lu = String(fullU).toLowerCase();
          if (lu.indexOf('.m3u8') !== -1 || lu.indexOf('.flv') !== -1 || lu.indexOf('.mpd') !== -1) {
            __ed_notifyLiveSkipped(fullU);
            return;
          }
        } catch (e2) {}
      }
      if (fullU && (fullU.indexOf('finder.video.qq.com') !== -1 || fullU.indexOf('findermp.video.qq.com') !== -1)) {
        if (fullU.indexOf('stodownload') === -1 || fullU.indexOf('encfilekey=') === -1) return;
        if (fullU.indexOf('startIdx=') !== -1 || fullU.indexOf('size=') !== -1) return;
      }
    } catch (e) {}

    var videoIdPre = __ed_computeVideoId(objectDesc);
    if (!__ed_shouldAcceptUpdate(objectDesc, videoIdPre, { source: source })) {
      return;
    }
    try { window.__easydownload_store__.lastEmitTs = __ed_now(); } catch (e) {}

    var dm = null;
    try {
      dm = __ed_collectDomMeta();
      if (dm) {
        var allowDomTitle = (source !== 'worker');
        try {
          var sH = window.__easydownload_store__;
          var sameAsLast = !!(sH && sH.lastVideoId && videoIdPre && videoIdPre === sH.lastVideoId);
          if (isHome && !sameAsLast && !isStrong && source !== 'worker') {
            allowDomTitle = false;
          }
        } catch (e0) {}
        if (!allowDomTitle) {
          try {
            var vAct2 = __ed_getActiveVideoEl();
            var started2 = !!(vAct2 && vAct2.readyState >= 2);
            var sP = window.__easydownload_store__;
            var playAge = 999999;
            try {
              var ps2 = Number(sP.lastPlayStartTs || 0) || Number(sP.lastPlayTs || 0);
              playAge = __ed_now() - ps2;
            } catch (e3) { playAge = 999999; }
            if (started2 && (!isHome || (playAge >= 0 && playAge <= 1200))) allowDomTitle = true;
          } catch (e) {}
        }
        if (allowDomTitle && !hadDesc && __ed_trim(dm.title) && !__ed_isBadTitle(dm.title)) {
          objectDesc.description = dm.title;
          descFromDom = true;
        }
        if (source !== 'worker') {
          var allowCover = true;
          try {
            var sC = window.__easydownload_store__;
            var sameAsLast2 = !!(sC && sC.lastVideoId && videoIdPre && videoIdPre === sC.lastVideoId);
            if (isHome && !sameAsLast2 && !isStrong) allowCover = false;
          } catch (e1) { allowCover = true; }
          if (media && !__ed_trim(media.coverUrl) && __ed_trim(dm.coverUrl)) {
            if (allowCover) media.coverUrl = dm.coverUrl;
          }
        }
        if (source !== 'worker' && dm.contact) {
          var allowAuthor = true;
          try {
            var sA = window.__easydownload_store__;
            var sameAsLast3 = !!(sA && sA.lastVideoId && videoIdPre && videoIdPre === sA.lastVideoId);
            if (isHome && !sameAsLast3 && !isStrong) allowAuthor = false;
          } catch (e2) { allowAuthor = true; }
          if (allowAuthor) {
            try {
              var dn = dm.contact.nickname ? __ed_cleanAuthorName(dm.contact.nickname) : '';
              var da = dm.contact.head_url ? __ed_trim(dm.contact.head_url) : '';
              var cn = (contact && contact.nickname) ? __ed_trim(contact.nickname) : '';
              var ca = (contact && (contact.head_url || contact.headUrl)) ? __ed_trim(contact.head_url || contact.headUrl) : '';
              if (!contact) {
                if (dn && __ed_isBadAuthorName(dn)) dn = '';
                contact = { nickname: dn || '', head_url: da || '' };
              } else {
                if (dn && __ed_isBadAuthorName(dn)) dn = '';
                if (!cn && dn) contact.nickname = dn;
                if (!ca && da) contact.head_url = da;
              }
            } catch (e) {}
          }
        }
        if (media && (!media.spec || !media.spec.length) && (dm.durationMs || dm.width || dm.height)) {
          media.spec = [{
            fileFormat: '',
            durationMs: dm.durationMs || 0,
            width: dm.width || 0,
            height: dm.height || 0
          }];
        }
      }
    } catch (e) {}

    try {
      var s2 = window.__easydownload_store__;
      var dt2 = __ed_normText(__ed_getCurrentDomTitle());
      if (s2 && dt2 && !__ed_isBadTitle(dt2)) {
        s2.lastDomTitle = dt2;
        s2.lastDomTitleTs = __ed_now();
      }
    } catch (e) {}

    var videoId = __ed_computeVideoId(objectDesc);
    var prevMeta = null;
    try {
      if (window.__easydownload_store__ && window.__easydownload_store__.lastMetaById) {
        prevMeta = window.__easydownload_store__.lastMetaById[videoId] || null;
      }
    } catch (e) {}

    var sameVideoImproved = false;
    if (videoId === window.__easydownload_store__.lastVideoId) {
      try {
        var cur = window.__easydownload_store__.currentVideo || (prevMeta && prevMeta.objectDesc) || null;
        var prevContact = (prevMeta && prevMeta.contact) ? prevMeta.contact : null;
        var curTitle = cur ? __ed_trim(cur.description || '') : '';
        var nextTitle = __ed_trim(objectDesc.description || '');
        var curCover = (cur && cur.media && cur.media[0]) ? __ed_trim(cur.media[0].coverUrl || '') : '';
        var nextCover = (objectDesc.media && objectDesc.media[0]) ? __ed_trim(objectDesc.media[0].coverUrl || '') : '';
        var curNick = (window.__easydownload_store__.contact && window.__easydownload_store__.contact.nickname) ? __ed_trim(window.__easydownload_store__.contact.nickname) : (prevContact && prevContact.nickname ? __ed_trim(prevContact.nickname) : '');
        var nextNick = (contact && contact.nickname) ? __ed_trim(contact.nickname) : '';
        var curDur = 0, nextDur = 0;
        var curW = 0, curH = 0, nextW = 0, nextH = 0;
        var curSize = 0, nextSize = 0;
        var prevValidSpecCount = 0, nextValidSpecCount = 0;
        var prevSpecList = null;
        try {
          if (cur && cur.media && cur.media[0]) {
            try { curSize = Number(cur.media[0].fileSize || 0) || 0; } catch (e) { curSize = 0; }
            if (cur.media[0].spec && cur.media[0].spec.length) {
              prevSpecList = cur.media[0].spec;
              prevValidSpecCount = __ed_countValidSpecs(prevSpecList);
              try { curDur = Number(cur.media[0].spec[0].durationMs || 0) || 0; } catch (e) { curDur = 0; }
              try { curW = Number(cur.media[0].spec[0].width || 0) || 0; } catch (e) { curW = 0; }
              try { curH = Number(cur.media[0].spec[0].height || 0) || 0; } catch (e) { curH = 0; }
            }
          } else if (prevMeta && prevMeta.objectDesc && prevMeta.objectDesc.media && prevMeta.objectDesc.media[0]) {
            try { curSize = Number(prevMeta.objectDesc.media[0].fileSize || 0) || 0; } catch (e) { curSize = 0; }
            if (prevMeta.objectDesc.media[0].spec && prevMeta.objectDesc.media[0].spec.length) {
              prevSpecList = prevMeta.objectDesc.media[0].spec;
              prevValidSpecCount = __ed_countValidSpecs(prevSpecList);
              try { curDur = Number(prevMeta.objectDesc.media[0].spec[0].durationMs || 0) || 0; } catch (e) { curDur = 0; }
              try { curW = Number(prevMeta.objectDesc.media[0].spec[0].width || 0) || 0; } catch (e) { curW = 0; }
              try { curH = Number(prevMeta.objectDesc.media[0].spec[0].height || 0) || 0; } catch (e) { curH = 0; }
            }
          }
        } catch (e) {}
        try {
          if (objectDesc && objectDesc.media && objectDesc.media[0]) {
            try { nextSize = Number(objectDesc.media[0].fileSize || 0) || 0; } catch (e) { nextSize = 0; }
            if (objectDesc.media[0].spec && objectDesc.media[0].spec.length) {
              nextValidSpecCount = __ed_countValidSpecs(objectDesc.media[0].spec);
              try { nextDur = Number(objectDesc.media[0].spec[0].durationMs || 0) || 0; } catch (e) { nextDur = 0; }
              try { nextW = Number(objectDesc.media[0].spec[0].width || 0) || 0; } catch (e) { nextW = 0; }
              try { nextH = Number(objectDesc.media[0].spec[0].height || 0) || 0; } catch (e) { nextH = 0; }
            }
          }
        } catch (e) {}

        var improved = false;
        if (!curTitle && nextTitle && !__ed_isBadTitle(nextTitle)) improved = true;
        if (curTitle && nextTitle && !__ed_isBadTitle(nextTitle) && nextTitle.length > curTitle.length && curTitle !== nextTitle) improved = true;
        if (!curCover && nextCover) improved = true;
        if (!curNick && nextNick) improved = true;
        if (!curDur && nextDur) improved = true;
        if ((!curW || !curH) && (nextW && nextH)) improved = true;
        if ((!curSize || curSize <= 0) && (nextSize && nextSize > 0)) improved = true;
        if (curSize > 0 && nextSize > 0 && nextSize > curSize * 1.2) improved = true;
        if (nextValidSpecCount > prevValidSpecCount) improved = true;

        if (!improved) return;

        // Preserve richer fields from the previous record so an improvement on one
        // dimension (e.g. DOM title refresh) never clobbers rich spec[] or metadata.
        if (prevValidSpecCount > nextValidSpecCount && prevSpecList && objectDesc.media && objectDesc.media[0]) {
          try { objectDesc.media[0].spec = JSON.parse(JSON.stringify(prevSpecList)); } catch (e) {}
        }
        if (!nextTitle && curTitle) objectDesc.description = curTitle;
        if (!nextCover && curCover && objectDesc.media && objectDesc.media[0]) objectDesc.media[0].coverUrl = curCover;
        if (!nextNick && prevContact) {
          if (!contact) {
            try { contact = JSON.parse(JSON.stringify(prevContact)); } catch (e) { contact = prevContact; }
          } else {
            if (!contact.nickname && prevContact.nickname) contact.nickname = prevContact.nickname;
            if (!contact.head_url && !contact.headUrl && (prevContact.head_url || prevContact.headUrl)) {
              contact.head_url = prevContact.head_url || prevContact.headUrl;
            }
          }
        }
        sameVideoImproved = true;
      } catch (e) {
        return;
      }
    }

    window.__easydownload_store__.lastVideoId = videoId;
    window.__easydownload_store__.currentVideo = objectDesc;
    window.__easydownload_store__.contact = contact || null;
    try {
      if (!window.__easydownload_store__.lastMetaById) window.__easydownload_store__.lastMetaById = {};
      window.__easydownload_store__.lastSlideAcceptedId = videoId || '';
      var snapMedia = media ? {
        url: media.url || '',
        urlToken: media.urlToken || '',
        decodeKey: media.decodeKey || '',
        mediaType: media.mediaType || 0,
        coverUrl: media.coverUrl || '',
        fileSize: media.fileSize || 0,
        spec: media.spec ? JSON.parse(JSON.stringify(media.spec)) : []
      } : {};
      var snapContact = contact ? { nickname: contact.nickname || '', head_url: contact.head_url || contact.headUrl || '' } : null;
      window.__easydownload_store__.lastMetaById[videoId] = {
        objectDesc: { description: objectDesc.description || '', media: [snapMedia] },
        contact: snapContact,
        ts: __ed_now(),
        pageKey: __ed_getPageKey(),
        href: __ed_getHrefSafe(),
        domTitle: __ed_getCurrentDomTitle(),
        source: source || '',
        descFromDom: !!descFromDom
      };
      if (!window.__easydownload_store__.lastEmitById) window.__easydownload_store__.lastEmitById = {};
      window.__easydownload_store__.lastEmitById[videoId] = __ed_now();
    } catch (e) {}

    if (window.__easydownload_trace__) {
      window.__easydownload_trace__('video:accept', { id: videoId || '', source: source || '', descFromDom: !!descFromDom });
    }

    try {
      if (contact && contact.nickname) {
        contact.nickname = __ed_cleanAuthorName(contact.nickname);
        if (__ed_isBadAuthorName(contact.nickname)) contact.nickname = '';
      }
    } catch (e) {}
    var payload = {
      id: videoId || '',
      media: objectDesc.media,
      description: objectDesc.description,
      title: (dm && dm.title) ? dm.title : '',
      domTitle: __ed_getCurrentDomTitle(),
      contact: contact,
      pageKey: __ed_getPageKey(),
      href: __ed_getHrefSafe(),
      ts: __ed_now(),
      source: source || ''
    };

    var pendingKey = __ed_getPendingKeyFromObjectDesc(objectDesc) || videoId || '';
    __ed_enqueuePending(pendingKey, payload, sameVideoImproved);
    if (window.__easydownload_trace__) window.__easydownload_trace__('video:pending', { key: pendingKey || '', id: videoId || '', src: source || '' });
    __ed_tryPresentIfConfirmed();
    setTimeout(__ed_tryPresentIfConfirmed, 600);

    try {
      if (!window.__easydownload_store__.metaRefresh) window.__easydownload_store__.metaRefresh = {};
      var k = videoId || (media && media.url ? String(media.url) : '');
      if (k && !window.__easydownload_store__.metaRefresh[k]) {
        window.__easydownload_store__.metaRefresh[k] = 1;
        setTimeout(function() {
          try {
            var dm2 = __ed_collectDomMeta();
            if (!dm2) return;
            var t2 = __ed_trim(dm2.title || '');
            var c2 = __ed_trim(dm2.coverUrl || '');
            var n2 = dm2.contact && dm2.contact.nickname ? __ed_trim(dm2.contact.nickname) : '';
            var need = false;
            if (t2 && !__ed_isBadTitle(t2) && (__ed_trim(objectDesc.description || '') !== t2)) need = true;
            if (c2 && (!media.coverUrl)) need = true;
            if (n2 && !__ed_isBadAuthorName(n2) && (!contact || !contact.nickname)) need = true;
            if (!need) return;
            var clone = objectDesc;
            try {
              if (t2 && !__ed_isBadTitle(t2)) clone.description = t2;
              if (c2) clone.media[0].coverUrl = c2;
            } catch (e) {}
            var ctt = contact;
            if (!ctt && dm2.contact) ctt = dm2.contact;
            if (window.__easydownload_updateVideo__) window.__easydownload_updateVideo__(clone, ctt);
          } catch (e) {}
        }, 800);
      }
    } catch (e) {}
  }

  function createDownloadIcon() {
    var iconHtml = '<svg class="svg-icon icon" viewBox="0 0 1024 1024" version="1.1" xmlns="http://www.w3.org/2000/svg" fill="currentColor" width="28" height="28"><path d="M213.333333 853.333333h597.333334v-85.333333H213.333333m597.333334-384h-170.666667V128H384v256H213.333333l298.666667 298.666667 298.666667-298.666667z"></path></svg>';
    var container = document.createElement('div');
    container.innerHTML = '<div class="click-box op-item item-gap-combine easydownload-btn" role="button" aria-label="下载" style="padding: 4px; cursor: pointer;">' + iconHtml + '<span class="text">下载</span></div>';
    return container.firstChild;
  }

  function createDownloadIconHome() {
    var iconBase64 = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAABwAAAAcCAYAAAByDd+UAAAB9ElEQVR4AeyVa3LCMAwGk16scDLCyaAnc3ddy2PnzTDDrzIW8UP6VhIh+Ro+/PkHbjY8pXTZPNw5ON1SAdijWELTOcs8Jr4n9g7HKWARe6AWVT2ZhzEdbnzdih/T7XEILCIKCriO4zi3EfkrdseEWj3T9bELbGHjH0joQomzJ2ZLhQ7E2Y2FnxubQIJsn5UNiFmB/ruGX0AvxDtf+K8Cca4wInLWXE+NArUTOdl50AIIzMxsidB7EZjHnVqjpUbn2wFxEGZmZujN4boLcIGffwmTcrlm0RW1uvMOyEl2oCphQtlaHYvMWy/ijdUWv2UFknVUE9m1Gi/PgXqjCfWvUhOsQBSjugCz9faI5LO2ai3QdTg478wOYI6aLQtbxiXVvTaIKq1Qq+cZSETdaANmcwPdam+WmB/GByMDSyaKffu1ZsWn7UBAjv46P61eBpYNKwiRstVfgPr7ttAjmAK5CGLVH1pgzoTSFdVx1QicsBi7vmhZgJZhClYgCgZ70N3GOr1hcXfmYtSpQBdYtMsniQmw9fqwMswbyuq6tndAqrTCgFopcSnDU0r5rX5w1VeQtoCZegd0A2j+jZgLNgEDbc0Z01czzsfjhE43FsA4LWCD4o3uo+rQiHMYJzTk6nUTWD2YoOAb/ZThvjtOAXcVXjz8OPAXAAD//5jl7kwAAAAGSURBVAMA8H8MSLsb1AoAAAAASUVORK5CYII=";
    var iconHtml = '<div class="op-icon download-icon easydownload-btn" style="background-image: url(\'' + iconBase64 + '\'); width: 28px; height: 28px; background-size: contain;"></div>';
    var container = document.createElement('div');
    container.innerHTML = '<div class="click-box op-item easydownload-btn" role="button" aria-label="下载" style="padding: 4px; cursor: pointer;">' + iconHtml + '<div class="op-text">下载</div></div>';
    return container.firstChild;
  }

  function showToast(message, duration) {
    duration = duration || 2000;
    var toast = document.createElement('div');
    toast.style.cssText = 'position:fixed;top:50%;left:50%;transform:translate(-50%,-50%);background:rgba(0,0,0,0.8);color:white;padding:12px 24px;border-radius:8px;z-index:99999;font-size:14px;';
    toast.textContent = message;
    document.body.appendChild(toast);
    setTimeout(function() {
      toast.remove();
    }, duration);
  }

  function handleDownloadClick() {
    function __ed_pickDownloadCandidate() {
      try {
        var s = window.__easydownload_store__;
        if (!s) return null;

        var now = Date.now();
        var dm = null;
        try { dm = __ed_collectDomMeta(); } catch (e) { dm = null; }
        var domTitle = __ed_normText(dm && dm.title ? dm.title : '');
        var pageKey = __ed_getPageKey();

        try {
          if (s.currentVideo && s.lastVideoId) {
            var curDesc = __ed_normText(s.currentVideo.description || '');
            if (!domTitle || __ed_titleLooksLikeSame(domTitle, curDesc)) {
              return {
                id: s.lastVideoId,
                objectDesc: s.currentVideo,
                contact: s.contact || null,
                domTitle: domTitle,
                pageKey: pageKey,
                chosenSource: 'current'
              };
            }
          }
        } catch (e0) {}

        var best = null;
        var bestId = '';
        var bestScore = -1;
        function scoreEntry(id, entry) {
          if (!entry || !entry.objectDesc || !entry.objectDesc.media || !entry.objectDesc.media.length) return -1;
          if (now - Number(entry.ts || 0) > 60000) return -1;
          var od = entry.objectDesc;
          var desc = __ed_normText(od.description || '');
          var entryDom = __ed_normText(entry.domTitle || '');
          if (domTitle && !__ed_titleLooksLikeSame(domTitle, entryDom || desc)) return -1;

          var sc = 0;
          if (pageKey && entry.pageKey && String(entry.pageKey) === String(pageKey)) sc += 40;
          if (domTitle) sc += 25;
          var src = entry.source ? String(entry.source) : '';
          if (src === 'media_getter' || src === 'comment') sc += 20;
          var age = Math.max(0, Math.floor((now - Number(entry.ts || 0)) / 1000));
          sc += Math.max(0, 18 - age);
          return sc;
        }
        try {
          if (s.lastMetaById) {
            for (var k in s.lastMetaById) {
              if (!Object.prototype.hasOwnProperty.call(s.lastMetaById, k)) continue;
              var e = s.lastMetaById[k];
              var sc2 = scoreEntry(k, e);
              if (sc2 > bestScore) {
                bestScore = sc2;
                best = e;
                bestId = k;
              }
            }
          }
        } catch (e1) {}

        if (best && best.objectDesc && best.objectDesc.media && best.objectDesc.media.length) {
          return {
            id: bestId,
            objectDesc: best.objectDesc,
            contact: best.contact || null,
            domTitle: domTitle,
            pageKey: pageKey,
            chosenSource: best.source || ''
          };
        }
      } catch (e) {}
      return null;
    }

    __ed_touchFocus('ui');
    var picked = __ed_pickDownloadCandidate();
    if (!picked || !picked.objectDesc) {
      showToast('未检测到视频信息，请稍后重试');
      if (window.__easydownload_trace__) window.__easydownload_trace__('download:miss', {});
      return;
    }

    var video = picked.objectDesc;
    var payload = {
      id: picked.id || '',
      media: video.media,
      description: video.description,
      contact: picked.contact || (window.__easydownload_store__ ? window.__easydownload_store__.contact : null),
      pageKey: picked.pageKey || __ed_getPageKey(),
      href: __ed_getHrefSafe(),
      ts: Date.now(),
      source: 'download_click:' + (picked.chosenSource || ''),
      domTitle: picked.domTitle || '',
      chosenSource: picked.chosenSource || ''
    };

    showToast('正在准备下载...');
    fetch("/res-downloader/wechat?type=download", {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
      },
      body: JSON.stringify(payload)
    }).catch(function(err) {
      if (window.__easydownload_trace__) window.__easydownload_trace__('download:send:fail', { err: String(err || '') });
    });
    if (window.__easydownload_trace__) window.__easydownload_trace__('download:sent', { id: payload.id || '', domTitle: payload.domTitle || '', chosenSource: payload.chosenSource || '' });
  }

  function setupVideoSwitchDetection() {
    var lastSlideIndex = -1;
    setInterval(function() {
      var container = document.querySelector('.slides-scroll');
      if (!container) return;
      var info = __ed_getSlideInfo(container);
      if (!info.ok) {
        if (window.__easydownload_trace_gate__) {
          window.__easydownload_trace_gate__('slide:parse_fail', {
            css: (info.cssText || '').slice(0, 120),
            transform: (info.transform || '').slice(0, 120)
          });
        }
        return;
      }
      var idx = info.idx;

      if (lastSlideIndex === -1) {
        lastSlideIndex = idx;
        try {
          var s0 = window.__easydownload_store__;
          if (s0) s0.lastSlideIndex = idx;
        } catch (e) {}
        return;
      }

      if (idx !== lastSlideIndex) {
        lastSlideIndex = idx;
        try {
          __ed_touchFocus('page');
          var s = window.__easydownload_store__;
          if (s) {
            s.lastSlideIndex = idx;
            s.lastSlideChangeTs = __ed_now();
            s.lastSlideAcceptedId = '';
            try { s.lastSlideDomTitle = __ed_getCurrentDomTitle(); } catch (e2) {}
            if (s.noKeyAccepted) s.noKeyAccepted = { id: '', ts: 0 };
            try { if (s.acceptedByPageKey) s.acceptedByPageKey = {}; } catch (e) {}
            try { if (s.recentAccepted) s.recentAccepted = {}; } catch (e) {}
          }
          if (window.__easydownload_trace__) window.__easydownload_trace__('slide:change', { idx: idx, y: info.y || 0, unit: info.unit || '' });
        } catch (e) {}
        setTimeout(function() {
          insertDownloadBtnHomePage();
          __ed_tryPresentIfConfirmed();
        }, 300);
      }
    }, 300);
  }

  async function insertDownloadBtnHomePage() {
    var container = await findElement(function() {
      return document.querySelector('.slides-scroll');
    });
    if (!container) return false;

    var info = __ed_getSlideInfo(container);
    var idx = info && typeof info.idx === 'number' ? info.idx : 0;

    var items = document.querySelectorAll('.slides-item');
    if (idx >= items.length) return false;

    var item = items[idx];
    if (item.querySelector('.easydownload-btn')) return true;

    var opItem = await findElement(function() {
      return item.getElementsByClassName('click-box op-item')[0];
    });
    if (!opItem || !opItem.parentElement) return false;

    var btn = createDownloadIconHome();
    btn.onclick = handleDownloadClick;
    opItem.parentElement.appendChild(btn);
    return true;
  }

  async function insertDownloadBtnDetailPage() {
    var oprWrp = await findElement(function() {
      return document.getElementsByClassName('full-opr-wrp layout-col')[0];
    });
    if (oprWrp) {
      if (oprWrp.querySelector('.easydownload-btn')) return true;
      var btn = createDownloadIcon();
      btn.onclick = handleDownloadClick;
      var lastChild = oprWrp.children[oprWrp.children.length - 1];
      if (lastChild) {
        oprWrp.insertBefore(btn, lastChild);
      } else {
        oprWrp.appendChild(btn);
      }
      return true;
    }

    oprWrp = await findElement(function() {
      return document.getElementsByClassName('full-opr-wrp layout-row')[0];
    });
    if (oprWrp) {
      if (oprWrp.querySelector('.easydownload-btn')) return true;
      var btn2 = createDownloadIcon();
      btn2.onclick = handleDownloadClick;
      var lastChild2 = oprWrp.children[oprWrp.children.length - 1];
      if (lastChild2) {
        oprWrp.insertBefore(btn2, lastChild2);
      } else {
        oprWrp.appendChild(btn2);
      }
      return true;
    }

    return false;
  }

  async function injectDownloadButton() {
    if (window.location.pathname.includes('/pages/home') || window.location.pathname.includes('/lite/home')) {
      var success = await insertDownloadBtnHomePage();
      if (success) return;
    }
    await insertDownloadBtnDetailPage();
  }

  var lastPath = window.location.pathname;
  setInterval(function() {
    if (window.location.pathname !== lastPath) {
      lastPath = window.location.pathname;
      try {
        if (window.__easydownload_store__) {
          window.__easydownload_store__.currentVideo = null;
          window.__easydownload_store__.contact = null;
          window.__easydownload_store__.lastVideoId = null;
          window.__easydownload_store__.lastSlideAcceptedId = '';
          window.__easydownload_store__.lastSlideChangeTs = 0;
          window.__easydownload_store__.lastSlideIndex = -1;
        }
      } catch (e) {}
      setTimeout(injectDownloadButton, 500);
    }
  }, 500);

  setupVideoSwitchDetection();

  __ed_hookFetch();
  __ed_hookXHR();
  __ed_hookWorkerMessages();

  setTimeout(injectDownloadButton, 800);

  window.__easydownload_updateVideo__ = updateCurrentVideo;
