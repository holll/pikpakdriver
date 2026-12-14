// Package pikpak implements a path-oriented client for PikPak's unofficial Web API.
// A Client holds a mutable session; use it serially.
package pikpak

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	drive      = "https://api-drive.mypikpak.net/drive/v1"
	user       = "https://user.mypikpak.net/v1"
	webID      = "YUMx5nI8ZU8Ap8pm"
	webKey     = "dbw2OtmVEeuUvIptb1Coyg" // public Web client parameter, not a user credential
	webVersion = "2.0.0"
	webPackage = "mypikpak.com"
)

var (
	ErrAuth     = errors.New("认证失败")
	ErrNotFound = errors.New("路径不存在")
	ErrNetwork  = errors.New("网络请求失败")
)

type Session struct {
	Device  string `json:"device_id"`
	UserID  string `json:"user_id"`
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Captcha string `json:"captcha_token"`
	// Unix seconds. With no server TTL, reuse only within the current CLI invocation.
	CaptchaExpiresAt int64 `json:"captcha_expires_at,omitempty"`
}

func (s *Session) clearCaptcha() {
	s.Captcha = ""
	s.CaptchaExpiresAt = 0
}

// Reserve ten seconds for clock skew and transit, as in OpenList PR #2241.
func (s Session) captchaUsable(now time.Time) bool {
	return s.Captcha != "" && (s.CaptchaExpiresAt == 0 || s.CaptchaExpiresAt > now.Unix()+10)
}

type Client struct {
	session Session
	save    func(Session) error
	http    *http.Client
	// Verify must block until the user completes the interactive challenge.
	Verify func(context.Context, string) error
	// NoRetry returns the first error without refreshing or replaying the request.
	NoRetry bool
}

func New(s Session, save func(Session) error) *Client {
	return NewWithTransport(s, save, nil)
}

// NewWithTransport uses rt for every API, CDN and OSS request. A nil rt
// preserves net/http defaults; an explicit transport never falls back to them.
func NewWithTransport(s Session, save func(Session) error, rt http.RoundTripper) *Client {
	if s.Device == "" {
		var id [16]byte
		rand.Read(id[:])
		s.Device = hex.EncodeToString(id[:])
	}
	return &Client{session: s, save: save, http: &http.Client{Transport: rt, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func (c *Client) persist(s Session) error {
	if c.save != nil {
		if err := c.save(s); err != nil {
			return fmt.Errorf("保存会话: %w", err)
		}
	}
	c.session = s
	return nil
}

type object = map[string]any
type apiError struct {
	Status    int    `json:"-"`
	Code      int    `json:"error_code"`
	Name      string `json:"error"`
	hint      string
	throttled bool
}

func (e *apiError) Error() string {
	// Never include a raw response or request body (may contain tokens).
	return fmt.Sprintf("PikPak HTTP %d，错误码 %d (%q)%s", e.Status, e.Code, e.Name, e.hint)
}

// Only retain fixed messages: error_description can contain account data or URLs.
func (e *apiError) classify(description string) {
	desc := strings.ToLower(description)
	e.throttled = e.Status == http.StatusTooManyRequests || e.Code == 10 || strings.Contains(desc, "too frequent") || strings.Contains(desc, "too many requests")
	switch {
	case e.throttled:
		e.hint = "，操作频繁，请停止请求并稍后再试"
	case strings.Contains(desc, "captcha_token expired") || strings.Contains(desc, "captcha token expired"):
		e.hint = "，验证令牌已过期"
	case e.Code == 9 || e.Name == "captcha_invalid":
		e.hint = "，验证令牌未被接受，请勿反复重试"
	case e.Code == 4126:
		e.hint = "，请重新登录"
	}
}
func (c *Client) request(ctx context.Context, method, endpoint string, query url.Values, body, result any, auth bool) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/117.0.0.0 Safari/537.36")
	req.Header.Set("X-Device-Id", c.session.Device)
	req.Header.Set("X-Client-Id", webID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth && c.session.Access != "" {
		req.Header.Set("Authorization", "Bearer "+c.session.Access)
	}
	if auth && c.session.Captcha != "" {
		req.Header.Set("X-Captcha-Token", c.session.Captcha)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	defer res.Body.Close()
	const maxBytes = 16 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNetwork, err)
	}
	if len(raw) > maxBytes {
		return errors.New("PikPak 响应超过 16 MiB")
	}
	e := apiError{Status: res.StatusCode}
	envelope := struct {
		*apiError
		Description string `json:"error_description"`
	}{apiError: &e}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &envelope); err != nil && res.StatusCode/100 == 2 {
			return fmt.Errorf("PikPak 响应无效: %w", err)
		}
	}
	if e.Status/100 != 2 || e.Code != 0 || e.Name != "" {
		e.classify(envelope.Description)
		return &e
	}
	if result != nil {
		if err = json.Unmarshal(raw, result); err != nil {
			return fmt.Errorf("解析 PikPak 响应: %w", err)
		}
	}
	return nil
}

