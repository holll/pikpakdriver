package cli

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Explicit routes override HTTPS_PROXY and NO_PROXY, without changing process
// defaults. Do not echo url.Parse errors: they can include proxy credentials.
func proxyTransport(raw string) (http.RoundTripper, error) {
	if raw == "" {
		return nil, nil
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, usage("无法为当前 HTTP 传输层设置独立代理")
	}
	tr := base.Clone()
	if raw == "direct" {
		tr.Proxy = nil
		return tr, nil
	}
	invalid := usage("PIKPAKDRIVER_PROXY 无效，请使用 http、https、socks5、socks5h 代理地址或 direct")
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, " \t\r\n?#") || (u.Path != "" && u.Path != "/") {
		return nil, invalid
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, invalid
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, invalid
		}
	}
	if u.User != nil {
		name := u.User.Username()
		pass, _ := u.User.Password()
		if name == "" || strings.ContainsAny(name+pass, "\x00\r\n") || (strings.HasPrefix(u.Scheme, "socks") && (len(name) > 255 || len(pass) > 255)) {
			return nil, invalid
		}
	}
	tr.Proxy = http.ProxyURL(u)
	return privateProxy{tr}, nil
}

// A proxy's CONNECT rejection reason is untrusted and can contain secrets.
type privateProxy struct{ *http.Transport }

func (t privateProxy) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := t.Transport.RoundTrip(r)
	if err != nil {
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		return nil, errors.New("通过代理连接失败，请检查网络与代理配置")
	}
	return res, nil
}
