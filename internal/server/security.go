package server

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	cookieSession   = "tokshare_session"
	cookieSiteAdmin = "tokshare_site_admin"

	sessionTTL     = 30 * 24 * time.Hour
	adminCookieTTL = 24 * time.Hour
)

// RateLimiter 实现按 IP 鉴权失败限流（10 次/分钟）与注册/创建空间/池限流（20 次/天/IP、200 次/天/全站）。
type RateLimiter struct {
	now func() time.Time

	authMaxPerMin    int
	createMaxPerIP   int
	createMaxPerSite int

	mu           sync.Mutex
	authFails    map[string][]time.Time
	createByIP   map[string][]time.Time
	createGlobal []time.Time
}

func NewRateLimiter(nowFn func() time.Time) *RateLimiter {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &RateLimiter{
		now:              nowFn,
		authMaxPerMin:    10,
		createMaxPerIP:   20,
		createMaxPerSite: 200,
		authFails:        make(map[string][]time.Time),
		createByIP:       make(map[string][]time.Time),
	}
}

func pruneOld(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	return append([]time.Time(nil), ts[i:]...)
}

// AllowAuth 检查该 IP 是否允许继续尝试鉴权（10 次失败/分钟）。
func (rl *RateLimiter) AllowAuth(ip string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-time.Minute)
	list := pruneOld(rl.authFails[ip], cutoff)
	if len(list) == 0 {
		delete(rl.authFails, ip)
	} else {
		rl.authFails[ip] = list
	}
	if len(list) >= rl.authMaxPerMin {
		retry := list[0].Add(time.Minute).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}
	return true, 0
}

// RecordAuthFailure 记录一次鉴权失败。
func (rl *RateLimiter) RecordAuthFailure(ip string) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-time.Minute)
	list := pruneOld(rl.authFails[ip], cutoff)
	rl.authFails[ip] = append(list, now)
}

// CanCreate 只读检查当前是否仍有创建配额（按 IP 20/天、全站 200/天），不消耗配额。
func (rl *RateLimiter) CanCreate(ip string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-24 * time.Hour)

	rl.createGlobal = pruneOld(rl.createGlobal, cutoff)
	if len(rl.createGlobal) >= rl.createMaxPerSite {
		retry := rl.createGlobal[0].Add(24 * time.Hour).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}

	ipList := pruneOld(rl.createByIP[ip], cutoff)
	if len(ipList) == 0 {
		delete(rl.createByIP, ip)
	} else {
		rl.createByIP[ip] = ipList
	}
	if len(ipList) >= rl.createMaxPerIP {
		retry := ipList[0].Add(24 * time.Hour).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}
	return true, 0
}

// AllowCreate 检查并预占一次注册/创建空间/池配额（按 IP 20/天、全站 200/天）。
func (rl *RateLimiter) AllowCreate(ip string) (bool, time.Duration) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := rl.now()
	cutoff := now.Add(-24 * time.Hour)

	rl.createGlobal = pruneOld(rl.createGlobal, cutoff)
	if len(rl.createGlobal) >= rl.createMaxPerSite {
		retry := rl.createGlobal[0].Add(24 * time.Hour).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}

	ipList := pruneOld(rl.createByIP[ip], cutoff)
	if len(ipList) >= rl.createMaxPerIP {
		rl.createByIP[ip] = ipList
		retry := ipList[0].Add(24 * time.Hour).Sub(now)
		if retry < time.Second {
			retry = time.Second
		}
		return false, retry
	}

	rl.createGlobal = append(rl.createGlobal, now)
	rl.createByIP[ip] = append(ipList, now)
	return true, 0
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	if !addr.IsValid() || len(trusted) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func parseRemoteAddr(remoteAddr string) netip.Addr {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err != nil {
		host = strings.TrimSpace(remoteAddr)
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// ClientIP 根据可信代理配置提取客户端真实 IP；不信任未配置代理发送的转发头。
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	remote := parseRemoteAddr(r.RemoteAddr)
	if !remote.IsValid() {
		return r.RemoteAddr
	}
	if !isTrustedProxy(remote, trusted) {
		return remote.String()
	}
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		// 从右向左跳过可信代理，取第一个不可信的客户端地址。
		for i := len(parts) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
			if err != nil {
				continue
			}
			a = a.Unmap()
			if !isTrustedProxy(a, trusted) {
				return a.String()
			}
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		if a, err := netip.ParseAddr(xri); err == nil {
			return a.Unmap().String()
		}
	}
	return remote.String()
}

func isHTTPSRequest(r *http.Request, trusted []netip.Prefix) bool {
	if r.TLS != nil {
		return true
	}
	remote := parseRemoteAddr(r.RemoteAddr)
	if isTrustedProxy(remote, trusted) {
		proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
		if proto == "https" {
			return true
		}
	}
	return false
}

func effectiveRequestHost(r *http.Request, trusted []netip.Prefix) string {
	remote := parseRemoteAddr(r.RemoteAddr)
	if isTrustedProxy(remote, trusted) {
		if xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); xfh != "" {
			if idx := strings.Index(xfh, ","); idx >= 0 {
				xfh = strings.TrimSpace(xfh[:idx])
			}
			if xfh != "" {
				return strings.ToLower(xfh)
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(r.Host))
}

func isWriteMethod(m string) bool {
	switch m {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

// CheckOrigin 校验写操作的 Origin 头。
// 携带 Origin 时必须与当前请求 Host 一致；使用 Cookie 鉴权（requireOrigin=true）时必须携带 Origin。
func CheckOrigin(r *http.Request, trusted []netip.Prefix, requireOrigin bool) bool {
	if !isWriteMethod(r.Method) {
		return true
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return !requireOrigin
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	reqHost := effectiveRequestHost(r, trusted)
	if reqHost == "" {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, trusted []netip.Prefix, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r, trusted),
		MaxAge:   maxAge,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request, trusted []netip.Prefix, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPSRequest(r, trusted),
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}
