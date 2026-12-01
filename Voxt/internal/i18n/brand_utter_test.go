//go:build utter

package i18n

import "testing"

func TestBrandRewriteUtter(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"About Voxt", "About Utter"},
		{"Voxt 需要麦克风权限。", "Utter 需要麦克风权限。"},
		{"把 Voxt 加入系统设置", "把 Utter 加入系统设置"},
		{"this copy of Voxt.", "this copy of Utter."},
		{"VoxtNew stays untouched", "VoxtNew stays untouched"},
		{"https://github.com/example/Voxt", "https://github.com/example/Voxt"},
	}
	for _, tc := range cases {
		if got := brandRewrite(tc.in); got != tc.want {
			t.Errorf("brandRewrite(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
