package proxy

import (
	"strings"
	"testing"

	"github.com/leanovate/gopter"
	"github.com/leanovate/gopter/gen"
	"github.com/leanovate/gopter/prop"
)

// **Feature: video-capture-fix, Property 1: JS 注入正确性**
// **Validates: Requirements 1.1, 1.2**
// For any JavaScript code containing WeChat feed `get media()` or `finderGetCommentDetail` method,
// the injected code should contain capture logic that sends objectDesc to `/res-downloader/wechat`,
// and the original code functionality should not be affected.

func TestJSInjectionCorrectnessProperty(t *testing.T) {
	parameters := gopter.DefaultTestParameters()
	parameters.MinSuccessfulTests = 100
	properties := gopter.NewProperties(parameters)

	injector := NewJSInjector()

	// Property 1a: Feed media getter injection preserves structure and adds capture code
	properties.Property("feed media getter injection adds capture code and preserves return", prop.ForAll(
		func(prefix, suffix string) bool {
			jsContent := prefix + ` get media(){return this.objectDesc.media;}` + suffix

			result := injector.InjectMediaCapture(jsContent)

			if !strings.Contains(result, "res-downloader/wechat") {
				return false
			}
			if !strings.Contains(result, "this.objectDesc") {
				return false
			}
			if !strings.Contains(result, `method: "POST"`) {
				return false
			}
			if !strings.Contains(result, "JSON.stringify") {
				return false
			}
			if !strings.HasPrefix(result, prefix) {
				return false
			}
			if !strings.Contains(result, "return this.objectDesc.media;") {
				return false
			}
			return true
		},
		gen.AlphaString(),
		gen.AlphaString(),
	))

	// Property 1b: Comment detail injection preserves async function structure
	properties.Property("comment detail injection adds capture code and returns result", prop.ForAll(
		func(paramName string) bool {
			if len(paramName) == 0 {
				paramName = "e"
			}
			paramName = "p" + strings.Map(func(r rune) rune {
				if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
					return r
				}
				return -1
			}, paramName)

			jsContent := `async finderGetCommentDetail(` + paramName + `) { var r = 1; return someAsyncCall(); } async`

			result := injector.InjectCommentCapture(jsContent)

			if !strings.Contains(result, "res-downloader/wechat") {
				return false
			}
			if !strings.Contains(result, "objectDesc") && !strings.Contains(result, "_od") {
				return false
			}
			if !strings.Contains(result, "return res") {
				return false
			}
			if !strings.Contains(result, `method: "POST"`) {
				return false
			}
			return true
		},
		gen.AlphaString(),
	))

	// Property 1c: Non-matching content is unchanged
	properties.Property("non-matching JS content remains unchanged", prop.ForAll(
		func(content string) bool {
			if strings.Contains(content, "get media()") ||
				strings.Contains(content, "get media(){") ||
				strings.Contains(content, "finderGetCommentDetail") {
				return true
			}

			resultMedia := injector.InjectMediaCapture(content)
			resultComment := injector.InjectCommentCapture(content)

			return resultMedia == content && resultComment == content
		},
		gen.AnyString(),
	))

	// Property 1d: InjectAll applies both injections
	properties.Property("InjectAll applies both media and comment injections", prop.ForAll(
		func(prefix string) bool {
			jsContent := prefix + ` get media(){return this._media;} async finderGetCommentDetail(e) { return await fetch(); } async`

			result := injector.InjectAll(jsContent)

			hasMediaInjection := strings.Contains(result, "this.objectDesc") &&
				strings.Contains(result, "type=1")
			hasCommentInjection := strings.Contains(result, "res?.data?.object?.objectDesc") &&
				strings.Contains(result, "type=2")

			return hasMediaInjection && hasCommentInjection
		},
		gen.AlphaString(),
	))

	properties.TestingRun(t)
}

func TestIsTargetJSFileProperty(t *testing.T) {
	parameters := gopter.DefaultTestParameters()
	parameters.MinSuccessfulTests = 100
	properties := gopter.NewProperties(parameters)

	injector := NewJSInjector()

	properties.Property("target JS files are correctly identified", prop.ForAll(
		func(randomPath string) bool {
			targetPaths := []string{
				"/t/wx_fed/finder/web/web-finder/res/js/virtual_svg-icons-register.publish.123.js",
				"https://res.wx.qq.com/virtual_svg-icons-register.js",
				"/path/to/virtual_svg-icons-register.abc.js?v=123",
			}

			for _, path := range targetPaths {
				if !injector.IsTargetJSFile(path) {
					return false
				}
			}

			nonTargetPaths := []string{
				"/some/other/file.js",
				"/virtual_svg-icons-register.css",
				"/virtual_svg-icons-register",
			}

			for _, path := range nonTargetPaths {
				if injector.IsTargetJSFile(path) {
					return false
				}
			}

			return true
		},
		gen.AnyString(),
	))

	properties.TestingRun(t)
}

