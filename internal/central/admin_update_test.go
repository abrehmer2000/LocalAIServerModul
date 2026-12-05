package central

import "testing"

func TestValidProxy(t *testing.T) {
	for p, want := range map[string]bool{
		"":                      true,
		"http://proxy:3128":     true,
		"https://proxy.lan":     true,
		"socks5://proxy:1080":   false,
		"proxy:3128":            false,
		"http://":               false,
		"http://proxy/path?x=1": false,
	} {
		if got := validProxy(p); got != want {
			t.Errorf("validProxy(%q) = %v, want %v", p, got, want)
		}
	}
}
