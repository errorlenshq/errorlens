// Package notify delivers alert notifications (webhook, Slack, Discord, email).
package notify

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

// ErrPrivateAddress is returned when a webhook resolves to a private network.
var ErrPrivateAddress = errors.New("destination is a private or loopback address")

// NewHTTPClient returns a client for user-supplied URLs. Unless allowPrivate is
// set, connections to loopback, private, link-local and metadata addresses are
// refused at dial time (after DNS resolution, so rebinding cannot bypass it).
func NewHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			if allowPrivate {
				return nil
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || isPrivate(ip) {
				return ErrPrivateAddress
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConns:        10,
			Proxy:               nil, // never route user URLs through an env proxy
			// a hostile endpoint can't make us hold huge headers
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// blockedNets are addresses a user-supplied URL must never reach: this machine, private and internal
// networks, cloud metadata services, and IPv6 forms that carry an IPv4 address inside them (NAT64, 6to4,
// Teredo), which would otherwise slip a blocked IPv4 address past the check.
var blockedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8",         // "this network"; 0.0.0.x can reach the host itself
		"10.0.0.0/8",        // private
		"100.64.0.0/10",     // carrier-grade NAT (also Alibaba Cloud metadata 100.100.100.200)
		"127.0.0.0/8",       // loopback
		"169.254.0.0/16",    // link-local, cloud metadata 169.254.169.254
		"172.16.0.0/12",     // private
		"192.0.0.0/24",      // IETF protocol assignments
		"192.0.2.0/24",      // documentation
		"192.88.99.0/24",    // 6to4 relay anycast
		"192.168.0.0/16",    // private
		"198.18.0.0/15",     // benchmarking
		"198.51.100.0/24",   // documentation
		"203.0.113.0/24",    // documentation
		"224.0.0.0/4",       // multicast
		"240.0.0.0/4",       // reserved, broadcast
		"168.63.129.16/32",  // Azure platform endpoint (a public address)
		"::/128", "::1/128", // unspecified, loopback
		"::ffff:0:0/96",  // IPv4-mapped (checked again after unmapping)
		"64:ff9b::/96",   // NAT64
		"64:ff9b:1::/48", // local-use NAT64
		"100::/64",       // discard
		"2001::/32",      // Teredo
		"2001:db8::/32",  // documentation
		"2002::/16",      // 6to4
		"fc00::/7",       // unique local (also AWS metadata fd00:ec2::254)
		"fe80::/10",      // link-local
		"ff00::/8",       // multicast
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func isPrivate(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	for _, p := range blockedNets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ValidateURL checks a user-supplied webhook URL's shape.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("must be an absolute http(s) URL")
	}
	if u.User != nil {
		return fmt.Errorf("must not contain credentials")
	}
	return nil
}

// post sends body to url and treats non-2xx responses as errors.
func post(ctx context.Context, c *http.Client, url, contentType string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytesReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "ErrorLens-Alerts/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("destination responded %d", resp.StatusCode)
	}
	return nil
}
