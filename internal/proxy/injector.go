package proxy

import (
	"embed"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const wechatAPITokenHeader = "X-EasyDownload-WeChat-Token"

//go:embed scripts/01_bootstrap.js scripts/02_pending_and_gating.js scripts/03_dom_meta.js scripts/04_network_hooks.js scripts/05_ui_and_video.js
var wechatRuntimeScriptsFS embed.FS

var wechatRuntimeScriptOrder = []string{
	"scripts/01_bootstrap.js",
	"scripts/02_pending_and_gating.js",
	"scripts/03_dom_meta.js",
	"scripts/04_network_hooks.js",
	"scripts/05_ui_and_video.js",
}

var downloadButtonScript = buildWeChatRuntimeScript()

func buildWeChatRuntimeScript() string {
	var b strings.Builder
	b.WriteString("(function() {\n")
	for _, name := range wechatRuntimeScriptOrder {
		data, err := wechatRuntimeScriptsFS.ReadFile(name)
		if err != nil {
			panic("failed to read embedded WeChat runtime script " + name + ": " + err.Error())
		}
		b.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			b.WriteByte('\n')
		}
	}
	b.WriteString("})();\n")
	return b.String()
}

// JSInjector handles JavaScript injection for WeChat video capture.
type JSInjector struct {
	mu           sync.RWMutex
	version      string // Used for JS file version control to force cache refresh
	sessionToken string // Per-session anti-CSRF token for /res-downloader/wechat
	debug        atomic.Bool
}

// NewJSInjector creates a new JSInjector instance.
func NewJSInjector() *JSInjector {
	return &JSInjector{
		version: time.Now().Format("20060102150405"),
	}
}

// Regular expressions for JS injection.
var (
	// Matches accessor getter forms:
	// - get media(){
	// - get media() {
	mediaGetterRegex = regexp.MustCompile(`\bget\s+media\s*(?:\(\s*\))?\s*\{`)

	// Matches both `async finderGetCommentDetail(params) {` and non-async
	// `finderGetCommentDetail(params) {`. Body end is located with a string-,
	// template-, comment-, and regex-aware brace matcher so it stays resilient
	// across WeChat 4.1+/4.2 bundle layouts.
	commentDetailHeaderRegex = regexp.MustCompile(`\b(?:(async)\s+)?finderGetCommentDetail\s*\(([^)]*)\)\s*\{`)

	// Matches JS file links in HTML - src attribute ending with .js
	jsSrcLinkRegex = regexp.MustCompile(`(src\s*=\s*["'][^"']+)\.js(["'])`)
	// Matches JS file links in HTML - href attribute ending with .js
	jsHrefLinkRegex = regexp.MustCompile(`(href\s*=\s*["'][^"']+)\.js(["'])`)

	// Safer JS import rewriting patterns (modeled after wx_channels_download):
	// Only rewrite common import/module patterns rather than replacing every `.js"` substring.
	jsDepRegex              = regexp.MustCompile(`"js/([^"']+)\.js"`)
	jsFromDoubleQuoteRegex  = regexp.MustCompile(`from\s*"([^"]+)\.js"`)
	jsFromSingleQuoteRegex  = regexp.MustCompile(`from\s*'([^']+)\.js'`)
	jsDynImportDoubleRegex  = regexp.MustCompile(`import\(\s*"([^"]+)\.js"\s*\)`)
	jsDynImportSingleRegex  = regexp.MustCompile(`import\(\s*'([^']+)\.js'\s*\)`)
	jsBareImportDoubleRegex = regexp.MustCompile(`\bimport\s*"([^"]+)\.js"`)
	jsBareImportSingleRegex = regexp.MustCompile(`\bimport\s*'([^']+)\.js'`)
)

// SetDebug controls whether the injected runtime emits trace POSTs.
func (ji *JSInjector) SetDebug(enabled bool) {
	ji.debug.Store(enabled)
}

// IsDebug reports whether injected runtime debug tracing is enabled.
func (ji *JSInjector) IsDebug() bool {
	return ji.debug.Load()
}

