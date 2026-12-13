package pikpak

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCaptchaExpiryBoundary(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		expiry int64
		valid  bool
	}{{0, true}, {999, false}, {1000, false}, {1010, false}, {1011, true}} {
		s := Session{Captcha: "cached", CaptchaExpiresAt: tc.expiry}
		if s.captchaUsable(now) != tc.valid {
			t.Errorf("expiry=%d", tc.expiry)
		}
		s.clearCaptcha()
		if s.captchaUsable(now) || s.CaptchaExpiresAt != 0 {
			t.Fatal("cleared token usable")
		}
	}
}

func TestCaptchaPreflight(t *testing.T) {
	for _, ttl := range []string{`3600`, `"3600"`, `0`, `null`, `5`, `-1`, `9223372036854775807`} {
		t.Run(ttl, func(t *testing.T) {
			var calls int
			var saved Session
			c := stub(t, func(r *http.Request) *http.Response {
				calls++
				switch calls {
				case 1:
					if r.URL.Path != "/v1/shield/captcha/init" || r.Header.Get("X-Captcha-Token") != "" {
						t.Fatal("stale token sent")
					}
					body := payload(t, r)
					if body["action"] != "POST:/drive/v1/files" || body["captcha_token"] != "" {
						t.Fatal("wrong preflight")
					}
					return ok(`{"captcha_token":"fresh","expires_in":` + ttl + `}`)
				case 2:
					if r.URL.Path != "/drive/v1/files" || r.Method != "POST" || r.Header.Get("X-Captcha-Token") != "fresh" || saved.Captcha != "fresh" {
						t.Fatal("unexpected write or cache state")
					}
					return ok(`{}`)
				default:
					t.Fatal("unexpected replay")
					return nil
				}
			})
			c.NoRetry = true
			now := time.Now().Unix()
			c.session.CaptchaExpiresAt = now + 5
			c.save = func(s Session) error { saved = s; return nil }
			err := c.call(t.Context(), "POST", files, nil, object{}, nil)
			switch ttl {
			case `-1`, `9223372036854775807`:
				if !errors.Is(err, ErrAuth) || calls != 1 || saved.Captcha != "" {
					t.Fatal(calls, err)
				}
				return
			case `0`, `null`:
				if saved.CaptchaExpiresAt != 0 {
					t.Fatal("unknown expiry was persisted as valid")
				}
			case `5`:
				if saved.CaptchaExpiresAt < now+5 {
					t.Fatal("missing short expiry")
				}
			default:
				if saved.CaptchaExpiresAt < now+3600 || saved.CaptchaExpiresAt > time.Now().Unix()+3600 {
					t.Fatal("wrong absolute expiry")
				}
			}
			if err != nil || calls != 2 {
				t.Fatal(calls, err)
			}
		})
	}
}

func TestCaptchaRejectedTwice(t *testing.T) {
	calls := 0
	c := stub(t, func(r *http.Request) *http.Response {
		calls++
		switch calls {
		case 1, 3:
			if r.URL.Path != "/drive/v1/files" {
				t.Fatal("unexpected endpoint")
			}
			return response(400, `{"error_code":9,"error":"captcha_invalid","error_description":"captcha_token expired: secret"}`)
		case 2:
			if r.URL.Path != "/v1/shield/captcha/init" || payload(t, r)["captcha_token"] != "" {
				t.Fatal("did not clear rejected token")
			}
			return ok(`{"captcha_token":"new","expires_in":600}`)
		default:
			t.Fatal("replayed again")
			return nil
		}
	})
	c.session.CaptchaExpiresAt = time.Now().Unix() + 600
	var saves []Session
	c.save = func(s Session) error { saves = append(saves, s); return nil }
	_, _, err := c.List(t.Context(), "", 0, 1)
	if !errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), "已过期") || strings.Contains(err.Error(), "secret") || calls != 3 {
		t.Fatal(calls, err)
	}
	if len(saves) != 3 || saves[0].CaptchaExpiresAt != 0 || saves[1].CaptchaExpiresAt == 0 || saves[2].CaptchaExpiresAt != 0 || saves[2].Captcha != "" {
		t.Fatal("wrong persisted invalidation sequence")
	}
}

func TestCaptchaRefusalStops(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		hint   string
	}{
		{400, `{"error_code":4002,"error":"captcha_invalid","error_description":"meta.username expect secret"}`, "未被接受"},
		{400, `{"error_code":9,"error":"captcha_invalid","error_description":"Aborted - Your operation is too frequent, secret"}`, "操作频繁"},
		{429, `{"error_code":9,"error":"captcha_invalid"}`, "操作频繁"},
		{429, `{"error_code":4122}`, "操作频繁"},
		{503, `{"error_code":9,"error":"captcha_invalid"}`, "未被接受"},
		{500, `{"error_code":4121}`, "500"},
	} {
		calls := 0
		c := stub(t, func(*http.Request) *http.Response { calls++; return response(tc.status, tc.body) })
		err := c.call(t.Context(), "POST", files, nil, object{}, nil)
		if calls != 1 || err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), tc.hint) {
			t.Fatal(calls, err)
		}
	}
}
