package credential

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestParseYuanbaoCookieInput(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr string
	}{
		{
			name:  "plain minimal cookie defaults hy_source to web",
			input: "hy_user=user_123; hy_token=tok.abc-456_789",
			want:  "hy_user=user_123; hy_token=tok.abc-456_789; hy_source=web",
		},
		{
			name:  "full browser cookie string strips unrelated fields and keeps explicit hy_source",
			input: "pgv_pvid=999888; _qimei_uuid42=abc; hy_source=miniapp; hy_user=u_001; sid=secret; hy_token=t_002==; extra=ignored",
			want:  "hy_user=u_001; hy_token=t_002==; hy_source=miniapp",
		},
		{
			name:  "single Cookie header line",
			input: "Cookie: foo=bar; hy_user=headerUser; hy_token=headerToken; baz=1",
			want:  "hy_user=headerUser; hy_token=headerToken; hy_source=web",
		},
		{
			name: "multi-line HTTP request headers",
			input: "POST /api/weixin/get_parse_result HTTP/2\n" +
				"Host: yuanbao.tencent.com\n" +
				"cookie: other=1; hy_user=multiUser; hy_token=multiToken; hy_source=web\n" +
				"Origin: https://yuanbao.tencent.com",
			want: "hy_user=multiUser; hy_token=multiToken; hy_source=web",
		},
		{
			name: "macOS bash Copy as cURL with -b",
			input: "curl 'https://yuanbao.tencent.com/api/weixin/get_parse_result' \\\n" +
				"  -H 'accept: application/json' \\\n" +
				"  -b 'pgv_pvid=12345; hy_user=macUser1; hy_token=macToken1; extra=xyz' \\\n" +
				"  -H 'origin: https://yuanbao.tencent.com'",
			want: "hy_user=macUser1; hy_token=macToken1; hy_source=web",
		},
		{
			name: "macOS bash Copy as cURL with -H cookie",
			input: "curl 'https://yuanbao.tencent.com/api/weixin/get_parse_result' \\\n" +
				"  -H 'Cookie: hy_user=macHUser; hy_token=macHToken; hy_source=web; _ga=123' \\\n" +
				"  --data-raw '{\"type\":\"video_channel_url\"}'",
			want: "hy_user=macHUser; hy_token=macHToken; hy_source=web",
		},
		{
			name:  "cURL with --cookie= and --header=",
			input: `curl "https://yuanbao.tencent.com/api/weixin/get_parse_result" --cookie="hy_user=eqUser; hy_token=eqToken"`,
			want:  "hy_user=eqUser; hy_token=eqToken; hy_source=web",
		},
		{
			name: "Windows cmd Copy as cURL with caret escaping and -b",
			input: "curl ^\"https://yuanbao.tencent.com/api/weixin/get_parse_result^\" ^\r\n" +
				"  -H ^\"accept: application/json^\" ^\r\n" +
				"  -b ^\"foo=1; hy_user=winUser1; hy_token=winToken^%2B1; hy_source=web^\" ^\r\n" +
				"  -H ^\"origin: https://yuanbao.tencent.com^\"",
			want: "hy_user=winUser1; hy_token=winToken%2B1; hy_source=web",
		},
		{
			name: "Windows cmd Copy as cURL with -H cookie",
			input: "curl.exe ^\"https://yuanbao.tencent.com/api/weixin/get_parse_result^\" ^\n" +
				"  -H ^\"cookie: hy_user=winHUser; hy_token=winHToken^\"",
			want: "hy_user=winHUser; hy_token=winHToken; hy_source=web",
		},
		{
			name:    "empty input",
			input:   "   \n\t  ",
			wantErr: "不能为空",
		},
		{
			name:    "missing both hy_user and hy_token",
			input:   "pgv_pvid=12345; foo=bar",
			wantErr: "hy_user",
		},
		{
			name:    "missing hy_user",
			input:   "hy_token=onlyToken; hy_source=web",
			wantErr: "hy_user",
		},
		{
			name:    "missing hy_token",
			input:   "hy_user=onlyUser; hy_source=web",
			wantErr: "hy_token",
		},
		{
			name:    "rejects CRLF header injection in value",
			input:   "hy_user=abc\r\nX-Injected: 1; hy_token=tok123",
			wantErr: "非法字符",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseYuanbaoCookieInput(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestYuanbaoCookieStorageLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	setFallbackMode(false)
	keyring.MockInit()

	require.False(t, HasYuanbaoCookie())

	err := StoreYuanbaoCookie("Cookie: noise=1; hy_user=u123; hy_token=t456; tracker=dropme")
	require.NoError(t, err)
	require.True(t, HasYuanbaoCookie())

	got, err := GetYuanbaoCookie()
	require.NoError(t, err)
	require.Equal(t, "hy_user=u123; hy_token=t456; hy_source=web", got)

	require.Error(t, StoreYuanbaoCookie("noise=1"))

	require.NoError(t, DeleteYuanbaoCookie())
	require.False(t, HasYuanbaoCookie())

	got, err = GetYuanbaoCookie()
	require.NoError(t, err)
	require.Empty(t, got)
}
