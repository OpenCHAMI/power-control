// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package endpoint

import (
	"errors"
	"net/http"
	"testing"
)

const testPath = "/redfish/v1"

func assertBuild(t *testing.T, b URLBuilder, fqdn, path, want string) {
	t.Helper()
	got, err := b.BuildString(fqdn, path)
	if err != nil {
		t.Errorf("Build(%q, %q): unexpected error: %v", fqdn, path, err)
		return
	}
	if got != want {
		t.Errorf("Build(%q, %q) = %q, want %q", fqdn, path, got, want)
	}
	if _, err := http.NewRequest(http.MethodGet, got, nil); err != nil {
		t.Errorf("http.NewRequest(%q): unexpected error: %v", got, err)
	}
}

func TestBuildScheme(t *testing.T) {
	assertBuild(t, URLBuilder{}, "bmc", testPath, "https://bmc/redfish/v1")
	assertBuild(t, NewURLBuilder(HTTP), "bmc", testPath, "http://bmc/redfish/v1")
}

func TestBuildHost(t *testing.T) {
	for _, tc := range []struct{ fqdn, want string }{
		{"bmc:8443", "https://bmc:8443/redfish/v1"},
		{"10.1.2.3", "https://10.1.2.3/redfish/v1"},
		{"10.1.2.3:8000", "https://10.1.2.3:8000/redfish/v1"},
		{"fe80::1", "https://[fe80::1]/redfish/v1"},
		{"[fe80::1]", "https://[fe80::1]/redfish/v1"},
		{"[fe80::1]:8443", "https://[fe80::1]:8443/redfish/v1"},
	} {
		assertBuild(t, URLBuilder{}, tc.fqdn, testPath, tc.want)
	}
}

func TestBuildPath(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{"redfish/v1/Systems/1", "https://bmc/redfish/v1/Systems/1"},
		{"redfish/v1/a%2Fb", "https://bmc/redfish/v1/a%2Fb"},
		{"/redfish/v1/Chassis/1/Power?$expand=.", "https://bmc/redfish/v1/Chassis/1/Power?$expand=."},
	} {
		assertBuild(t, URLBuilder{}, "bmc", tc.path, tc.want)
	}
}

func TestBuildErrors(t *testing.T) {
	for _, tc := range []struct {
		name       string
		scheme     Scheme
		fqdn, path string
		want       error
	}{
		{"empty fqdn", "", "", testPath, ErrEmptyFQDN},
		{"port without host", "", ":443", testPath, ErrEmptyFQDN},
		{"fqdn with path", "", "bmc/redfish", testPath, ErrInvalidFQDN},
		{"fqdn with extra colon", "", "bmc:443:x", testPath, ErrInvalidFQDN},
		{"empty port", "", "bmc:", testPath, ErrInvalidFQDN},
		{"port zero", "", "bmc:0", testPath, ErrInvalidFQDN},
		{"port out of range", "", "bmc:65536", testPath, ErrInvalidFQDN},
		{"bracketed hostname", "", "[bmc]", testPath, ErrInvalidFQDN},
		{"malformed path escape", "", "bmc", "/redfish/v1/%zz", ErrInvalidPath},
		{"absolute URL as path", "", "bmc", "https://evil/redfish/v1", ErrInvalidPath},
		{"network-path reference", "", "bmc", "//evil/redfish/v1", ErrInvalidPath},
		// NewURLBuilder can't fail, so Build has to catch a bad scheme.
		{"unknown scheme", "ftp", "bmc", testPath, ErrInvalidScheme},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewURLBuilder(tc.scheme).BuildString(tc.fqdn, tc.path)
			if !errors.Is(err, tc.want) {
				t.Errorf("Build(%q, %q) = %q, %v; want error %v", tc.fqdn, tc.path, got, err, tc.want)
			}
		})
	}
}

// The old code built URLs as "https://" + fqdn + path and let
// http.NewRequest parse them. Make sure the builder produces the same URL
// for the kinds of inputs SMD gives us.
func TestBuildMatchesLegacyConcatenation(t *testing.T) {
	for _, in := range []struct{ fqdn, path string }{
		{"x3000c0s1b0", "/redfish/v1/Systems/Node0/Actions/ComputerSystem.Reset"},
		{"10.254.1.4", "/redfish/v1/Systems/1"},
		{"bmc.example.com:5000", "/redfish/v1/Systems/QSBP82909274"},
		{"x3000m0", "/jaws/control/outlets/BA35"},
		{"x3000c0s1b0", "/redfish/v1/Chassis/1/Power#/PowerControl/0"},
		{"x3000c0s1b0", "/redfish/v1/Systems/1%2F2"},
	} {
		req, err := http.NewRequest(http.MethodGet, "https://"+in.fqdn+in.path, nil)
		if err != nil {
			t.Fatalf("legacy parse of %q failed: %v", in.fqdn+in.path, err)
		}
		assertBuild(t, URLBuilder{}, in.fqdn, in.path, req.URL.String())
	}
}

func TestParseScheme(t *testing.T) {
	for in, want := range map[string]Scheme{
		"":       HTTPS,
		"https":  HTTPS,
		" http ": HTTP,
		"Http":   HTTP,
	} {
		got, err := ParseScheme(in)
		if err != nil || got != want {
			t.Errorf("ParseScheme(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"ftp", "https://"} {
		if _, err := ParseScheme(in); !errors.Is(err, ErrInvalidScheme) {
			t.Errorf("ParseScheme(%q): got %v, want ErrInvalidScheme", in, err)
		}
	}
}
