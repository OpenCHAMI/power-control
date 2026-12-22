// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Cray-HPE/hms-certs/pkg/hms_certs"
	"github.com/sirupsen/logrus"
	"golang.org/x/oauth2"

	"github.com/openchami/power-control/v2/internal/api"
	"github.com/openchami/power-control/v2/internal/auth"
	"github.com/openchami/power-control/v2/internal/credstore"
	"github.com/openchami/power-control/v2/internal/domain"
	"github.com/openchami/power-control/v2/internal/endpoint"
	"github.com/openchami/power-control/v2/internal/hsm"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

type runnable interface {
	Start(context.Context)
	Stop()
}

func startAll(ctx context.Context, runners []runnable) {
	for _, r := range runners {
		r.Start(ctx)
	}
}

// stopAll shuts down all background runners in parallel until they finish or
// ctx expires. It returns true if all runners exited cleanly before ctx ended.
func stopAll(ctx context.Context, log logrus.FieldLogger, runners []runnable) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		wg.Add(len(runners))
		for _, r := range runners {
			go func(r runnable) {
				defer wg.Done()
				r.Stop()
			}(r)
		}
		wg.Wait()
	}()
	select {
	case <-done:
		return true
	case <-ctx.Done():
		log.Warn("Timed out waiting for background services to stop; skipping storage close until process exit")
		return false
	}
}

func buildInboundAuth(ctx context.Context, pcs *pcsConfig) (auth.Auth, error) {
	switch pcs.authProvider {
	case authProviderJWKS:
		jwksURL := pcs.jwksURL
		if url := os.Getenv("PCS_JWKS_URL"); url != "" {
			jwksURL = url
		}
		return auth.NewJWKSAuth(ctx, auth.JWKSConfig{JWKSURL: jwksURL})
	case authProviderTokenSmith:
		return auth.NewTokenSmithAuth(ctx, pcs.tokensmith)
	default:
		return nil, fmt.Errorf("invalid auth-provider %q: use jwks or tokensmith", pcs.authProvider)
	}
}

func buildSMDTokenSource(ctx context.Context, pcs *pcsConfig, oauth2Config *auth.OAuth2Config, log logrus.FieldLogger) (oauth2.TokenSource, error) {
	switch pcs.smdAuthProvider {
	case authProviderOAuth2:
		if pcs.tokensmithClient.URL != "" || pcs.tokensmithClient.CAFile != "" {
			log.Warn("Ignoring outbound TokenSmith settings because smd-auth-provider is oauth2")
		}
		if oauth2Config != nil {
			return auth.NewOAuth2TokenSource(ctx, *oauth2Config), nil
		}
		return nil, nil
	case authProviderTokenSmith:
		if oauth2Config != nil {
			log.Warn("Ignoring OAuth2 settings because smd-auth-provider is tokensmith")
		}
		if strings.HasPrefix(pcs.tokensmithClient.URL, "http://") {
			log.Warn("Outbound TokenSmith uses HTTP: bootstrap and refresh tokens will be sent without TLS")
		}
		return auth.NewTokenSmithTokenSource(ctx, pcs.tokensmithClient)
	default:
		return nil, fmt.Errorf("invalid smd-auth-provider %q: use oauth2 or tokensmith", pcs.smdAuthProvider)
	}
}

// newBaseTRSTask builds the template HttpTask passed by value to TRS callers.
// CreateTaskList clones its Request per outgoing request batch.
func newBaseTRSTask(serviceName string, timeout time.Duration) taskrun.HttpTask {
	var baseTRSTask taskrun.HttpTask
	baseTRSTask.ServiceName = serviceName
	baseTRSTask.Timeout = timeout
	baseTRSTask.Request, _ = http.NewRequest(http.MethodGet, "", nil)
	baseTRSTask.Request.Header.Set("Content-Type", "application/json")
	baseTRSTask.Request.Header.Add("HMS-Service", baseTRSTask.ServiceName)
	return baseTRSTask
}

func configureCertsEnv(log logrus.FieldLogger) string {
	caURI := os.Getenv("PCS_CA_URI")
	if caURI != "" {
		log.Infof("Using PCS_CA_URI: %s", caURI)
	}
	if envstr := os.Getenv("PCS_VAULT_CA_CHAIN_PATH"); envstr != "" {
		log.Infof("Replacing default Vault CA Chain with: '%s'", envstr)
		hms_certs.ConfigParams.CAChainPath = envstr
	}
	if envstr := os.Getenv("PCS_VAULT_PKI_BASE"); envstr != "" {
		log.Infof("Replacing default Vault PKI Base with: '%s'", envstr)
		hms_certs.ConfigParams.VaultPKIBase = envstr
	}
	if envstr := os.Getenv("PCS_VAULT_PKI_PATH"); envstr != "" {
		log.Infof("Replacing default Vault PKI Path with: '%s'", envstr)
		hms_certs.ConfigParams.PKIPath = envstr
	}
	if envstr := os.Getenv("PCS_LOG_INSECURE_FAILOVER"); envstr != "" {
		yn, _ := strconv.ParseBool(envstr)
		if !yn {
			log.Infof("Not logging Redfish insecure failovers.")
			hms_certs.ConfigParams.LogInsecureFailover = false
		}
	}
	return caURI
}