// Web protocol parameters from OpenListTeam/OpenList drivers/pikpak (AGPL-3.0).
func (c *Client) challenge(ctx context.Context, action, email string) error {
	started := time.Now()
	ts := strconv.FormatInt(started.UnixMilli(), 10)
	sig := webID + webVersion + webPackage + c.session.Device + ts
	for _, salt := range []string{"C9qPpZLN8ucRTaTiUMWYS9cQvWOE", "+r6CQVxjzJV6LCV", "F", "pFJRC", "9WXYIDGrwTCz2OiVlgZa90qpECPD6olt", "/750aCr4lm/Sly/c", "RB+DT/gZCrbV", "", "CyLsf7hdkIRxRm215hl", "7xHvLi2tOYP0Y92b", "ZGTXXxu8E/MIWaEDB+Sm/", "1UI3", "E7fP5Pfijd+7K+t6Tg/NhuLq0eEUVChpJSkrKxpO", "ihtqpG6FMt65+Xk+tWUH2", "NhXXU9rg4XXdzo7u5o"} {
		sig = fmt.Sprintf("%x", md5.Sum([]byte(sig+salt)))
	}
	meta := object{"client_version": webVersion, "package_name": webPackage, "captcha_sign": "1." + sig, "timestamp": ts}
	if email != "" {
		meta["email"] = email
	} else {
		meta["user_id"] = c.session.UserID
	}
	payload := object{"action": action, "captcha_token": c.session.Captcha, "client_id": webID, "device_id": c.session.Device, "meta": meta, "redirect_uri": "xlaccsdk01://xbase.cloud/callback?state=harbor"}
	var out struct {
		Token     string      `json:"captcha_token"`
		ExpiresIn json.Number `json:"expires_in"`
		URL       string      `json:"url"`
	}
	if err := c.request(ctx, "POST", user+"/shield/captcha/init", url.Values{"client_id": {webID}}, payload, &out, true); err != nil {
		return err
	}
	// Start the clock before the request, not after a potentially long browser prompt.
	var expiry int64
	if out.ExpiresIn != "" {
		ttl, err := out.ExpiresIn.Int64()
		if err != nil || ttl < 0 || ttl > math.MaxInt64-started.Unix() {
			return fmt.Errorf("%w: 验证令牌有效期无效", ErrAuth)
		}
		if ttl > 0 {
			expiry = started.Unix() + ttl
		}
	}
	if out.URL != "" {
		if c.Verify == nil {
			return fmt.Errorf("%w: 请使用交互终端完成人机验证", ErrAuth)
		}
		u, err := url.Parse(out.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("%w: 验证地址无效", ErrAuth)
		}
		if err = c.Verify(ctx, out.URL); err != nil {
			return err
		}
	}
	if out.Token == "" {
		return fmt.Errorf("%w: 验证令牌为空", ErrAuth)
	}
	s := c.session
	if expiry != 0 && time.Now().Unix() >= expiry {
		return fmt.Errorf("%w: 验证过程中令牌已过期", ErrAuth)
	}
	s.Captcha = out.Token
	s.CaptchaExpiresAt = expiry
	if email != "" {
		c.session = s
		return nil
	} // never persist a partial signin
	return c.persist(s)
}

