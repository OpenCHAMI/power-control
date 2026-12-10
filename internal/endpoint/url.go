// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

// Package endpoint builds URLs for the hardware endpoints PCS sends
// requests to, such as BMCs and PDU controllers.
package endpoint

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// Scheme is the URL scheme used to reach hardware endpoints.
type Scheme string

const (
	HTTPS Scheme = "https"
	HTTP  Scheme = "http"

	// DefaultScheme is the scheme used when none is given.
	DefaultScheme = HTTPS
)

var (
	ErrEmptyFQDN     = errors.New("endpoint: empty FQDN")
	ErrInvalidFQDN   = errors.New("endpoint: invalid FQDN")
	ErrInvalidPath   = errors.New("endpoint: invalid path")
	ErrInvalidScheme = errors.New("endpoint: invalid scheme")
)

// ParseScheme converts a configuration string such as a flag value to a
// Scheme. Matching is case insensitive and "" means DefaultScheme. Use it
// to reject bad configuration at startup.
func ParseScheme(s string) (Scheme, error) {
	switch v := Scheme(strings.ToLower(strings.TrimSpace(s))); v {
	case "":
		return DefaultScheme, nil
	case HTTPS, HTTP:
		return v, nil
	default:
		return "", fmt.Errorf("%w: %q (must be %q or %q)", ErrInvalidScheme, s, HTTPS, HTTP)
	}
}

// URLBuilder composes URLs for hardware endpoints from an endpoint FQDN (as
// stored in SMD, e.g. RfEndpointFQDN) and a request path (e.g. a Redfish
// action target or a JAWS URI). It does not interpret the path, so it works
// for any protocol served by the endpoint.
//
// Create one with NewURLBuilder. The zero value is also ready to use and
// produces https://<fqdn><path>, which matches how PCS has historically
// built endpoint URLs.
type URLBuilder struct {
	scheme Scheme // "" means DefaultScheme
}

// NewURLBuilder returns a URLBuilder that builds URLs with scheme; ""
// means DefaultScheme. Use ParseScheme to get a Scheme from a
// configuration string.
func NewURLBuilder(scheme Scheme) URLBuilder {
	return URLBuilder{scheme: scheme}
}

// Scheme returns the scheme URLs are built with.
func (b URLBuilder) Scheme() Scheme {
	if b.scheme == "" {
		return DefaultScheme
	}
	return b.scheme
}

// Build returns the URL for path on the endpoint fqdn. The fqdn may
// include a port ("host:8443", "[fe80::1]:443"). The path may include a
// query string; a missing leading "/" is added.
//
// Build also reports an invalid scheme. That can only come from the
// scheme passed to NewURLBuilder, so callers should validate configuration
// at startup (see ParseScheme) rather than rely on this.
func (b URLBuilder) Build(fqdn, path string) (*url.URL, error) {
	switch b.Scheme() {
	case HTTPS, HTTP:
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidScheme, b.scheme)
	}

	host, err := endpointHost(fqdn)
	if err != nil {
		return nil, err
	}

	ref, err := url.Parse(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrInvalidPath, path, err)
	}
	if ref.Scheme != "" || ref.Host != "" || ref.User != nil || ref.Opaque != "" {
		return nil, fmt.Errorf("%w: %q: must be a path, not a URL", ErrInvalidPath, path)
	}

	u := &url.URL{
		Scheme:   string(b.Scheme()),
		Host:     host,
		Path:     ref.Path,
		RawPath:  ref.RawPath,
		RawQuery: ref.RawQuery,
		Fragment: ref.Fragment,
	}
	if !strings.HasPrefix(u.Path, "/") {
		u.Path = "/" + u.Path
		if u.RawPath != "" {
			u.RawPath = "/" + u.RawPath
		}
	}
	return u, nil
}

// BuildString is Build, returning the URL as a string.
func (b URLBuilder) BuildString(fqdn, path string) (string, error) {
	u, err := b.Build(fqdn, path)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

// endpointHost validates and formats fqdn as a URL host (with optional port).
func endpointHost(fqdn string) (string, error) {
	fqdn = strings.TrimSpace(fqdn)
	if fqdn == "" {
		return "", ErrEmptyFQDN
	}

	host := fqdn
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is6() {
		// Bare IPv6 literal; a URL host needs brackets.
		host = "[" + host + "]"
	}

	u, err := url.Parse("https://" + host)
	if err != nil || u.Host != host || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: %q", ErrInvalidFQDN, fqdn)
	}
	if u.Hostname() == "" {
		return "", ErrEmptyFQDN
	}
	if strings.HasPrefix(u.Host, "[") {
		if addr, err := netip.ParseAddr(u.Hostname()); err != nil || !addr.Is6() {
			return "", fmt.Errorf("%w: %q", ErrInvalidFQDN, fqdn)
		}
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", fmt.Errorf("%w: %q", ErrInvalidFQDN, fqdn)
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "", fmt.Errorf("%w: %q", ErrInvalidFQDN, fqdn)
	}
	return u.Host, nil
}