// GetDownloadButtonScript returns the JavaScript code for download button
// injection and WeChat Channels video capture.
func (ji *JSInjector) GetDownloadButtonScript() string {
	var b strings.Builder
	if ji.IsDebug() {
		b.WriteString("window.__easydownload_debug__=true;\n")
	} else {
		b.WriteString("window.__easydownload_debug__=false;\n")
	}
	if token := ji.GetSessionToken(); token != "" {
		b.WriteString("window.__easydownload_token__=")
		b.WriteString(strconv.Quote(token))
		b.WriteString(";\n")
	}
	b.WriteString(downloadButtonScript)
	return b.String()
}

var wechatFeedMediaMarkers = []string{
	"objectDesc",
	"_media",
	"decodeKey",
	"urlToken",
	"mediaType",
	"coverUrl",
	"fileFormat",
	"finder",
}

func isWeChatFeedMediaGetter(src string, matchStart, closeBrace int, body string) bool {
	for _, marker := range wechatFeedMediaMarkers {
		if strings.Contains(body, marker) {
			return true
		}
	}
	// Fallback: check immediate enclosing class/object neighborhood for WeChat feed fields
	// while avoiding unrelated DOM/CSS `get media()` getters.
	winStart := matchStart - 256
	if winStart < 0 {
		winStart = 0
	}
	winEnd := closeBrace + 256
	if winEnd > len(src) {
		winEnd = len(src)
	}
	neighborhood := src[winStart:winEnd]
	return strings.Contains(neighborhood, "objectDesc") || strings.Contains(neighborhood, "finderGetCommentDetail")
}

// InjectMediaCapture injects capture code into WeChat feed `get media()` getters
// while leaving unrelated `get media()` getters untouched.
func (ji *JSInjector) InjectMediaCapture(jsContent string) string {
	if !mediaGetterRegex.MatchString(jsContent) {
		return jsContent
	}

	const injectedBodyPrefix = `
try{
	var __ed_obj = this && (this.objectDesc || this);
	if(__ed_obj && __ed_obj.media && __ed_obj.media.length && (__ed_obj.media[0].url || __ed_obj.media[0].decodeKey || __ed_obj.media[0].urlToken)){
		var _contact = this.contact || __ed_obj.contact || null;
		if(window.__easydownload_updateVideo__){
			window.__easydownload_updateVideo__(__ed_obj, _contact, { source: 'media_getter' });
		}else{
			var _payload = {
				media: __ed_obj.media,
				description: __ed_obj.description,
				contact: _contact
			};
			fetch("/res-downloader/wechat?type=1", {
				method: "POST",
				headers: {
					"Content-Type": "application/json",
					"X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
				},
				body: JSON.stringify(_payload),
			});
		}
		if(window.__easydownload_trace__){
			window.__easydownload_trace__('media:getter:hit', { hasDesc: !!__ed_obj.description, hasUrl: !!(__ed_obj.media && __ed_obj.media[0] && __ed_obj.media[0].url) });
		}
	}else if(this && this.objectDesc){
		if(window.__easydownload_tryUpdateFromAny__){
			window.__easydownload_tryUpdateFromAny__(this.objectDesc, 'media:getter');
		}
		if(window.__easydownload_trace__){
			window.__easydownload_trace__('media:getter:miss', { hasObjectDesc: true });
		}
	}
}catch(e){};`

	var out strings.Builder
	cursor := 0
	searchStart := 0
	modified := false

	for searchStart < len(jsContent) {
		loc := mediaGetterRegex.FindStringIndex(jsContent[searchStart:])
		if loc == nil {
			break
		}
		matchStart := searchStart + loc[0]
		matchEnd := searchStart + loc[1]
		openBrace := matchEnd - 1
		if matchStart > 0 && jsContent[matchStart-1] == '.' {
			searchStart = matchEnd
			continue
		}

		closeBrace := findMatchingBrace(jsContent, openBrace)
		if closeBrace == -1 {
			searchStart = matchEnd
			continue
		}

		body := jsContent[openBrace+1 : closeBrace]
		if !isWeChatFeedMediaGetter(jsContent, matchStart, closeBrace, body) {
			searchStart = matchEnd
			continue
		}

		if !modified {
			out.Grow(len(jsContent) + 1024)
			modified = true
		}
		out.WriteString(jsContent[cursor:matchEnd])
		out.WriteString(injectedBodyPrefix)
		cursor = matchEnd
		searchStart = matchEnd
	}

	if !modified {
		return jsContent
	}
	out.WriteString(jsContent[cursor:])
	return out.String()
}

func isJSIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == '$'
}

func isJSIdentPart(b byte) bool {
	return isJSIdentStart(b) || (b >= '0' && b <= '9')
}

func isRegexPrefixKeyword(word string) bool {
	switch word {
	case "return", "case", "throw", "else", "do", "in", "instanceof", "typeof", "void", "delete", "new", "yield", "await", "of":
		return true
	default:
		return false
	}
}

// findMatchingBrace locates the closing '}' that balances the opening '{' at openIdx
// while skipping JS string literals, template literals (with nested ${...} expressions),
// single/multi-line comments, and JS regular expression literals (/.../).
func findMatchingBrace(src string, openIdx int) int {
	if openIdx < 0 || openIdx >= len(src) || src[openIdx] != '{' {
		return -1
	}

	const (
		stateCode = iota
		stateSingleQuote
		stateDoubleQuote
		stateTemplate
		stateLineComment
		stateBlockComment
		stateRegex
	)

	state := stateCode
	depth := 1
	canStartRegex := true
	inRegexClass := false
	// Track brace depths belonging to active template literal ${...} interpolations.
	var templateExprDepths []int

	for i := openIdx + 1; i < len(src); i++ {
		ch := src[i]
		switch state {
		case stateCode:
			if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '\f' || ch == '\v' {
				continue
			}
			if isJSIdentStart(ch) {
				start := i
				for i+1 < len(src) && isJSIdentPart(src[i+1]) {
					i++
				}
				word := src[start : i+1]
				canStartRegex = isRegexPrefixKeyword(word)
				continue
			}
			if ch >= '0' && ch <= '9' {
				for i+1 < len(src) && (isJSIdentPart(src[i+1]) || src[i+1] == '.') {
					i++
				}
				canStartRegex = false
				continue
			}

			switch ch {
			case '\'':
				state = stateSingleQuote
				canStartRegex = false
			case '"':
				state = stateDoubleQuote
				canStartRegex = false
			case '`':
				state = stateTemplate
				canStartRegex = false
			case '/':
				if i+1 < len(src) && src[i+1] == '/' {
					state = stateLineComment
					i++
				} else if i+1 < len(src) && src[i+1] == '*' {
					state = stateBlockComment
					i++
				} else if canStartRegex {
					state = stateRegex
					inRegexClass = false
				} else {
					// Division operator; expression expected next.
					canStartRegex = true
				}
			case '{':
				depth++
				canStartRegex = true
			case '}':
				if len(templateExprDepths) > 0 && templateExprDepths[len(templateExprDepths)-1] == depth {
					templateExprDepths = templateExprDepths[:len(templateExprDepths)-1]
					depth--
					state = stateTemplate
					canStartRegex = false
				} else {
					depth--
					if depth == 0 {
						return i
					}
					canStartRegex = true
				}
			case ')', ']', '.':
				canStartRegex = false
			case '+', '-':
				if i+1 < len(src) && src[i+1] == ch {
					// ++ / -- postfix or prefix operator; do not treat following '/' as regex.
					i++
					canStartRegex = false
				} else {
					canStartRegex = true
				}
			case '(', '[', ',', ';', ':', '?', '=', '!', '&', '|', '^', '~', '*', '%', '<', '>':
				canStartRegex = true
			default:
				canStartRegex = false
			}

		case stateSingleQuote:
			if ch == '\\' {
				i++
			} else if ch == '\'' {
				state = stateCode
				canStartRegex = false
			}

		case stateDoubleQuote:
			if ch == '\\' {
				i++
			} else if ch == '"' {
				state = stateCode
				canStartRegex = false
			}

		case stateTemplate:
			if ch == '\\' {
				i++
			} else if ch == '`' {
				state = stateCode
				canStartRegex = false
			} else if ch == '$' && i+1 < len(src) && src[i+1] == '{' {
				depth++
				templateExprDepths = append(templateExprDepths, depth)
				state = stateCode
				canStartRegex = true
				i++
			}

		case stateLineComment:
			if ch == '\n' {
				state = stateCode
			}

		case stateBlockComment:
			if ch == '*' && i+1 < len(src) && src[i+1] == '/' {
				state = stateCode
				i++
			}

		case stateRegex:
			if ch == '\\' {
				i++
			} else if ch == '[' {
				inRegexClass = true
			} else if ch == ']' {
				inRegexClass = false
			} else if ch == '/' && !inRegexClass {
				state = stateCode
				canStartRegex = false
			} else if ch == '\n' || ch == '\r' {
				// Regex literals cannot contain unescaped newlines; recover to code state.
				state = stateCode
				canStartRegex = true
			}
		}
	}
	return -1
}