func buildStorage(storageType string, etcd *etcdConfig, postgres *storage.PostgresConfig, log *logrus.Logger) (storage.StorageProvider, error) {
	var dsp storage.StorageProvider
	switch storageType {
	case "", "MEMORY":
		dsp = &storage.MEMStorage{
			Logger:            log,
			DisableSizeChecks: etcd.disableSizeChecks,
			PageSize:          etcd.pageSize,
			MaxMessageLen:     etcd.maxMessageLength,
			MaxEtcdObjectSize: etcd.maxObjectSize,
		}
		log.Info("Storage Provider: In Memory")
	case "ETCD":
		dsp = &storage.ETCDStorage{
			Logger:            log,
			DisableSizeChecks: etcd.disableSizeChecks,
			PageSize:          etcd.pageSize,
			MaxMessageLen:     etcd.maxMessageLength,
			MaxEtcdObjectSize: etcd.maxObjectSize,
		}
		log.Info("Storage Provider: ETCD")
	case "POSTGRES":
		dsp = &storage.PostgresStorage{
			Config: *postgres,
		}
		log.Info("Storage Provider: Postgres")
	default:
		return nil, fmt.Errorf("unrecognized storage type %q", storageType)
	}

	log.Info("Initializing storage provider")
	if err := dsp.Init(log); err != nil {
		return nil, fmt.Errorf("initialize storage provider: %w", err)
	}
	return dsp, nil
}

func buildCredStore(ctx context.Context, pcs *pcsConfig, log *logrus.Logger) (credstore.CredStoreProvider, error) {
	// TODO The original Vault configuration is awkward for proceeding with https://github.com/OpenCHAMI/roadmap/issues/74
	// Ideally we'd use a switch on a string flag, but the current flag is a bool. It's furthermore default true, so
	// annoying to make mutually exclusive.
	//
	// Handling that well would require breaking changes. Pending expanded support for several SecureStorage
	// implementations, the kludgy approach is to expect that setting the new default false --fake-vault-enabled
	// means you do want that, so we check it before --vault-enabled and return nil when Vault is disabled.
	if pcs.fakeVaultEnabled {
		// fakeVaultUserEnv and fakeVaultPasswordEnv are constant env-only args. We may or may not want full args
		// for them following a breaking redesign of credential store configuration. Env only is easier to work
		// with, since it doesn't require config struct plumbing, and is simpler to refactor as such. Env only is kinda
		// okay for them, since we don't need them in any other CLI command.
		mockUser, exists := os.LookupEnv(fakeVaultUserEnv)
		if !exists {
			return nil, fmt.Errorf("%s must be set if fake Vault is enabled", fakeVaultUserEnv)
		}
		mockPass, exists := os.LookupEnv(fakeVaultPasswordEnv)
		if !exists {
			return nil, fmt.Errorf("%s must be set if fake Vault is enabled", fakeVaultPasswordEnv)
		}
		return &credstore.MockStore{Username: mockUser, Password: mockPass}, nil
	}
	if pcs.vaultEnabled {
		// The CRAY_VAULT_AUTH_PATH and similar config for the original Vault SecureStorage are buried down in its package,
		// and can't be set via flags:
		// https://github.com/Cray-HPE/hms-securestorage/blob/v1.18.0/vaultAdapter.go#L382-L409
		return credstore.NewVaultStore(ctx, credstore.VaultConfig{
			Logger:            log.WithField("component", "credstore"),
			CredCacheDuration: pcs.credCacheDuration,
			VaultKeypath:      pcs.vaultKeypath,
		})
	}
	return nil, nil
}

