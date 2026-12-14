package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	base "github.com/Cray-HPE/hms-base/v2"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/auth"
	"github.com/openchami/power-control/v2/internal/hsm"
	"github.com/openchami/power-control/v2/internal/logger"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

// Default Port to use
const defaultPORT = "28007"

const defaultSMSServer = "https://api-gw-service-nmn/apis/smd"

// The ETCD database volume usage can grow significantly if services are making
// many transition/power-cap requests in succession. These values can be used
// to mitigate the usage. PCS will keep completed transactions/power-cap
// operations until there are MAX_NUM_COMPLETED or they expire after
// EXPIRE_TIME_MINS at which point PCS will start deleting the oldest entries.
// NOTE: Transactions and power-cap operations are counted separately for
//
//	MAX_NUM_COMPLETED.
const (
	defaultMaxNumCompleted = 20000 // Maximum number of completed records to keep (default 20k).
	defaultExpireTimeMins  = 1440  // Time, in mins, to keep completed records (default 24 hours).
)

const (
	dfltMaxHTTPRetries = 5
	dfltMaxHTTPTimeout = 40
	dfltMaxHTTPBackoff = 8
)

const (
	fakeVaultUserEnv     = "PCS_FAKE_VAULT_REDFISH_USER"
	fakeVaultPasswordEnv = "PCS_FAKE_VAULT_REDFISH_PASSWORD"
)

// totalShutdownTimeout is the combined budget for draining the HTTP server and
// stopping background services, sized to fit within Kubernetes' default 30s
// terminationGracePeriodSeconds.
const totalShutdownTimeout = 25 * time.Second

const (
	authProviderJWKS       = "jwks"
	authProviderTokenSmith = "tokensmith"
	authProviderOAuth2     = "oauth2"
)

// pcsConfig holds the configuration for the Power Control Service (PCS).
type pcsConfig struct {
	smdAuthProvider        string
	tokensmithClient       auth.TokensmithClientConfig
	authProvider           string
	jwksURL                string
	tokensmith             auth.TokensmithConfig
	fakeVaultEnabled       bool
	vaultEnabled           bool
	vaultKeypath           string
	stateManagerServer     string
	hsmLockEnabled         bool
	credCacheDuration      int
	maxNumCompleted        int
	expireTimeMins         int
	jawsMonitor            bool
	jawsMonitorInterval    int
	jawsInsecureSkipVerify bool
	disableHardwareHTTPS   bool
}

// etcdConfig holds the configuration for the ETCD storage (if that is used).
type etcdConfig struct {
	disableSizeChecks bool
	pageSize          int
	maxObjectSize     int
	maxMessageLength  int
}

// fakeVault holds fake BMC credentials to use when the fake Vault is enabled.
type fakeVault struct {
	User     string
	Password string
}

// runPCS runs the Power Control Service (PCS).
func runPCS(ctx context.Context, pcs *pcsConfig, etcd *etcdConfig, postgres *storage.PostgresConfig, oauth2Config *auth.OAuth2Config) error {
	logger.Log.SetReportCaller(true)

	runCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	var (
		shutdownOnce   sync.Once
		shutdownCtx    context.Context
		shutdownCancel context.CancelFunc
	)
	getShutdownCtx := func() context.Context {
		shutdownOnce.Do(func() {
			shutdownCtx, shutdownCancel = context.WithTimeout(context.Background(), totalShutdownTimeout)
		})
		return shutdownCtx
	}
	defer func() {
		if shutdownCancel != nil {
			shutdownCancel()
		}
	}()

	authentication, err := buildInboundAuth(runCtx, pcs)
	if err != nil {
		return err
	}

	smdTokenSource, err := buildSMDTokenSource(runCtx, pcs, oauth2Config, logger.Log)
	if err != nil {
		return err
	}

	serviceName, err := base.GetServiceInstanceName()
	if err != nil {
		serviceName = "PCS"
		logger.Log.Errorf("Can't get service instance name, using %s", serviceName)
	}

	logger.Log.Info("Service/Instance name: " + serviceName)
	logger.Log.Info("SMS Server: " + pcs.stateManagerServer)
	logger.Log.Info("HSM Lock Enabled: ", pcs.hsmLockEnabled)
	logger.Log.Info("Vault Enabled: ", pcs.vaultEnabled)
	logger.Log.Info("Fake Vault Enabled: ", pcs.fakeVaultEnabled)
	logger.Log.Info("Max Completed Records: ", pcs.maxNumCompleted)
	logger.Log.Info("Completed Record Expire Time: ", pcs.expireTimeMins)

	baseTrsTaskTimeout := parseEnvInt("PCS_BASE_TRS_TASK_TIMEOUT", 40, logger.Log)
	baseTRSTask := newBaseTRSTask(serviceName, time.Duration(baseTrsTaskTimeout)*time.Second)

	trsLogger := logrus.New()
	trsLogger.SetFormatter(&logrus.TextFormatter{
		FullTimestamp: true,
	})
	trsLogger.SetLevel(logger.Log.GetLevel())
	trsLogger.SetReportCaller(true)

	workerSec := &taskrun.TRSHTTPLocal{Logger: trsLogger}
	var tlocRF taskrun.TrsAPI = workerSec

	// Set up TRS TLOC and HTTP clients before starting any workers.
	caURI := configureCertsEnv(logger.Log)
	tlocRF.Init(serviceName, trsLogger)
	if smdTokenSource != nil {
		logger.Log.Infof("Configuring SMD client with %s", pcs.smdAuthProvider)
	}
	_, smdClient, err := initHTTPClients(caURI, tlocRF, smdTokenSource)
	if err != nil {
		return err
	}

	dsp, err := buildStorage(os.Getenv("STORAGE"), etcd, postgres, logger.Log)
	if err != nil {
		return err
	}
	closeStorage := true
	defer func() {
		if closeStorage {
			if err := dsp.Close(); err != nil {
				logger.Log.Errorf("Error closing storage provider: %v", err)
			}
		}
	}()

	hsmProvider, err := hsm.NewHSMv2(hsm.Config{
		SvcName:       serviceName,
		Logger:        logger.Log.WithField("component", "hsm"),
		LockEnabled:   pcs.hsmLockEnabled,
		SMUrl:         pcs.stateManagerServer,
		SVCHttpClient: smdClient,
	})
	if err != nil {
		return fmt.Errorf("initialize HSM provider: %w", err)
	}

	cs, err := buildCredStore(runCtx, pcs, logger.Log)
	if err != nil {
		return err
	}

	podName, err := os.Hostname()
	if err != nil {
		podName = "unknown_pod_name"
	}

	router, runners, err := buildServices(authentication, pcs, baseTRSTask, tlocRF, dsp, hsmProvider, cs, podName, caURI, logger.Log)
	if err != nil {
		return err
	}
	startAll(runCtx, runners)
	defer func() {
		// Runs before dsp.Close() (LIFO). If background workers time out, skip
		// closing storage so running workers don't hit closed-store errors.
		if !stopAll(getShutdownCtx(), logger.Log, runners) {
			closeStorage = false
		}
	}()

	if err := serve(runCtx, ":"+defaultPORT, router, getShutdownCtx, logger.Log); err != nil {
		return err
	}

	logger.Log.Info("Done. Exiting.")
	return nil
}
