package util

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Outbound HTTP helpers. These deliberately do not follow redirects blindly and
// re-check every DNS resolution/dial so plugin, webhook and AI integrations
// cannot be used to reach loopback, private, link-local or cloud metadata
// addresses (SSRF), including DNS-rebinding attempts.

var blockedHostnames = map[string]struct{}{
	"localhost":                  {},
	"localhost.localdomain":      {},
	"metadata":                   {},
	"metadata.google.internal":   {},
	"metadata.google":            {},
	"instance-data":              {},
	"instance-data.ec2.internal": {},
}

// IsPublicIP reports whether ip is a globally routable unicast address suitable
// for an outbound integration target.
func IsPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		ip = ip4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		// Carrier-grade NAT (100.64.0.0/10).
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return false
		}
		// "This network" / reserved / benchmarking / documentation ranges.
		if ip4[0] == 0 || ip4[0] >= 240 ||
			(ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)) ||
			(ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 0) ||
			(ip4[0] == 192 && ip4[1] == 0 && ip4[2] == 2) ||
			(ip4[0] == 198 && ip4[1] == 51 && ip4[2] == 100) ||
			(ip4[0] == 203 && ip4[1] == 0 && ip4[2] == 113) {
			return false
		}
	}
	return ip.IsGlobalUnicast()
}

// ValidateOutboundURL checks that rawURL is an absolute http(s) URL whose host
// resolves only to public addresses. It is safe to call before persisting a
// configuration value; the transport repeats the checks at connection time.
func ValidateOutboundURL(rawURL string) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("URL 不能为空")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("URL 格式错误: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("仅支持 http/https 地址")
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("URL 缺少主机名")
	}
	if u.User != nil {
		return nil, fmt.Errorf("URL 不允许包含用户信息")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if _, blocked := blockedHostnames[host]; blocked || strings.HasSuffix(host, ".localhost") {
		return nil, fmt.Errorf("不允许访问本地或元数据地址")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicIP(ip) {
			return nil, fmt.Errorf("不允许访问内网或保留地址")
		}
		return u, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("无法解析主机名 %s", host)
	}
	for _, item := range ips {
		if !IsPublicIP(item.IP) {
			return nil, fmt.Errorf("主机名 %s 解析到内网或保留地址", host)
		}
	}
	return u, nil
}

type safeDialer struct {
	dialer *net.Dialer
}

func (d *safeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	host = strings.Trim(host, "[]")
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicIP(ip) {
			return nil, fmt.Errorf("拒绝连接内网或保留地址 %s", host)
		}
		return d.dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("解析主机 %s 失败: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("解析主机 %s 失败: 无可用地址", host)
	}
	var lastErr error
	for _, item := range ips {
		if !IsPublicIP(item.IP) {
			lastErr = fmt.Errorf("主机 %s 解析到内网或保留地址", host)
			continue
		}
		conn, err := d.dialer.DialContext(ctx, network, net.JoinHostPort(item.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用的公网地址")
	}
	return nil, lastErr
}

var (
	safeTransportOnce sync.Once
	safeTransport     *http.Transport
)

// NewSafeHTTPClient returns an HTTP client that blocks SSRF targets and
// re-validates every redirect target. The transport is shared across calls so
// short-lived integration dispatches cannot accumulate idle sockets/FDs.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	safeTransportOnce.Do(func() {
		safeTransport = &http.Transport{
			// Never route SSRF-checked requests through an environment proxy:
			// the dialer's address checks would only see the proxy, not the target.
			Proxy: nil,
			DialContext: (&safeDialer{
				dialer: &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second},
			}).DialContext,
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          50,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: time.Second,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		}
	})
	return &http.Client{
		Timeout:   timeout,
		Transport: safeTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("重定向次数过多")
			}
			if _, err := ValidateOutboundURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
	}
}
