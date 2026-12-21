package wechat

import "testing"

func TestIsBadTitle(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"   ", true},
		{"Video player is loading", true},
		{"自动续播", true},
		{"小窗模式", true},
		{"hello world", false},
	}

	for _, tc := range cases {
		if got := IsBadTitle(tc.in); got != tc.want {
			t.Fatalf("IsBadTitle(%q) = %v, expected %v", tc.in, got, tc.want)
		}
	}
}

func TestIsBadAuthor(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"", true},
		{"朋友", true},
		{"123个朋友", true},
		{"nick", false},
	}

	for _, tc := range cases {
		if got := IsBadAuthor(tc.in); got != tc.want {
			t.Fatalf("IsBadAuthor(%q) = %v, expected %v", tc.in, got, tc.want)
		}
	}
}

func TestNormalizeSingleLineTitle(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "collapses multi-line newlines and tabs",
			in:   "  第一行标题\r\n第二行\t\t第三行\n\n#话题  ",
			want: "第一行标题 第二行 第三行 #话题",
		},
		{
			name: "strips html tags and decodes entities",
			in:   "<p>视频 &amp; <b>图文</b><br/>&quot;测试&quot;</p>",
			want: `视频 & 图文 "测试"`,
		},
		{
			name: "strips control characters and preserves math comparisons",
			in:   "3 < 5 &amp; 5 > 3\x00\x07\x1f\x7f完成",
			want: "3 < 5 & 5 > 3 完成",
		},
		{
			name: "handles escaped html tags",
			in:   "&lt;div&gt;已删除&lt;br/&gt;请查看&lt;/div&gt;",
			want: "已删除 请查看",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeSingleLineTitle(tc.in); got != tc.want {
				t.Fatalf("NormalizeSingleLineTitle(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	v := &VideoInfo{
		Title:  "Line1\nLine2\r\nLine3",
		Author: "作者\t昵称\n",
	}
	SanitizeVideo(v)
	if v.Title != "Line1 Line2 Line3" {
		t.Fatalf("expected single-line title, got %q", v.Title)
	}
	if v.Author != "作者 昵称" {
		t.Fatalf("expected single-line author, got %q", v.Author)
	}
}