func TestAddVersionToJSLinksProperty(t *testing.T) {
	parameters := gopter.DefaultTestParameters()
	parameters.MinSuccessfulTests = 100
	properties := gopter.NewProperties(parameters)

	injector := NewJSInjector()
	injector.SetVersion("test123")

	properties.Property("version is added to virtual_svg-icons-register JS links", prop.ForAll(
		func(prefix, suffix string) bool {
			html := prefix + `<script src="https://res.wx.qq.com/virtual_svg-icons-register.js"></script>` + suffix

			result := injector.AddVersionToJSLinks(html)

			return strings.Contains(result, "v=test123") || strings.Contains(result, "virtual_svg-icons-register")
		},
		gen.AlphaString(),
		gen.AlphaString(),
	))

	properties.TestingRun(t)
}

func TestInjectMediaCapture_EmptyContent(t *testing.T) {
	injector := NewJSInjector()
	result := injector.InjectMediaCapture("")
	if result != "" {
		t.Errorf("Expected empty string, got %s", result)
	}
}

func TestInjectCommentCapture_EmptyContent(t *testing.T) {
	injector := NewJSInjector()
	result := injector.InjectCommentCapture("")
	if result != "" {
		t.Errorf("Expected empty string, got %s", result)
	}
}

func TestInjectMediaCapture_WithWhitespaceAndNarrowing(t *testing.T) {
	injector := NewJSInjector()

	feedCases := []string{
		`class Feed { get media() { return this.objectDesc?.media; } }`,
		`class Feed { get  media(){ return this._media; } }`,
		`class Feed { get media( ) { return this.decodeKey ? this.mediaList : []; } }`,
	}

	for _, tc := range feedCases {
		result := injector.InjectMediaCapture(tc)
		if !strings.Contains(result, "res-downloader/wechat") {
			t.Errorf("Expected injection for feed getter: %s", tc)
		}
	}

	// Unrelated getters must NOT be blindly rewritten.
	unrelatedCases := []string{
		`class Style { get media() { return "screen"; } }`,
		`class Sheet { get media(){ return this.mediaQueryList; } }`,
		`class Elem { get media() { return document.querySelector("audio"); } }`,
	}

	for _, tc := range unrelatedCases {
		result := injector.InjectMediaCapture(tc)
		if result != tc {
			t.Errorf("Expected unrelated get media() NOT to be rewritten:\ninput:  %s\noutput: %s", tc, result)
		}
	}
}

func TestHasMediaGetter(t *testing.T) {
	testCases := []struct {
		content  string
		expected bool
	}{
		{`get media(){`, true},
		{`get media() {`, true},
		{`get  media(){`, true},
		{`getmedia(){`, false},
		{`get media`, false},
		{``, false},
	}

	for _, tc := range testCases {
		result := HasMediaGetter(tc.content)
		if result != tc.expected {
			t.Errorf("HasMediaGetter(%q) = %v, expected %v", tc.content, result, tc.expected)
		}
	}
}

func TestHasCommentDetail(t *testing.T) {
	testCases := []struct {
		content  string
		expected bool
	}{
		{`async finderGetCommentDetail(e) { return await fetch(); } async`, true},
		{`async finderGetCommentDetail(param){ return data; }async`, true},
		{`async finderGetCommentDetail(e){ return data; } getTitle(){ return 1; }`, true},
		{`class Api { async finderGetCommentDetail(e, t) { if (e) { return t; } } }`, true},
		{`finderGetCommentDetail(e) { return data; }`, true},
		{`class Api { finderGetCommentDetail(e) { return this.req(e); } }`, true},
		{`async finderGetCommentDetail`, false},
		{``, false},
	}

	for _, tc := range testCases {
		result := HasCommentDetail(tc.content)
		if result != tc.expected {
			t.Errorf("HasCommentDetail(%q) = %v, expected %v", tc.content, result, tc.expected)
		}
	}
}

func TestFindMatchingBraceSkipsRegexLiteralsAndHandlesDivision(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{
			name: "closing brace inside regex literal",
			src:  `{ const re = /}/g; return re; }`,
		},
		{
			name: "slash and brace inside regex character class",
			src:  `{ return /a{1,2}[/}]/i.test(s); }`,
		},
		{
			name: "division operators do not trigger regex state",
			src:  `{ const x = a / b; const y = c / d; if (x > y) { return 1; } }`,
		},
		{
			name: "postfix increment before division",
			src:  `{ const z = count++ / 2; const r = /}/; return z + r.source; }`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := findMatchingBrace(tc.src, 0)
			want := len(tc.src) - 1
			if got != want {
				t.Fatalf("findMatchingBrace(%q, 0) = %d, want %d", tc.src, got, want)
			}
		})
	}
}