type commentDetailMatch struct {
	start     int
	end       int
	isAsync   bool
	params    string
	bodyStart int
	bodyEnd   int
}

func findCommentDetailMethod(src string, from int) (commentDetailMatch, bool) {
	if from < 0 || from >= len(src) {
		return commentDetailMatch{}, false
	}
	searchStart := from
	for searchStart < len(src) {
		loc := commentDetailHeaderRegex.FindStringSubmatchIndex(src[searchStart:])
		if loc == nil {
			return commentDetailMatch{}, false
		}
		matchStart := searchStart + loc[0]
		openBrace := searchStart + loc[1] - 1
		if matchStart > 0 && src[matchStart-1] == '.' {
			searchStart = openBrace + 1
			continue
		}
		closeBrace := findMatchingBrace(src, openBrace)
		if closeBrace == -1 {
			searchStart = openBrace + 1
			continue
		}
		isAsync := loc[2] != -1 && loc[3] != -1
		return commentDetailMatch{
			start:     matchStart,
			end:       closeBrace + 1,
			isAsync:   isAsync,
			params:    src[searchStart+loc[4] : searchStart+loc[5]],
			bodyStart: openBrace + 1,
			bodyEnd:   closeBrace,
		}, true
	}
	return commentDetailMatch{}, false
}

const commentCaptureReportSnippet = `
								try {
									if(window.__easydownload_tryUpdateFromAny__){
										window.__easydownload_tryUpdateFromAny__(res, 'comment');
									}else{
										var _od = res?.data?.object?.objectDesc || res?.data?.object?.object?.objectDesc || null;
										if (_od) {
											var _contact = res?.data?.object?.contact || res?.data?.object?.object?.contact || null;
											if (window.__easydownload_updateVideo__) {
												window.__easydownload_updateVideo__(_od, _contact, { source: 'comment' });
											} else {
												var _payload = {
													media: _od.media,
													description: _od.description,
													contact: _contact
												};
												fetch("/res-downloader/wechat?type=2", {
												  method: "POST",
												  headers: {
												    "Content-Type": "application/json",
												    "X-EasyDownload-WeChat-Token": (window.__easydownload_token__ || "")
												  },
												  body: JSON.stringify(_payload),
												});
											}
										}
									}
									if(window.__easydownload_trace__){
										window.__easydownload_trace__('comment:called', { hasRes: !!res });
									}
								} catch (e) {}`

// InjectCommentCapture injects capture code into both `async finderGetCommentDetail`
// and non-`async` `finderGetCommentDetail` methods.
func (ji *JSInjector) InjectCommentCapture(jsContent string) string {
	first, ok := findCommentDetailMethod(jsContent, 0)
	if !ok {
		return jsContent
	}

	var out strings.Builder
	out.Grow(len(jsContent) + 1024)

	cursor := 0
	match := first
	for {
		out.WriteString(jsContent[cursor:match.start])
		body := jsContent[match.bodyStart:match.bodyEnd]
		if match.isAsync {
			out.WriteString("async finderGetCommentDetail(")
			out.WriteString(match.params)
			out.WriteString(`) {
								var res = await (async () => {
									`)
			out.WriteString(body)
			out.WriteString(`
								})();`)
			out.WriteString(commentCaptureReportSnippet)
			out.WriteString(`
								return res;
							}`)
		} else {
			out.WriteString("finderGetCommentDetail(")
			out.WriteString(match.params)
			out.WriteString(`) {
								var __ed_report = function(res) {`)
			out.WriteString(commentCaptureReportSnippet)
			out.WriteString(`
								};
								var res = (() => {
									`)
			out.WriteString(body)
			out.WriteString(`
								})();
								if (res && typeof res.then === "function") {
									return res.then(function(r) { __ed_report(r); return r; });
								}
								__ed_report(res);
								return res;
							}`)
		}

		cursor = match.end
		next, hasNext := findCommentDetailMethod(jsContent, cursor)
		if !hasNext {
			break
		}
		match = next
	}
	out.WriteString(jsContent[cursor:])
	return out.String()
}