func buildServices(
	authentication auth.Auth,
	pcs *pcsConfig,
	baseTRSTask taskrun.HttpTask,
	tlocRF taskrun.TrsAPI,
	dsp storage.StorageProvider,
	hsmProvider hsm.HSMProvider,
	cs credstore.CredStoreProvider,
	podName string,
	caURI string,
	log *logrus.Logger,
) (http.Handler, []runnable, error) {
	pwrSampleInterval := parseEnvInt("PCS_POWER_SAMPLE_INTERVAL", 30, log)
	statusTimeout := parseEnvInt("PCS_STATUS_TIMEOUT", 30, log)
	statusHttpRetries := parseEnvInt("PCS_STATUS_HTTP_RETRIES", 3, log)
	maxIdleConns := parseEnvInt("PCS_MAX_IDLE_CONNS", 4000, log)
	maxIdleConnsPerHost := parseEnvInt("PCS_MAX_IDLE_CONNS_PER_HOST", 4, log) // 4000 / 4 = 4 open conns for each of 1000 BMCs

	scheme := endpoint.HTTPS
	if pcs.disableHardwareHTTPS {
		scheme = endpoint.HTTP
		log.Warn("HTTPS is disabled for hardware endpoints; using HTTP")
	}
	urlBuilder := endpoint.NewURLBuilder(scheme)

	transitions, err := domain.NewTransitionService(domain.TransitionConfig{
		BaseTRSTask:     baseTRSTask,
		TaskRunner:      tlocRF,
		Storage:         dsp,
		HSM:             hsmProvider,
		Credentials:     cs,
		VaultEnabled:    pcs.vaultEnabled,
		MaxNumCompleted: pcs.maxNumCompleted,
		ExpireTimeMins:  pcs.expireTimeMins,
		PodName:         podName,
		Logger:          log.WithField("component", "transitions"),
		URLBuilder:      urlBuilder,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create transition service: %w", err)
	}

	powerCap, err := domain.NewPowerCapService(domain.PowerCapConfig{
		BaseTRSTask:     baseTRSTask,
		TaskRunner:      tlocRF,
		Storage:         dsp,
		HSM:             hsmProvider,
		Credentials:     cs,
		VaultEnabled:    pcs.vaultEnabled,
		MaxNumCompleted: pcs.maxNumCompleted,
		ExpireTimeMins:  pcs.expireTimeMins,
		PodName:         podName,
		Logger:          log.WithField("component", "power-cap"),
		URLBuilder:      urlBuilder,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create power-cap service: %w", err)
	}

	powerStatus, err := domain.NewPowerStatusMonitor(domain.PowerStatusConfig{
		Storage:             dsp,
		HSM:                 hsmProvider,
		Credentials:         cs,
		TaskRunner:          tlocRF,
		VaultEnabled:        pcs.vaultEnabled,
		PodName:             podName,
		Logger:              log.WithField("component", "power-status"),
		SampleInterval:      time.Duration(pwrSampleInterval) * time.Second,
		StatusTimeout:       statusTimeout,
		HTTPRetries:         statusHttpRetries,
		MaxIdleConns:        maxIdleConns,
		MaxIdleConnsPerHost: maxIdleConnsPerHost,
		Jaws: domain.JawsConfig{
			Enabled:            pcs.jawsMonitor,
			MonitorInterval:    pcs.jawsMonitorInterval,
			InsecureSkipVerify: pcs.jawsInsecureSkipVerify,
			CAURI:              caURI,
		},
		URLBuilder: urlBuilder,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create power-status monitor: %w", err)
	}

	health, err := domain.NewHealthService(domain.HealthConfig{
		Storage:      dsp,
		HSM:          hsmProvider,
		Credentials:  cs,
		TaskRunner:   tlocRF,
		VaultEnabled: pcs.vaultEnabled,
		Logger:       log.WithField("component", "health"),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create health service: %w", err)
	}

	transitionHandler, err := api.NewTransitionHandler(transitions, log.WithField("component", "api-transitions"))
	if err != nil {
		return nil, nil, fmt.Errorf("create transition handler: %w", err)
	}
	powerCapHandler, err := api.NewPowerCapHandler(powerCap, log.WithField("component", "api-power-cap"))
	if err != nil {
		return nil, nil, fmt.Errorf("create power-cap handler: %w", err)
	}
	powerStatusHandler, err := api.NewPowerStatusHandler(powerStatus, log.WithField("component", "api-power-status"))
	if err != nil {
		return nil, nil, fmt.Errorf("create power-status handler: %w", err)
	}
	healthHandler, err := api.NewHealthHandler(health, log.WithField("component", "api-health"))
	if err != nil {
		return nil, nil, fmt.Errorf("create health handler: %w", err)
	}

	router, err := api.NewRouter(
		authentication,
		log.WithField("component", "api"),
		[]api.RouteGroup{healthHandler},
		[]api.RouteGroup{api.NewIndexHandler(), transitionHandler, powerStatusHandler, powerCapHandler},
	)
	if err != nil {
		return nil, nil, fmt.Errorf("create router: %w", err)
	}

	runners := []runnable{powerStatus, transitions, powerCap}
	return router, runners, nil
}

func parseEnvInt(name string, defaultVal int, log logrus.FieldLogger) int {
	envstr := os.Getenv(name)
	if envstr == "" {
		return defaultVal
	}
	val, err := strconv.Atoi(envstr)
	if err != nil {
		log.Errorf("Invalid value of %s, defaulting to %d", name, defaultVal)
		return defaultVal
	}
	log.Infof("Using %s: %v", name, val)
	return val
}

func serve(ctx context.Context, addr string, handler http.Handler, getShutdownCtx func() context.Context, log logrus.FieldLogger) error {
	srv := &http.Server{Addr: addr, Handler: handler}
	errCh := make(chan error, 1)

	log.Info("**RUNNING -- Listening on " + strings.TrimPrefix(addr, ":"))
	go func() {
		err := srv.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()
	log.Info("REST collection server started on port " + strings.TrimPrefix(addr, ":"))

	select {
	case err := <-errCh:
		if err != nil {
			log.Errorf("REST collection server failed: %v", err)
			return err
		}
		log.Info("REST collection server shutdown.")
		return nil
	case <-ctx.Done():
		log.Info("Shutting down REST collection server...")
		if err := srv.Shutdown(getShutdownCtx()); err != nil {
			log.Errorf("Error shutting down REST collection server: %v", err)
			return err
		}
		err := <-errCh
		log.Info("REST collection server shutdown.")
		return err
	}
}