func (c *Client) SignIn(ctx context.Context, email, password string) error {
	if !strings.Contains(email, "@") || password == "" {
		return fmt.Errorf("%w: 请提供邮箱和密码", ErrAuth)
	}
	if err := c.challenge(ctx, "POST:/v1/auth/signin", email); err != nil {
		return fmt.Errorf("%w: %w", ErrAuth, err)
	}
	return c.exchange(ctx, "signin", object{"username": email, "password": password, "captcha_token": c.session.Captcha})
}
func (c *Client) Refresh(ctx context.Context) error {
	if c.session.Refresh == "" {
		return fmt.Errorf("%w: 请先执行 pikpakdriver login", ErrAuth)
	}
	return c.exchange(ctx, "token", object{"grant_type": "refresh_token", "refresh_token": c.session.Refresh})
}
func (c *Client) exchange(ctx context.Context, method string, params object) error {
	params["client_id"] = webID
	params["client_secret"] = webKey
	var reply struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Sub     string `json:"sub"`
	}
	err := c.request(ctx, "POST", user+"/auth/"+method, url.Values{"client_id": {webID}}, params, &reply, false)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAuth, err)
	}
	if reply.Access == "" || reply.Refresh == "" {
		return fmt.Errorf("%w: 服务端未返回完整令牌", ErrAuth)
	}
	s := c.session
	s.Access = reply.Access
	s.Refresh = reply.Refresh
	s.UserID = reply.Sub
	s.clearCaptcha()
	return c.persist(s)
}

// Retry only explicit authentication rejections, never ambiguous write failures.
func (c *Client) call(ctx context.Context, method, endpoint string, q url.Values, body, result any) error {
	refreshed, verified := false, false
	if c.session.Access == "" {
		if c.NoRetry {
			return fmt.Errorf("%w: 缺少访问令牌，已禁止自动刷新", ErrAuth)
		}
		if err := c.Refresh(ctx); err != nil {
			return err
		}
		refreshed = true
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	for {
		if !verified && !c.session.captchaUsable(time.Now()) {
			// Never attach a stale token to either the init header or its request body.
			c.session.clearCaptcha()
			// The saved access token can expire before the first drive call.
			// A challenge rejected for that reason must also enter refresh handling.
			verified = true
			err = c.challenge(ctx, method+":"+u.Path, "")
			if err == nil {
				continue
			}
			err = fmt.Errorf("%w: %w", ErrAuth, err)
		} else {
			err = c.request(ctx, method, endpoint, q, body, result, true)
		}
		var e *apiError
		if !errors.As(err, &e) {
			return err
		}
		switch {
		case e.Code == 9 || e.Name == "captcha_invalid":
			// Never send an explicitly rejected captcha token again. NoRetry
			// invalidates only the local cache; it makes no follow-up request.
			if c.session.Captcha != "" {
				c.session.clearCaptcha()
				if saveErr := c.persist(c.session); saveErr != nil {
					return errors.Join(ErrAuth, e, saveErr)
				}
			}
			// Only code 9 specifically authorizes recovery. Other captcha errors
			// (e.g. 4002) can mean throttling or a manual challenge.
			if verified || c.NoRetry || e.Code != 9 || e.throttled || e.Status >= 500 {
				return fmt.Errorf("%w: %w", ErrAuth, e)
			}
		case e.throttled || e.Status >= 500:
			return err
		case e.Code == 4121 || e.Code == 4122 || e.Code == 16 || (e.Status == 401 && e.Code == 0):
			if c.NoRetry || refreshed {
				return fmt.Errorf("%w: %w", ErrAuth, e)
			}
			if err = c.Refresh(ctx); err != nil {
				return err
			}
			refreshed = true
			verified = false
		case e.Status == 404:
			return fmt.Errorf("%w: %w", ErrNotFound, e)
		default:
			return err
		}
	}
}