// AddVersionToJSLinks adds version query parameter to ALL JS links in HTML.
func (ji *JSInjector) AddVersionToJSLinks(htmlContent string) string {
	v := "?v=" + ji.GetVersion()
	result := jsSrcLinkRegex.ReplaceAllString(htmlContent, `$1.js`+v+`$2`)
	result = jsHrefLinkRegex.ReplaceAllString(result, `$1.js`+v+`$2`)
	return result
}

// AddVersionToJSImports adds version parameter to .js references inside JS content.
func (ji *JSInjector) AddVersionToJSImports(jsContent string) string {
	v := "?v=" + ji.GetVersion()

	result := jsContent
	result = jsDepRegex.ReplaceAllString(result, `"js/$1.js`+v+`"`)
	result = jsFromDoubleQuoteRegex.ReplaceAllString(result, `from "$1.js`+v+`"`)
	result = jsFromSingleQuoteRegex.ReplaceAllString(result, `from '$1.js`+v+`'`)
	result = jsDynImportDoubleRegex.ReplaceAllString(result, `import("$1.js`+v+`")`)
	result = jsDynImportSingleRegex.ReplaceAllString(result, `import('$1.js`+v+`')`)
	result = jsBareImportDoubleRegex.ReplaceAllString(result, `import "$1.js`+v+`"`)
	result = jsBareImportSingleRegex.ReplaceAllString(result, `import '$1.js`+v+`'`)
	return result
}

// ShouldProcessJSForVersioning checks if a JS file should have its imports versioned.
func (ji *JSInjector) ShouldProcessJSForVersioning(path string) bool {
	return strings.HasSuffix(strings.Split(path, "?")[0], ".js") &&
		strings.Contains(path, "v="+ji.GetVersion())
}

// IsTargetJSFile checks if the given path is a target JS file that needs injection.
func (ji *JSInjector) IsTargetJSFile(path string) bool {
	return strings.Contains(path, "virtual_svg-icons-register") &&
		strings.HasSuffix(strings.Split(path, "?")[0], ".js")
}

// InjectAll applies all injection methods to the JS content.
func (ji *JSInjector) InjectAll(jsContent string) string {
	result := ji.InjectMediaCapture(jsContent)
	result = ji.InjectCommentCapture(result)
	return result
}

// GetVersion returns the current version string.
func (ji *JSInjector) GetVersion() string {
	ji.mu.RLock()
	defer ji.mu.RUnlock()
	return ji.version
}

// SetVersion sets a custom version string (useful for testing).
func (ji *JSInjector) SetVersion(version string) {
	ji.mu.Lock()
	defer ji.mu.Unlock()
	ji.version = version
}

// GetSessionToken returns the per-session anti-CSRF token injected into WeChat pages.
func (ji *JSInjector) GetSessionToken() string {
	ji.mu.RLock()
	defer ji.mu.RUnlock()
	return ji.sessionToken
}

// SetSessionToken sets the per-session anti-CSRF token injected into WeChat pages.
func (ji *JSInjector) SetSessionToken(token string) {
	ji.mu.Lock()
	defer ji.mu.Unlock()
	ji.sessionToken = strings.TrimSpace(token)
}

// HasMediaGetter checks if the JS content contains the media getter syntax.
func HasMediaGetter(jsContent string) bool {
	return mediaGetterRegex.MatchString(jsContent)
}

// HasCommentDetail checks if the JS content contains the finderGetCommentDetail method.
func HasCommentDetail(jsContent string) bool {
	_, ok := findCommentDetailMethod(jsContent, 0)
	return ok
}
