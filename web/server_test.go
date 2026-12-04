// web/server_test.go
//
// isLocalOrigin 的单元测试：CORS 白名单只放行本机来源，
// 含 Wails 桌面壳的 wails.localhost，外部域名必须拒绝。
package web

import "testing"

func TestIsLocalOrigin(t *testing.T) {
	cases := []struct {
		origin string
		want   bool
	}{
		{"http://localhost:8080", true},
		{"http://127.0.0.1:56626", true},
		{"http://[::1]:8080", true},
		{"https://localhost", true},
		{"http://wails.localhost", true},
		{"https://wails.localhost", true},
		{"https://evil.example.com", false},
		{"http://localhost.evil.com", false},
		{"http://127.0.0.1.evil.com", false},
		{"null", false},
		{"file://", false},
		{"", false},
	}
	for _, c := range cases {
		if got := isLocalOrigin(c.origin); got != c.want {
			t.Errorf("isLocalOrigin(%q) = %v，期望 %v", c.origin, got, c.want)
		}
	}
}