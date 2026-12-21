  function __ed_getSlideInfo(container) {
    var info = { idx: 0, ok: false, y: 0, unit: '', transform: '', cssText: '' };
    if (!container) return info;
    try { info.cssText = container.style && container.style.cssText ? String(container.style.cssText) : ''; } catch (e) {}
    var t = '';
    try {
      if (info.cssText) {
        var m = info.cssText.match(/transform\s*:\s*([^;]+)/i);
        if (m && m[1]) t = m[1].trim();
        if (!t) {
          var m2 = info.cssText.match(/translate3d\([^)]+\)/i);
          if (m2 && m2[0]) t = m2[0];
        }
      }
    } catch (e1) {}
    if (!t) {
      try {
        var cs = window.getComputedStyle(container);
        t = cs && (cs.transform || cs.webkitTransform || '') || '';
      } catch (e2) {}
    }
    info.transform = t || '';
    function parseY(transformText) {
      if (!transformText) return null;
      var m = transformText.match(/translate3d\(\s*[-0-9.]+px\s*,\s*([-0-9.]+)(%|px)\s*,/i);
      if (m) return { y: parseFloat(m[1]), unit: m[2] };
      m = transformText.match(/translateY\(\s*([-0-9.]+)(%|px)\s*\)/i);
      if (m) return { y: parseFloat(m[1]), unit: m[2] };
      m = transformText.match(/translate\(\s*[^,]+,\s*([-0-9.]+)(%|px)\s*\)/i);
      if (m) return { y: parseFloat(m[1]), unit: m[2] };
      if (transformText.indexOf('matrix3d(') === 0) {
        var vals3d = transformText.slice(9, -1).split(',');
        if (vals3d.length >= 14) return { y: parseFloat(vals3d[13]), unit: 'px' };
      }
      if (transformText.indexOf('matrix(') === 0) {
        var vals = transformText.slice(7, -1).split(',');
        if (vals.length >= 6) return { y: parseFloat(vals[5]), unit: 'px' };
      }
      return null;
    }
    var parsed = parseY(info.transform);
    if (parsed && !isNaN(parsed.y)) {
      info.y = parsed.y;
      info.unit = parsed.unit || '';
      if (info.unit === '%') {
        info.idx = Math.round(Math.abs(info.y) / 100);
        info.ok = true;
      } else if (info.unit === 'px') {
        var h = 0;
        try { h = container.getBoundingClientRect().height || container.clientHeight || 0; } catch (e3) { h = 0; }
        if (h > 0) {
          info.idx = Math.round(Math.abs(info.y) / h);
          info.ok = true;
        }
      }
    }
    return info;
  }

  function __ed_getCurrentSlideItem() {
    try {
      var container = document.querySelector('.slides-scroll');
      if (container) {
        var info = __ed_getSlideInfo(container);
        var idx = info && typeof info.idx === 'number' ? info.idx : 0;
        var items = document.querySelectorAll('.slides-item');
        if (items && idx < items.length) return items[idx];
      }
    } catch (e) {}

    try {
      var v = __ed_getActiveVideoEl();
      if (!v) return null;
      var p = v;
      for (var i = 0; i < 8 && p; i++) {
        try {
          if (p.querySelector && (
            p.querySelector('.feed-desc') ||
            p.querySelector('.desc') ||
            p.querySelector('[class*="desc"]') ||
            p.querySelector('[class*="nickname"]') ||
            p.querySelector('[class*="author"]')
          )) {
            return p;
          }
        } catch (e) {}
        p = p.parentElement;
      }
      return v.parentElement || null;
    } catch (e) {
      return null;
    }
  }

  function __ed_pickText(root, selectors, minLen, maxLen) {
    try {
      root = root || document;
      minLen = minLen || 1;
      maxLen = maxLen || 120;
      for (var i = 0; i < selectors.length; i++) {
        var el = root.querySelector(selectors[i]);
        if (!el) continue;
        var txt = __ed_trim(el.textContent || '');
        if (txt.length >= minLen && txt.length <= maxLen) return txt;
      }
    } catch (e) {}
    return '';
  }

  function __ed_isBadTitle(txt) {
    txt = __ed_trim(txt);
    if (!txt) return true;
    try {
      var low = String(txt).toLowerCase();
      if (low.indexOf('this is a modal window') !== -1) return true;
      if (low.indexOf('modal window') !== -1 && low.indexOf('this is') !== -1) return true;
      if (low.indexOf('beginning of dialog window') !== -1) return true;
      if (low.indexOf('escape will cancel') !== -1) return true;
      if (low.indexOf('cancel and close the window') !== -1) return true;
      if (low === 'play video' || low.indexOf('play video') !== -1) return true;
      if (low.indexOf('restore all settings to the default values') !== -1) return true;
      if (low.indexOf('video player is loading') !== -1) return true;
      if (low.indexOf('transparency') !== -1 && low.indexOf('opaque') !== -1) return true;
      if (low === 'transparency' || low === 'opaque' || low === 'semi-transparent' || low === 'semi transparent') return true;
    } catch (e) {}
    var bad = ['下载','收藏','关注','举报','分享','更多','清晰度','倍速','设置','登录','搜索','推荐','朋友','直播','音乐','游戏','影视','美食','旅游','生活','知识','评论','转发'];
    for (var i = 0; i < bad.length; i++) {
      if (txt === bad[i]) return true;
      if (txt.indexOf(bad[i]) === 0 && txt.length <= 6) return true;
    }
    if (/^\d{1,2}:\d{2}$/.test(txt)) return true;
    if (/[0-9]{1,2}:[0-9]{2}\s*\/\s*[0-9]{1,2}:[0-9]{2}/.test(txt)) return true;
    if (/\b0\.5x\b/.test(txt) && /\b1x\b/.test(txt) && /\b2x\b/.test(txt)) return true;
    if (/(自动续播|小窗模式|默认值)/.test(txt)) return true;
    return false;
  }

  function __ed_cleanAuthorName(a) {
    a = __ed_trim(a);
    if (!a) return '';
    try { a = a.replace(/[♡♥❤]+/g, '').trim(); } catch (e) {}
    try {
      var m = a.match(/^(.{1,24}?)\s*等\s*\d+\s*个朋友/i);
      if (m && m[1]) a = __ed_trim(m[1]);
    } catch (e) {}
    try { a = a.replace(/\s*(展开|收起)\s*$/g, '').trim(); } catch (e) {}
    return a;
  }

  function __ed_isBadAuthorName(a) {
    a = __ed_trim(a);
    if (!a) return true;
    if (a.length > 40) return true;
    try {
      var low = String(a).toLowerCase();
      if (low === 'play video' || low.indexOf('play video') !== -1) return true;
      if (low.indexOf('beginning of dialog window') !== -1) return true;
      if (low.indexOf('escape will cancel') !== -1) return true;
      if (low.indexOf('video player is loading') !== -1) return true;
      if (low.indexOf('restore all settings to the default values') !== -1) return true;
    } catch (e) {}
    if (/等\s*\d+\s*个朋友/.test(a)) return true;
    if (a.indexOf('个朋友') !== -1 || a.indexOf('朋友') !== -1) return true;
    if (a.indexOf('点赞') !== -1 || a.indexOf('赞') !== -1) return true;
    if (a.indexOf('展开') !== -1 || a.indexOf('收起') !== -1) return true;
    if (a.indexOf('#') !== -1) return true;
    if (a.indexOf('关注') !== -1 || a.indexOf('下载') !== -1 || a.indexOf('投诉') !== -1) return true;
    if (/^\d{1,2}:\d{2}$/.test(a)) return true;
    if (/\b0\.5x\b/.test(a) && /\b1x\b/.test(a) && /\b2x\b/.test(a)) return true;
    return false;
  }

  function __ed_pickBestText(root, selector, minLen, maxLen) {
    try {
      root = root || document;
      minLen = minLen || 2;
      maxLen = maxLen || 220;
      var nodes = root.querySelectorAll(selector);
      if (!nodes || !nodes.length) return '';
      var best = '';
      for (var i = 0; i < nodes.length; i++) {
        var el = nodes[i];
        if (!el) continue;
        try {
          if (el.getAttribute && String(el.getAttribute('aria-hidden') || '') === 'true') continue;
          if (el.offsetParent === null && el.getClientRects && (!el.getClientRects() || el.getClientRects().length === 0)) continue;
        } catch (e0) {}
        var txt = '';
        try { txt = el.innerText || el.textContent || ''; } catch (e) {}
        txt = __ed_trim(String(txt || '').replace(/\s+/g, ' '));
        if (txt.length < minLen || txt.length > maxLen) continue;
        if (__ed_isBadTitle(txt)) continue;
        if (txt.length > best.length) best = txt;
      }
      return best;
    } catch (e) {}
    return '';
  }

  function __ed_findDescElement(root) {
    root = root || document;
    try {
      var el = root.querySelector('.feed-desc,[class*="feed-desc"],.desc,[class*="desc"]');
      if (el) return el;
    } catch (e) {}
    try {
      var nodes = root.querySelectorAll('[class*="desc"],[class*="content"],p,div');
      if (!nodes || !nodes.length) return null;
      var bestEl = null;
      var bestLen = 0;
      for (var i = 0; i < nodes.length && i < 200; i++) {
        var n = nodes[i];
        if (!n) continue;
        var t = '';
        try { t = (n.innerText || n.textContent || ''); } catch (e) { t = ''; }
        t = __ed_trim(String(t || '').replace(/\s+/g, ' '));
        if (t.length < 8 || t.length > 260) continue;
        if (__ed_isBadTitle(t)) continue;
        if (t.length > bestLen) {
          bestLen = t.length;
          bestEl = n;
        }
      }
      return bestEl;
    } catch (e) {}
    return null;
  }

  function __ed_guessCreatorNearDesc(root) {
    root = root || document;
    try {
      var descEl = __ed_findDescElement(root);
      if (!descEl) return '';

      var cur = descEl;
      for (var depth = 0; depth < 6 && cur; depth++) {
        var p = cur.parentElement;
        if (!p) break;

        var sib = cur.previousElementSibling;
        var hops = 0;
        while (sib && hops < 10) {
          hops++;
          var cand = __ed_pickBestText(sib, '[class*="nickname"],[class*="author"],[class*="name"],a,span,div', 1, 40);
          cand = __ed_cleanAuthorName(cand);
          if (cand && !__ed_isBadAuthorName(cand)) return cand;

          try {
            var img = sib.querySelector && sib.querySelector('img[src*="wx.qlogo.cn"],img[class*="avatar"],img[class*="head"]');
            if (img) {
              var alt = __ed_cleanAuthorName(img.getAttribute('alt') || img.getAttribute('aria-label') || '');
              if (alt && !__ed_isBadAuthorName(alt)) return alt;
            }
          } catch (e) {}

          sib = sib.previousElementSibling;
        }

        cur = p;
      }
    } catch (e) {}
    return '';
  }

  function __ed_guessTitle(root) {
    root = root || document;
    var t = __ed_pickBestText(root, '.feed-desc,[class*="feed-desc"],.desc,[class*="desc"]', 2, 220);
    if (t && !__ed_isBadTitle(t)) return t;
    var t2 = __ed_pickBestText(root, '[class*="caption"],[class*="title"],[class*="content"]', 2, 220);
    if (t2 && !__ed_isBadTitle(t2)) return t2;
    try {
      var mt = document.querySelector('meta[property="og:title"]') || document.querySelector('meta[name="description"]');
      if (mt && mt.content) {
        var mtc = __ed_trim(mt.content);
        if (mtc && !__ed_isBadTitle(mtc)) return mtc;
      }
    } catch (e) {}
    return '';
  }

  function __ed_guessAuthor(root) {
    root = root || document;
    var a = __ed_pickText(root, [
      '[class*="nickname"]',
      '[class*="author"]',
      '[class*="name"]'
    ], 1, 40);
    a = __ed_cleanAuthorName(a);
    if (a && __ed_isBadAuthorName(a)) a = '';
    if (a) return a;

    try {
      var img = root.querySelector('img[src*="wx.qlogo.cn"],img[class*="avatar"],img[class*="head"]');
      if (img) {
        var alt = __ed_cleanAuthorName(img.getAttribute('alt') || img.getAttribute('aria-label') || '');
        if (alt && !__ed_isBadAuthorName(alt)) return alt;

        var p = img.parentElement;
        for (var d = 0; d < 5 && p; d++) {
          var cand = __ed_pickBestText(p, '[class*="nickname"],[class*="author"],[class*="name"],span,div', 1, 40);
          cand = __ed_cleanAuthorName(cand);
          if (cand && !__ed_isBadAuthorName(cand)) return cand;
          p = p.parentElement;
        }
      }
    } catch (e) {}

    return '';
  }

  function __ed_guessAuthorFromFollowArea(root) {
    root = root || document;
    try {
      var btns = root.querySelectorAll('button,[role="button"]');
      if (!btns || !btns.length) return '';
      for (var i = 0; i < btns.length && i < 60; i++) {
        var b = btns[i];
        if (!b) continue;
        var t = '';
        try { t = __ed_trim((b.innerText || b.textContent || '').replace(/\s+/g, ' ')); } catch (e) { t = ''; }
        if (!t) continue;
        if (t === '关注' || t === '已关注' || t.indexOf('关注') !== -1) {
          var p = b.parentElement;
          for (var d = 0; d < 6 && p; d++) {
            var cand = __ed_pickBestText(p, '[class*="nickname"],[class*="author"],[class*="name"],a,span,div', 1, 40);
            cand = __ed_cleanAuthorName(cand);
            if (cand && !__ed_isBadAuthorName(cand)) return cand;
            p = p.parentElement;
          }
        }
      }
    } catch (e) {}
    return '';
  }

  function __ed_guessAuthorFromProfileLink(root) {
    root = root || document;
    try {
      var links = root.querySelectorAll('a[href*="profile"],a[href*="pages/profile"],a[href*="finder"],a[href*="wxid"],a[href*="username"]');
      if (!links || !links.length) return '';
      for (var i = 0; i < links.length && i < 80; i++) {
        var a = links[i];
        if (!a) continue;
        var txt = '';
        try { txt = __ed_cleanAuthorName(a.innerText || a.textContent || ''); } catch (e) { txt = ''; }
        if (txt && !__ed_isBadAuthorName(txt)) return txt;
      }
    } catch (e) {}
    return '';
  }

  function __ed_guessCreator(root) {
    root = root || document;
    var a0 = __ed_guessCreatorNearDesc(root);
    if (a0) return a0;
    var a1 = __ed_guessAuthorFromFollowArea(root);
    if (a1) return a1;
    var a2 = __ed_guessAuthorFromProfileLink(root);
    if (a2) return a2;
    return __ed_guessAuthor(root);
  }

  function __ed_guessAvatar(root) {
    root = root || document;
    try {
      var img = root.querySelector('img[class*="avatar"],img[class*="head"],img[src*="wx.qlogo.cn"]');
      var src = '';
      try { src = (img && (img.currentSrc || img.src)) ? (img.currentSrc || img.src) : ''; } catch (e) {}
      if (!src && img) {
        try { src = img.getAttribute('data-src') || img.getAttribute('data-original') || img.getAttribute('src') || ''; } catch (e) {}
      }
      src = __ed_normalizeUrl(src);
      if (src) return src;
    } catch (e) {}
    return '';
  }

  function __ed_guessCover(root) {
    root = root || document;
    function __ed_pickUrlFromStyle(el) {
      try {
        if (!el) return '';
        var bg = '';
        try { bg = el.style && el.style.backgroundImage ? el.style.backgroundImage : ''; } catch (e) { bg = ''; }
        if (!bg) {
          try { bg = (window.getComputedStyle ? (getComputedStyle(el).backgroundImage || '') : ''); } catch (e) { bg = ''; }
        }
        if (!bg) return '';
        var m = bg.match(/url\((['"]?)(.*?)\1\)/i);
        if (m && m[2]) return __ed_normalizeUrl(m[2]);
      } catch (e) {}
      return '';
    }
    function __ed_pickUrlFromImg(img) {
      try {
        if (!img) return '';
        var src = '';
        try { src = img.currentSrc || img.src || ''; } catch (e) {}
        if (!src) {
          try { src = img.getAttribute('data-src') || img.getAttribute('data-original') || img.getAttribute('src') || ''; } catch (e) {}
        }
        src = __ed_normalizeUrl(src);
        if (!src) return '';
        if (src.indexOf('wx.qlogo.cn') !== -1) return '';
        return src;
      } catch (e) {}
      return '';
    }

    try {
      var v = root.querySelector('video') || document.querySelector('video');
      if (v) {
        var poster = '';
        try { poster = v.poster || v.getAttribute('poster') || v.getAttribute('data-poster') || ''; } catch (e) {}
        poster = __ed_normalizeUrl(poster);
        if (poster) return poster;
      }
    } catch (e) {}

    try {
      var bgEl = root.querySelector('[class*="cover"],[class*="poster"],[style*="background-image"]');
      var bgUrl = __ed_pickUrlFromStyle(bgEl);
      if (bgUrl) return bgUrl;
    } catch (e) {}

    try {
      var imgs = (root.querySelectorAll && root.querySelectorAll('img')) ? root.querySelectorAll('img') : [];
      for (var i = 0; i < imgs.length; i++) {
        var u0 = __ed_pickUrlFromImg(imgs[i]);
        if (!u0) continue;
        if (u0.indexOf('mmbiz.qpic.cn') !== -1 || u0.indexOf('qpic.cn') !== -1 || u0.indexOf('wximg') !== -1) return u0;
      }
      for (var j = 0; j < imgs.length; j++) {
        var u1 = __ed_pickUrlFromImg(imgs[j]);
        if (u1) return u1;
      }
    } catch (e) {}
    return '';
  }

  function __ed_readVideoMeta(root) {
    root = root || document;
    var meta = { durationMs: 0, width: 0, height: 0 };
    try {
      var v = root.querySelector('video') || document.querySelector('video');
      if (v) {
        var d = Number(v.duration);
        if (isFinite(d) && d > 0) meta.durationMs = Math.floor(d * 1000);
        var w = Number(v.videoWidth), h = Number(v.videoHeight);
        if (w > 0) meta.width = w;
        if (h > 0) meta.height = h;
      }
    } catch (e) {}
    return meta;
  }

  function __ed_collectDomMeta() {
    var root = __ed_getCurrentSlideItem() || document;
    var title = __ed_guessTitle(root);
    try {
      if (title && __ed_isBadTitle(title)) title = '';
    } catch (e) {}
    var author = __ed_guessCreator(root);
    var avatar = __ed_guessAvatar(root);
    var cover = __ed_guessCover(root);
    var vmeta = __ed_readVideoMeta(root);
    var contact = null;
    author = __ed_cleanAuthorName(author);
    if (author && __ed_isBadAuthorName(author)) author = '';
    try {
      var tn = __ed_normText(title);
      var an = __ed_normText(author);
      if (tn && an) {
        if (tn === an) title = '';
        else if (tn.indexOf(an) === 0 && tn.length <= an.length + 2) title = '';
      }
    } catch (e) {}
    if (author || avatar) {
      contact = { nickname: author || '', head_url: avatar || '' };
    }
    return {
      title: title,
      coverUrl: cover,
      contact: contact,
      durationMs: vmeta.durationMs,
      width: vmeta.width,
      height: vmeta.height
    };
  }
