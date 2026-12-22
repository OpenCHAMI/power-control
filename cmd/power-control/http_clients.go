package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"

	"github.com/Cray-HPE/hms-certs/pkg/hms_certs"
	"golang.org/x/oauth2"

	"github.com/openchami/power-control/v2/internal/taskrun"
)

// initHTTPClients configures TRS trust for Redfish and returns the SMD client. It
// loads trust once, before clients are shared with workers or reservations.
// Certificate changes require a restart.
func initHTTPClients(caURI string, rfTloc taskrun.TrsAPI, tokenSource oauth2.TokenSource) (*hms_certs.HTTPClientPair, error) {
	var roots *x509.CertPool
	if caURI != "" {
		chain, err := hms_certs.FetchCAChain(caURI)
		if err != nil {
			return nil, fmt.Errorf("load PCS_CA_URI %q: %w", caURI, err)
		}
		chain = hms_certs.TupleToNewline(chain)
		roots, err = x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("load system CA certificates: %w", err)
		}
		if !roots.AppendCertsFromPEM([]byte(chain)) {
			return nil, fmt.Errorf("PCS_CA_URI %q contains no valid CA certificates", caURI)
		}
		if err := rfTloc.SetSecurity(taskrun.TRSHTTPLocalSecurity{CACertBundleData: chain}); err != nil {
			return nil, fmt.Errorf("configure Redfish TRS security: %w", err)
		}
	}

	client, err := hms_certs.CreateRetryableInsecureHTTPClient(dfltMaxHTTPTimeout, dfltMaxHTTPRetries, dfltMaxHTTPBackoff)
	if err != nil {
		return nil, fmt.Errorf("create SMD HTTP client: %w", err)
	}
	if roots != nil {
		client.HTTPClient.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	}
	if tokenSource != nil {
		client.HTTPClient.Transport = &oauth2.Transport{
			Source: tokenSource,
			Base:   client.HTTPClient.Transport,
		}
	}
	// hms-certs skips failover when both entries point to the same client.
	// Without a CA this preserves legacy behavior.
	return &hms_certs.HTTPClientPair{SecureClient: client, InsecureClient: client}, nil
}
