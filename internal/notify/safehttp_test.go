package notify

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBlockedAddresses(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.8.8.8", "0.0.0.0", "0.1.2.3", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"169.254.169.254", "100.100.100.200", "100.64.0.1", "168.63.129.16", "192.0.0.192", "198.18.0.1",
		"224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::1", "::", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:10.0.0.1",
		"64:ff9b::a9fe:a9fe",                   // NAT64 form of 169.254.169.254
		"64:ff9b::7f00:1",                      // NAT64 form of 127.0.0.1
		"2002:7f00:1::1",                       // 6to4 carrying 127.0.0.1
		"2001:0:4136:e378:8000:63bf:3fff:fdd2", // Teredo
		"fd00:ec2::254",                        // AWS IPv6 metadata
		"fe80::1", "ff02::1", "fc00::1",
	}
	for _, s := range blocked {
		if !isPrivate(net.ParseIP(s)) {
			t.Errorf("%s is not blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "104.16.0.1", "172.32.0.1", "100.128.0.1", "2606:4700:4700::1111", "2a00:1450::1"}
	for _, s := range allowed {
		if isPrivate(net.ParseIP(s)) {
			t.Errorf("%s is blocked but public", s)
		}
	}
}

// The check happens when connecting, so hostnames that resolve to internal addresses and redirects to
// them are refused too, not just literal IPs.
func TestClientRefusesInternalTargets(t *testing.T) {
	hits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer internal.Close()
	port := internal.URL[strings.LastIndex(internal.URL, ":"):]

	c := NewHTTPClient(false)
	for _, target := range []string{internal.URL, "http://localhost" + port, "http://[::ffff:127.0.0.1]" + port} {
		resp, err := c.Get(target)
		if err == nil {
			resp.Body.Close()
			t.Errorf("%s reached", target)
			continue
		}
		if !errors.Is(err, ErrPrivateAddress) {
			t.Errorf("%s: %v (want ErrPrivateAddress)", target, err)
		}
	}
	if hits != 0 {
		t.Fatalf("internal server was hit %d times", hits)
	}
	// Self-hosted servers may allow private targets on purpose.
	resp, err := NewHTTPClient(true).Get(internal.URL)
	if err != nil {
		t.Fatalf("allowPrivate: %v", err)
	}
	resp.Body.Close()
	if hits != 1 {
		t.Fatalf("allowPrivate hits = %d", hits)
	}
}

// A redirect from an allowed target to an internal one is refused at the second connection.
func TestRedirectToInternalRefused(t *testing.T) {
	internalHits := 0
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { internalHits++ }))
	defer internal.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+"/secret", http.StatusFound)
	}))
	defer front.Close()
	// The front server is on 127.0.0.1 too, so build a client that allows exactly the front's port first.
	c := NewHTTPClient(false)
	tr := c.Transport.(*http.Transport)
	strict := tr.DialContext
	frontAddr := strings.TrimPrefix(front.URL, "http://")
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == frontAddr {
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}
		return strict(ctx, network, addr)
	}
	resp, err := c.Get(front.URL)
	if err == nil {
		resp.Body.Close()
		t.Fatal("redirect to an internal address was followed")
	}
	if internalHits != 0 {
		t.Fatalf("internal target hit %d times", internalHits)
	}
}

func TestValidateURL(t *testing.T) {
	for _, bad := range []string{"ftp://x.example", "file:///etc/passwd", "javascript:alert(1)", "https://user:pw@hooks.example", "//nohost", "not a url"} {
		if ValidateURL(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := ValidateURL("https://hooks.slack.com/services/x"); err != nil {
		t.Fatal(err)
	}
}
