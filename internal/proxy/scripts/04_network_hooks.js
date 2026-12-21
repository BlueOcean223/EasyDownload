  function __ed_isStaticLike(url) {
    try { url = String(url || ''); } catch (e) { return true; }
    var u = url.split('#')[0].split('?')[0];
    if (/\.(js|css|png|jpe?g|gif|webp|svg|ico|woff2?|ttf|eot)(\/)?$/i.test(u)) return true;
    if (/\.(mp4|m3u8|ts|aac|mp3)(\/)?$/i.test(u)) return true;
    return false;
  }

  // Heuristic: inspect likely Finder/Channels API responses (conservative but robust for 4.1+)
  function __ed_shouldInspectUrl(url) {
    if (!url) return false;
    try { url = String(url); } catch (e) { return false; }
    if (url.indexOf('/res-downloader/wechat') !== -1) return false;
    if (url.indexOf('/web/report-') !== -1) return false;
    if (__ed_isStaticLike(url)) return false;
    if (url.indexOf('finder.video.qq.com') !== -1) return false;
    if (url.indexOf('findermp.video.qq.com') !== -1) return false;
    if (url.indexOf('mpvideo.qpic.cn') !== -1) return false;

    if (url[0] === '/') return true;
    if (url.indexOf('channels.weixin.qq.com') !== -1) return true;
    if (url.indexOf('szextshort.weixin.qq.com') !== -1) return true;
    if (url.indexOf('pc_finder') !== -1) return true;
    if (url.indexOf('micromsg-bin') !== -1 && url.indexOf('finder') !== -1) return true;
    if (url.indexOf('finder') !== -1 && (url.indexOf('comment') !== -1 || url.indexOf('detail') !== -1)) return true;
    return false;
  }

  function __ed_tryParseJson(text) {
    if (!text) return null;
    if (typeof text !== 'string') return null;
    var first = text.trim()[0];
    if (first !== '{' && first !== '[') return null;
    try { return JSON.parse(text); } catch (e) { return null; }
  }

  function __ed_findObjectDescDeep(root) {
    var maxNodes = 2500;
    var nodes = 0;
    var maxDepth = 7;

    function isMediaList(media) {
      return media && media.length && media[0] && (media[0].url || media[0].urlToken || media[0].decodeKey);
    }
    function looksLikeObjectDesc(od) {
      return od && isMediaList(od.media);
    }

    function visit(node, depth, parent) {
      if (!node || depth > maxDepth) return null;
      nodes++;
      if (nodes > maxNodes) return null;

      if (node.objectDesc && looksLikeObjectDesc(node.objectDesc)) {
        var ct = node.contact || (node.objectDesc && node.objectDesc.contact) || null;
        return { objectDesc: node.objectDesc, contact: ct || null };
      }
      if (looksLikeObjectDesc(node)) {
        var ct2 = node.contact || (parent && parent.contact) || null;
        return { objectDesc: node, contact: ct2 || null };
      }

      if (Array.isArray(node)) {
        for (var i = 0; i < node.length; i++) {
          var r = visit(node[i], depth + 1, node);
          if (r) return r;
        }
        return null;
      }

      if (typeof node === 'object') {
        for (var k in node) {
          if (!Object.prototype.hasOwnProperty.call(node, k)) continue;
          if (k === 'rawData' || k === 'html' || k === 'text' || k === 'buffer' || k === 'base64' || k === 'svg') continue;
          var v = node[k];
          if (typeof v === 'string' && v.length > 200000) continue;
          var r2 = visit(v, depth + 1, node);
          if (r2) return r2;
        }
      }
      return null;
    }

    return visit(root, 0, null);
  }

  function __ed_extractObjectDescAndContact(payload) {
    if (!payload) return null;
    var objDesc = null;
    var contact = null;

    if (payload.data && payload.data.object) {
      if (payload.data.object.objectDesc) objDesc = payload.data.object.objectDesc;
      if (payload.data.object.contact) contact = payload.data.object.contact;
      if (!objDesc && payload.data.object.object && payload.data.object.object.objectDesc) {
        objDesc = payload.data.object.object.objectDesc;
      }
      if (!contact && payload.data.object.object && payload.data.object.object.contact) {
        contact = payload.data.object.object.contact;
      }
    }

    if (!objDesc && payload.data && payload.data.objectDesc) objDesc = payload.data.objectDesc;
    if (!objDesc && payload.objectDesc) objDesc = payload.objectDesc;
    if (!contact && payload.data && payload.data.contact) contact = payload.data.contact;
    if (!contact && payload.contact) contact = payload.contact;
    if (objDesc && objDesc.contact && !contact) contact = objDesc.contact;

    if (objDesc && typeof objDesc === 'string') {
      var parsed = __ed_tryParseJson(objDesc);
      if (parsed) objDesc = parsed;
    }

    if (!objDesc) {
      var deep = __ed_findObjectDescDeep(payload);
      if (deep && deep.objectDesc) {
        objDesc = deep.objectDesc;
        if (!contact) contact = deep.contact || null;
      }
    }

    if (!objDesc) return null;
    return { objectDesc: objDesc, contact: contact || null };
  }

  function __ed_tryUpdateFromPayload(payload, fromUrl, meta) {
    try {
      var extracted = __ed_extractObjectDescAndContact(payload);
      if (!extracted || !extracted.objectDesc) return false;
      var od = extracted.objectDesc;
      if (!od.media || !od.media.length) return false;
      if (window.__easydownload_updateVideo__) {
        var m = meta || {};
        if (!m.source) m.source = 'payload';
        if (fromUrl && !m.fromUrl) m.fromUrl = fromUrl;
        window.__easydownload_updateVideo__(od, extracted.contact, m);
        __ed_log('[EasyDownload][hook] updateVideo from', fromUrl || '', od.description || '');
        return true;
      }
      return false;
    } catch (e) {
      return false;
    }
  }

  window.__easydownload_tryUpdateFromAny__ = function(anyObj, hint) {
    try {
      if (typeof anyObj === 'string') {
        var s = anyObj.trim();
        if (s && (s[0] === '{' || s[0] === '[')) {
          try { anyObj = JSON.parse(s); } catch (e) {}
        }
      }

      var extracted = __ed_findObjectDescDeep(anyObj);
      if (extracted && extracted.objectDesc && window.__easydownload_updateVideo__) {
        window.__easydownload_updateVideo__(extracted.objectDesc, extracted.contact, { source: String(hint || 'any') });
        if (window.__easydownload_trace__) {
          window.__easydownload_trace__('tryUpdateFromAny:hit', { hint: hint || '', desc: extracted.objectDesc.description || '' });
        }
        return true;
      }
    } catch (e) {}
    return false;
  };

  function __ed_hookFetch() {
    if (window.__easydownload_fetch_hooked__) return;
    window.__easydownload_fetch_hooked__ = true;
    if (!window.fetch) return;

    var __origFetch = window.fetch;
    window.fetch = function(input, init) {
      var url = '';
      try {
        if (typeof input === 'string') url = input;
        else if (input && input.url) url = input.url;
      } catch (e) {}

      var p = __origFetch.apply(this, arguments);
      return Promise.resolve(p).then(function(resp) {
        try {
          if (!resp || !__ed_shouldInspectUrl(url) || !resp.clone) return resp;
          var ct = '';
          try { ct = (resp.headers && resp.headers.get) ? (resp.headers.get('content-type') || '') : ''; } catch (e) {}
          if (ct.indexOf('json') !== -1) {
            resp.clone().json().then(function(data) {
              __ed_tryUpdateFromPayload(data, url, { source: 'fetch', fromUrl: url || '' });
            }).catch(function() {});
          } else {
            resp.clone().text().then(function(text) {
              var data = __ed_tryParseJson(text);
              if (data) __ed_tryUpdateFromPayload(data, url, { source: 'fetch', fromUrl: url || '' });
            }).catch(function() {});
          }
        } catch (e) {}
        return resp;
      });
    };
  }

  function __ed_hookXHR() {
    if (window.__easydownload_xhr_hooked__) return;
    window.__easydownload_xhr_hooked__ = true;
    if (!window.XMLHttpRequest) return;

    var XHR = window.XMLHttpRequest;
    var __origOpen = XHR.prototype.open;
    var __origSend = XHR.prototype.send;

    XHR.prototype.open = function(method, url) {
      try { this.__easydownload_url__ = url; } catch (e) {}
      return __origOpen.apply(this, arguments);
    };

    XHR.prototype.send = function(body) {
      try {
        var xhr = this;
        xhr.addEventListener('load', function() {
          try {
            var url = xhr.__easydownload_url__ || '';
            if (!__ed_shouldInspectUrl(url)) return;
            if (xhr.responseType === 'json' && xhr.response) {
              __ed_tryUpdateFromPayload(xhr.response, url, { source: 'xhr', fromUrl: url || '' });
              return;
            }
            var text = '';
            if (xhr.responseType === '' || xhr.responseType === 'text' || typeof xhr.responseType === 'undefined') {
              text = xhr.responseText;
            }
            var data = __ed_tryParseJson(text);
            if (data) __ed_tryUpdateFromPayload(data, url, { source: 'xhr', fromUrl: url || '' });
          } catch (e) {}
        });
      } catch (e) {}
      return __origSend.apply(this, arguments);
    };
  }

  function __ed_hookWorkerMessages() {
    if (window.__easydownload_worker_hooked__) return;
    window.__easydownload_worker_hooked__ = true;
    try {
      if (typeof window.Worker !== 'function') return;
      var proto = window.Worker && window.Worker.prototype;
      if (!proto || !proto.addEventListener) return;

      var __origAdd = proto.addEventListener;
      if (!proto.__easydownload_add_patched__) {
        proto.__easydownload_add_patched__ = true;
        proto.addEventListener = function(type, listener, options) {
          try {
            if (String(type) === 'message' && typeof listener === 'function') {
              var wrapped = function(ev) {
                try { __ed_handleWorkerMessage(ev); } catch (e) {}
                return listener.call(this, ev);
              };
              return __origAdd.call(this, type, wrapped, options);
            }
          } catch (e) {}
          return __origAdd.apply(this, arguments);
        };
      }

      try {
        var d = Object.getOwnPropertyDescriptor(proto, 'onmessage');
        if (d && d.configurable && typeof d.set === 'function' && !proto.__easydownload_onmessage_patched__) {
          proto.__easydownload_onmessage_patched__ = true;
          var __origSet = d.set;
          var __origGet = d.get;
          Object.defineProperty(proto, 'onmessage', {
            configurable: true,
            enumerable: d.enumerable,
            get: function() {
              try { return __origGet ? __origGet.call(this) : undefined; } catch (e) { return undefined; }
            },
            set: function(fn) {
              try {
                if (typeof fn === 'function') {
                  var self = this;
                  var wrapped = function(ev) {
                    try { __ed_handleWorkerMessage(ev); } catch (e) {}
                    return fn.call(self, ev);
                  };
                  return __origSet.call(this, wrapped);
                }
              } catch (e) {}
              return __origSet.call(this, fn);
            }
          });
        }
      } catch (e) {}
    } catch (e) {}
  }

  function __ed_handleWorkerMessage(ev) {
    try {
      if (!ev) return;
      var data = ev.data;
      if (!data) return;

      try {
        if (!window.__easydownload_store__.worker) {
          window.__easydownload_store__.worker = { seed: null, lastUrlByPageKey: {}, lastTsByPageKey: {} };
        }
        var wk = window.__easydownload_store__.worker;

        if (data && typeof data === 'object' && data.seed != null) {
          try { wk.seed = String(data.seed); } catch (e) {}
        }

        var u = null;
        if (data && typeof data === 'object' && data.url && typeof data.url === 'string') {
          u = data.url;
        }

        if (u && (
          (u.indexOf('finder.video.qq.com') !== -1 || u.indexOf('findermp.video.qq.com') !== -1) &&
          u.indexOf('stodownload') !== -1 &&
          u.indexOf('encfilekey=') !== -1 &&
          u.indexOf('startIdx=') === -1 &&
          u.indexOf('size=') === -1
        )) {
          if (!__ed_recentlyFocused()) return;

          var pk = __ed_getPageKey() || '';
          if (!wk.lastUrlByPageKey) wk.lastUrlByPageKey = {};
          if (!wk.lastTsByPageKey) wk.lastTsByPageKey = {};

          var key = pk || '__nokey__';
          var lastU = wk.lastUrlByPageKey[key] || '';
          var lastT = Number(wk.lastTsByPageKey[key] || 0);
          var now = __ed_now();

          if (lastU !== u && (now - lastT) > 600) {
            wk.lastUrlByPageKey[key] = u;
            wk.lastTsByPageKey[key] = now;

            var seed = wk.seed;
            if (seed) {
              var fake = {
                description: '',
                media: [{
                  url: u,
                  urlToken: '',
                  decodeKey: seed,
                  coverUrl: '',
                  fileSize: 0,
                  mediaType: 4,
                  spec: []
                }]
              };
              if (window.__easydownload_updateVideo__) {
                window.__easydownload_updateVideo__(fake, null, { source: 'worker' });
                if (window.__easydownload_trace__) {
                  window.__easydownload_trace__('worker:url_seed:hit', { hasSeed: true, url: u.slice(0, 120) });
                }
              }
            } else if (window.__easydownload_trace__) {
              window.__easydownload_trace__('worker:url_seed:miss_seed', { url: u.slice(0, 120) });
            }
          }
        }
      } catch (e) {}

      var summary = null;
      if (window.__easydownload_debug__) {
        try {
          summary = { t: typeof data };
          if (data && data.constructor && data.constructor.name) summary.ctor = data.constructor.name;
          if (typeof data === 'string') {
            summary.len = data.length;
            summary.sample = data.slice(0, 160);
          } else if (Array.isArray(data)) {
            summary.len = data.length;
            summary.sample = data.slice(0, 3);
          } else if (data && typeof data === 'object') {
            if (typeof data.byteLength === 'number') summary.byteLength = data.byteLength;
            if (data.buffer && typeof data.buffer.byteLength === 'number') summary.bufferByteLength = data.buffer.byteLength;
            try { summary.keys = Object.keys(data).slice(0, 20); } catch (e) {}
          }
        } catch (e) {}
      }

      if (window.__easydownload_tryUpdateFromAny__) {
        var hit = window.__easydownload_tryUpdateFromAny__(data, 'worker:message');
        if (hit && window.__easydownload_trace__) {
          window.__easydownload_trace__('worker:message:hit', summary);
        } else if (!hit && window.__easydownload_trace__) {
          window.__easydownload_trace__('worker:message:miss', summary);
        }
      }
    } catch (e) {}
  }
