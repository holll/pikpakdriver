package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type transport func(*http.Request) string

func (m transport) RoundTrip(r *http.Request) (*http.Response, error) {
	s := m(r)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(s)), Request: r}, nil
}
func jsonRun(t *testing.T, file string, want int, args ...string) obj {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Run(t.Context(), append([]string{"--config", file, "--json"}, args...), strings.NewReader(""), &out, &stderr)
	var env obj
	if err := json.Unmarshal(out.Bytes(), &env); err != nil || code != want || env["code"] != float64(want) || env["success"] != (want == 0) || stderr.Len() != 0 {
		t.Fatalf("args %v: exit %d, stdout: %s, stderr: %s", args, code, out.String(), stderr.String())
	}
	if strings.Contains(out.String(), "secret") {
		t.Fatalf("secret in CLI output")
	}
	return env
}
func TestCLI(t *testing.T) {
	t.Setenv("PIKPAKDRIVER_PROXY", "")
	file := filepath.Join(t.TempDir(), "profile", "config.json")
	t.Setenv("PIKPAK_EMAIL", "example@example.org")
	t.Setenv("PIKPAK_PASSWORD", "secret-password")
	t.Setenv("PIKPAK_REFRESH_TOKEN", "")
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	trashed := 0
	http.DefaultTransport = transport(func(r *http.Request) string {
		switch r.URL.Path {
		case "/v1/shield/captcha/init":
			return `{"captcha_token":"secret-verify"}`
		case "/v1/auth/signin":
			if data, _ := io.ReadAll(r.Body); !bytes.Contains(data, []byte("secret-password")) {
				t.Fatal("password missing")
			}
			return `{"access_token":"secret-access","refresh_token":"secret-refresh","sub":"main-user"}`
		case "/v1/auth/token":
			return `{"access_token":"secret-second","refresh_token":"secret-refresh2","sub":"second-user"}`
		case "/drive/v1/files":
			return `{"files":[{"name":"目录","kind":"drive#folder","id":"d","size":"0"}]}`
		case "/drive/v1/files:batchTrash":
			trashed++
			return `{}`
		case "/v1/user/me":
			if r.Header.Get("Authorization") != "Bearer secret-second" {
				t.Fatal("wrong profile")
			}
			return `{"sub":"second-user"}`
		case "/drive/v1/about":
			return `{"quota":{"limit":"1000","usage":"20","usage_in_trash":"5"}}`
		default:
			t.Fatal(r.URL.Path)
			return ""
		}
	})
	jsonRun(t, file, 2, "ls")
	jsonRun(t, file, 5, "unknown")
	jsonRun(t, file, 5, "download")
	jsonRun(t, file, 0, "login")
	raw, err := os.ReadFile(file)
	if err != nil || bytes.Contains(raw, []byte("secret-password")) {
		t.Fatal("bad saved session", err)
	}
	if fi, e := os.Stat(file); e != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0600) {
		t.Fatal("bad mode", e)
	}
	ls := jsonRun(t, file, 0, "ls", "-l")["data"].(map[string]any)
	if ls["has_more"] != false || ls["next_offset"] != float64(1) {
		t.Fatal(ls)
	}
	jsonRun(t, file, 0, "info")
	jsonRun(t, file, 3, "stat", "/missing")
	jsonRun(t, file, 5, "rm", "/目录")
	jsonRun(t, file, 5, "rm", "-f", "/")
	if trashed != 0 {
		t.Fatal("unsafe trash")
	}
	jsonRun(t, file, 0, "rm", "-f", "/目录")
	if trashed != 1 {
		t.Fatal("trash not performed")
	}
	t.Setenv("PIKPAK_PASSWORD", "")
	t.Setenv("PIKPAK_REFRESH_TOKEN", "secret-refresh2")
	jsonRun(t, file, 0, "login", "--profile", "second")
	jsonRun(t, file, 0, "config", "list")
	jsonRun(t, file, 0, "config", "use", "second")
	jsonRun(t, file, 0, "whoami")
	cfg, err := load(file)
	if err != nil || len(cfg.Profiles) != 2 || cfg.Profiles["main"].UserID != "main-user" || cfg.Default != "second" {
		t.Fatal("lost profile", err)
	}
}
func TestBadConfigNotReplaced(t *testing.T) {
	t.Setenv("PIKPAKDRIVER_PROXY", "")
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	jsonRun(t, file, 1, "login")
	if b, _ := os.ReadFile(file); string(b) != "broken" {
		t.Fatal("invalid config overwritten")
	}
}

func TestLegacySessionCaptchaMigration(t *testing.T) {
	t.Setenv("PIKPAKDRIVER_PROXY", "")
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{"default":"main","profiles":{"main":{"access_token":"secret-access","refresh_token":"secret-refresh","captcha_token":"stale","device_id":"device"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	init, reads := 0, 0
	http.DefaultTransport = transport(func(r *http.Request) string {
		if r.Header.Get("Authorization") != "Bearer secret-access" {
			t.Fatal("lost access token")
		}
		switch r.URL.Path {
		case "/v1/shield/captcha/init":
			init++
			if r.Header.Get("X-Captcha-Token") != "" {
				t.Fatal("legacy token reused")
			}
			return `{"captcha_token":"fresh","expires_in":3600}`
		case "/drive/v1/files":
			reads++
			if r.Header.Get("X-Captcha-Token") != "fresh" {
				t.Fatal("missing fresh token")
			}
			return `{"files":[]}`
		default:
			t.Fatal("unexpected login or refresh")
			return ""
		}
	})
	for range 2 {
		jsonRun(t, file, 0, "ls", "--no-retry")
	}
	cfg, err := load(file)
	s := cfg.Profiles["main"]
	if err != nil || init != 1 || reads != 2 || s.CaptchaExpiresAt == 0 || s.Refresh != "secret-refresh" || s.Device != "device" {
		t.Fatal(init, reads, err)
	}
}
