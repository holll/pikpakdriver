package cli

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProxyModes(t *testing.T) {
	orig := http.DefaultTransport
	defer func() {
		if http.DefaultTransport != orig {
			t.Fatal("changed global transport")
		}
	}()
	if rt, err := proxyTransport(""); rt != nil || err != nil {
		t.Fatal("empty must preserve defaults")
	}
	if rt, err := proxyTransport("direct"); err != nil || rt == orig || rt.(*http.Transport).Proxy != nil {
		t.Fatal("direct must disable environment proxy")
	}
	for _, scheme := range []string{"http", "https", "socks5", "socks5h"} {
		rt, err := proxyTransport(scheme + "://user:p%40ss@[::1]:7890")
		if err != nil {
			t.Fatal(err)
		}
		u, err := rt.(privateProxy).Proxy(&http.Request{})
		if err != nil || u.Scheme != scheme || u.Host != "[::1]:7890" || u.User.Username() != "user" {
			t.Fatal("proxy routing")
		}
		if password, _ := u.User.Password(); password != "p@ss" {
			t.Fatal("proxy credentials")
		}
	}
	for _, raw := range []string{"http://user:secret@", "http://user:secret@example.org:0", "http://user:secret@example.org:65536", "socks5://user:secret@host:abc", "ftp://example.org", "http://host/path", "http://host?#secret", "http://host?secret"} {
		if _, err := proxyTransport(raw); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe proxy validation")
		}
	}
}
func TestCLIProxyReject(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("PIKPAK_REFRESH_TOKEN", "secret-refresh")
	t.Setenv("PIKPAK_PASSWORD", "")
	t.Setenv("PIKPAKDRIVER_PROXY", "http://user:secret@localhost:bad")
	jsonRun(t, file, 5, "login")
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "CONNECT" || r.Host != "user.mypikpak.net:443" || r.Header.Get("Proxy-Authorization") == "" {
			t.Error("bad tunnel")
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	t.Setenv("NO_PROXY", "*")
	t.Setenv("PIKPAKDRIVER_PROXY", strings.Replace(proxy.URL, "://", "://user:secret@", 1))
	jsonRun(t, file, 4, "login")
	if calls.Load() != 1 {
		t.Fatal("explicit proxy skipped or replayed")
	}
}