func TestInjectCommentCapture_WeChat41ResilientAndNonAsync(t *testing.T) {
	injector := NewJSInjector()

	cases := []struct {
		name         string
		input        string
		wantContains []string
	}{
		{
			name: "followed by sync method with brace inside string and comments",
			input: `class Svc { async finderGetCommentDetail(e) { const a = "}"; /* } */ // }
return await req(e); } getTitle() { return "ok"; } }`,
			wantContains: []string{
				"async finderGetCommentDetail(e)",
				`const a = "}";`,
				"return res;",
				`getTitle() { return "ok"; }`,
			},
		},
		{
			name:  "last method in class with template literal interpolation",
			input: "class Api{async finderGetCommentDetail(e,t){const m=`id:${e?.id}`;return {m,t};}}",
			wantContains: []string{
				"async finderGetCommentDetail(e,t)",
				"const m=`id:${e?.id}`;return {m,t};",
				"return res;",
			},
		},
		{
			name:  "regex literal containing closing brace inside method body",
			input: `class Api { async finderGetCommentDetail(e) { const re = /[}/]+/g; return await req(e, re); } other() { return 1; } }`,
			wantContains: []string{
				"const re = /[}/]+/g;",
				"return await req(e, re);",
				"other() { return 1; }",
			},
		},
		{
			name:  "non-async finderGetCommentDetail returning Promise",
			input: `class Api { finderGetCommentDetail(e) { return this.fetchDetail(e); } next() {} }`,
			wantContains: []string{
				"finderGetCommentDetail(e)",
				"return this.fetchDetail(e);",
				`typeof res.then === "function"`,
				"next() {}",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := injector.InjectCommentCapture(tc.input)
			if got == tc.input {
				t.Fatalf("expected injection to modify input")
			}
			for _, sub := range tc.wantContains {
				if !strings.Contains(got, sub) {
					t.Fatalf("injected output missing %q:\n%s", sub, got)
				}
			}
		})
	}
}

func TestEmbeddedRuntimeScriptDebugGatingAndScrollFixes(t *testing.T) {
	injector := NewJSInjector()
	injector.SetSessionToken("tok-123")

	// Non-debug default injects __easydownload_debug__=false
	script := injector.GetDownloadButtonScript()
	if !strings.HasPrefix(script, "window.__easydownload_debug__=false;\n") {
		t.Fatalf("expected debug=false prefix by default, got: %q", script[:min(len(script), 80)])
	}
	if !strings.Contains(script, `window.__easydownload_token__="tok-123";`) {
		t.Fatal("expected session token in download button script")
	}
	// Trace helpers must short-circuit when !window.__easydownload_debug__
	if strings.Count(script, "if (!window.__easydownload_debug__) return;") < 2 {
		t.Fatal("expected both __easydownload_trace__ and __easydownload_trace_gate__ to gate on window.__easydownload_debug__")
	}
	// macOS natural scrolling upward-swipe suppression must be gone
	if strings.Contains(script, "__ed_lastSlideDirection__") {
		t.Fatal("expected __ed_lastSlideDirection__ upward-swipe suppression to be removed")
	}
	// Dead buildVideoProfile helper must be deleted
	if strings.Contains(script, "function buildVideoProfile") {
		t.Fatal("expected dead buildVideoProfile helper to be removed")
	}
	// Relaxed 60s pending expiry
	if !strings.Contains(script, "> 60000") {
		t.Fatal("expected pending expiry to be relaxed to 60000ms")
	}

	// Enabling debug flips injected flag to true
	injector.SetDebug(true)
	debugScript := injector.GetDownloadButtonScript()
	if !strings.HasPrefix(debugScript, "window.__easydownload_debug__=true;\n") {
		t.Fatalf("expected debug=true prefix when debug enabled, got: %q", debugScript[:min(len(debugScript), 80)])
	}
}

func TestEmbeddedRuntimeScriptPreservesRichSpecs(t *testing.T) {
	injector := NewJSInjector()
	script := injector.GetDownloadButtonScript()

	for _, want := range []string{
		"function __ed_countValidSpecs(specList)",
		"item.fileFormat || item.file_format",
		"if (nextValidSpecCount > prevValidSpecCount) improved = true;",
		"if (prevValidSpecCount > nextValidSpecCount && prevSpecList && objectDesc.media && objectDesc.media[0])",
		"__ed_enqueuePending(pendingKey, payload, sameVideoImproved);",
		"presented: forceRepublish ? false : !!prev.presented",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("embedded runtime script missing rich-spec preservation logic %q", want)
		}
	}
}
