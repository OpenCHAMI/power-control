package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"

	"github.com/Cray-HPE/hms-certs/pkg/hms_certs"
	"github.com/sirupsen/logrus"
	"golang.org/x/oauth2"

	"github.com/openchami/power-control/v2/internal/logger"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

// initHTTPClients loads trust once, before clients are shared with workers or
// reservations. Certificate changes require a restart.
func initHTTPClients(caURI string, rfTloc taskrun.TrsAPI, tokenSource oauth2.TokenSource, log logrus.FieldLogger) (*hms_certs.HTTPClientPair, *hms_certs.HTTPClientPair, error) {
	var roots *x509.CertPool
	if caURI != "" {
		chain, err := hms_certs.FetchCAChain(caURI)
		if err != nil {
			return nil, nil, fmt.Errorf("load PCS_CA_URI %q: %w", caURI, err)
		}
		chain = hms_certs.TupleToNewline(chain)
		roots, err = x509.SystemCertPool()
		if err != nil {
			return nil, nil, fmt.Errorf("load system CA certificates: %w", err)
		}
		if !roots.AppendCertsFromPEM([]byte(chain)) {
			return nil, nil, fmt.Errorf("PCS_CA_URI %q contains no valid CA certificates", caURI)
		}
		if err := rfTloc.SetSecurity(taskrun.TRSHTTPLocalSecurity{CACertBundleData: chain}); err != nil {
			return nil, nil, fmt.Errorf("configure Redfish TRS security: %w", err)
		}
	}

	rfClient, err := newHTTPClientPair(roots, true, log)
	if err != nil {
		return nil, nil, fmt.Errorf("create Redfish HTTP client: %w", err)
	}
	smdClient, err := newHTTPClientPair(roots, false, log)
	if err != nil {
		return nil, nil, fmt.Errorf("create SMD HTTP client: %w", err)
	}
	if tokenSource != nil {
		// Both SMD pair entries use the same client; wrap its transport once.
		client := smdClient.SecureClient.HTTPClient
		client.Transport = &oauth2.Transport{
			Source: tokenSource,
			Base:   client.Transport,
		}
	}
	return rfClient, smdClient, nil
}

func newHTTPClientPair(roots *x509.CertPool, allowInsecure bool, log logrus.FieldLogger) (*hms_certs.HTTPClientPair, error) {
	client, err := hms_certs.CreateRetryableInsecureHTTPClient(dfltMaxHTTPTimeout, dfltMaxHTTPRetries, dfltMaxHTTPBackoff)
	if err != nil {
		return nil, err
	}
	// hms-certs leaves retryablehttp's default unleveled logger in place,
	// which prints every request URL regardless of LOG_LEVEL.
	client.Logger = logger.NewRetryableHTTPLogger(log)
	if roots != nil {
		client.HTTPClient.Transport = &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	}
	// hms-certs skips failover when both entries point to the same client.
	// Without a CA this preserves legacy behavior.
	pair := &hms_certs.HTTPClientPair{SecureClient: client, InsecureClient: client}
	if roots != nil && allowInsecure {
		pair.InsecureClient, err = hms_certs.CreateRetryableInsecureHTTPClient(dfltMaxHTTPTimeout, dfltMaxHTTPRetries, dfltMaxHTTPBackoff)
		if err != nil {
			return nil, err
		}
		pair.InsecureClient.Logger = logger.NewRetryableHTTPLogger(log)
	}
	return pair, nil
}
