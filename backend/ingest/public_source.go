package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"golang.org/x/net/idna"
)

type publicSourcePage struct {
	url  *url.URL
	body []byte
	html bool
	pdf  bool
}

func ParsePublicSourceURL(raw string) (*url.URL, error) {
	badURL := errors.New("Enter a public HTTP or HTTPS URL with a standard port and no credentials.")
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 || len(raw) > 2048 || strings.Contains(raw, "\\") {
		return nil, badURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, badURL
	}
	if port := u.Port(); port != "" &&
		!(u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443") {
		return nil, badURL
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if addr, err := netip.ParseAddr(host); err == nil {
		if !publicSourceAddress(addr) {
			return nil, badURL
		}
		u.Host = addr.Unmap().String()
		if addr.Unmap().Is6() {
			u.Host = "[" + u.Host + "]"
		}
	} else {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") ||
			strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".home.arpa") {
			return nil, badURL
		}
		u.Host = host
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

// IANA special-use ranges that may pass IsGlobalUnicast but are unsuitable for public intake.
var excludedSourceNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var globalSourceIPv6 = netip.MustParsePrefix("2000::/3")

func publicSourceAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.Zone() != "" || !addr.IsGlobalUnicast() || addr.IsPrivate() ||
		(addr.Is6() && !globalSourceIPv6.Contains(addr)) {
		return false
	}
	for _, prefix := range excludedSourceNetworks {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func publicSourceClient(limits FetchLimits) *http.Client {
	dialer := &net.Dialer{Timeout: limits.DialTimeout}
	return &http.Client{
		Timeout: limits.Timeout,
		Transport: &http.Transport{
			DisableKeepAlives:      true,
			TLSHandshakeTimeout:    limits.TLSHandshakeTimeout,
			ResponseHeaderTimeout:  limits.ResponseHeaderTimeout,
			MaxResponseHeaderBytes: limits.MaxHeaderBytes,
			DialContext: func(ctx context.Context, network, endpoint string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(endpoint)
				if err != nil || port != "80" && port != "443" {
					return nil, errors.New("invalid public source destination")
				}
				addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
				if err != nil {
					return nil, err
				}
				var dialErr error
				for _, addr := range addrs {
					if !publicSourceAddress(addr) {
						continue
					}
					// Dial the validated IP. The HTTP host and TLS name still come from the URL.
					conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
					if err == nil {
						return conn, nil
					}
					dialErr = err
				}
				if dialErr == nil {
					dialErr = errors.New("no public source address")
				}
				return nil, dialErr
			},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > limits.MaxRedirects {
				return errors.New("too many source redirects")
			}
			target, err := ParsePublicSourceURL(req.URL.String())
			if err != nil {
				return err
			}
			req.URL = target
			req.Host = ""
			req.Header = publicSourceHeaders()
			return nil
		},
	}
}

func publicSourceHeaders() http.Header {
	return http.Header{
		"Accept":     {"text/html, application/xhtml+xml"},
		"User-Agent": {"RAFT-Takehome-SourceIntake/1.0"},
	}
}

func fetchPublicSource(ctx context.Context, client *http.Client, target *url.URL, maxBytes int64) (publicSourcePage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return publicSourcePage{}, err
	}
	req.Header = publicSourceHeaders()
	resp, err := client.Do(req)
	if err != nil {
		return publicSourcePage{}, err
	}
	defer resp.Body.Close()

	page := publicSourcePage{url: resp.Request.URL}
	if resp.StatusCode != http.StatusOK {
		return page, fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	isHTML := kind == "text/html" || kind == "application/xhtml+xml"
	isPDF := kind == "application/pdf"
	if !isHTML && !isPDF {
		return page, nil
	}
	if resp.ContentLength > maxBytes {
		return page, errors.New("source page exceeds size limit")
	}
	page.body, err = io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return page, err
	}
	if int64(len(page.body)) > maxBytes {
		return page, errors.New("source page exceeds size limit")
	}
	page.html = isHTML
	page.pdf = isPDF
	return page, nil
}
