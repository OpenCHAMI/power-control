//go:build !integration_tests

// MIT License
//
// (C) Copyright [2022-2025] Hewlett Packard Enterprise Development LP
//
// Permission is hereby granted, free of charge, to any person obtaining a
// copy of this software and associated documentation files (the "Software"),
// to deal in the Software without restriction, including without limitation
// the rights to use, copy, modify, merge, publish, distribute, sublicense,
// and/or sell copies of the Software, and to permit persons to whom the
// Software is furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included
// in all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL
// THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR
// OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE,
// ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR
// OTHER DEALINGS IN THE SOFTWARE.

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	base "github.com/Cray-HPE/hms-base/v2"
	"github.com/Cray-HPE/hms-certs/pkg/hms_certs"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/openchami/power-control/v2/internal/credstore"
	"github.com/openchami/power-control/v2/internal/domain"
	"github.com/openchami/power-control/v2/internal/hsm"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

type Models_TS struct {
	suite.Suite
	handler   *HealthHandler
	svcClient *hms_certs.HTTPClientPair
}

// Since we're not actually running PCS per se, we have to set up dependencies
// ourselves to connect to the other services.
func (suite *Models_TS) setupHandler() {
	var err error
	glogger := logrus.New()

	smsServer := os.Getenv("SMS_SERVER")
	if smsServer == "" {
		smsServer = "http://blah/blah"
	}
	suite.svcClient, err = hms_certs.CreateRetryableHTTPClientPair("", 10, 2, 4)
	suite.Assert().Equal(nil, err,
		"ERROR creating retryable client pair: %v", err)
	hsmProvider, err := hsm.NewHSMv2(hsm.Config{
		SvcName: "HSMLayerTest", Logger: glogger,
		LockEnabled: false, SMUrl: smsServer,
		SVCHttpClient: suite.svcClient,
	})
	suite.Assert().Equal(err, nil, "ERROR calling NewHSMv2(): %v", err)

	var tlocRF taskrun.TrsAPI = &taskrun.TRSHTTPLocal{}
	tlocRF.Init("HealthTest", glogger)

	var dsp storage.StorageProvider = &storage.MEMStorage{
		Logger: glogger,
	}
	dsp.Init(glogger)

	var cs credstore.CredStoreProvider

	ve := os.Getenv("VAULT_ENABLED")
	vkp := os.Getenv("VAULT_KEYPATH")
	if ve != "" {
		cs, err = credstore.NewVaultStore(context.Background(), credstore.VaultConfig{
			Logger:            glogger,
			CredCacheDuration: 600,
			VaultKeypath:      vkp,
		})
		suite.Require().NoError(err)
	}

	healthSvc, err := domain.NewHealthService(domain.HealthConfig{
		Storage:      dsp,
		HSM:          hsmProvider,
		Credentials:  cs,
		TaskRunner:   tlocRF,
		VaultEnabled: ve != "",
		Logger:       glogger,
	})
	suite.Require().NoError(err)
	suite.handler, err = NewHealthHandler(healthSvc, glogger)
	suite.Require().NoError(err)
}

//Convenience func to do HTTP requests to prevent code duplication.

func (suite *Models_TS) doHTTP(url string, method string, pld []byte) ([]byte, int, error) {
	var rdata []byte
	var req *http.Request
	var err error

	if method == http.MethodGet {
		req, err = http.NewRequest(method, url, nil)
	} else {
		req, err = http.NewRequest(method, url, bytes.NewBuffer(pld))
	}
	if err != nil {
		return rdata, 0, fmt.Errorf("Error creating HTTP request: %v", err)
	}

	rsp, perr := suite.svcClient.Do(req)
	defer base.DrainAndCloseResponseBody(rsp)

	if perr != nil {
		return rdata, 0, fmt.Errorf("Error performing http %s: %v", method, perr)
	}

	rdata, err = io.ReadAll(rsp.Body)

	if err != nil {
		return rdata, 0, fmt.Errorf("Error reading http rsp body: %v", err)
	}

	return rdata, rsp.StatusCode, nil
}

func (suite *Models_TS) TestHealthStuff() {
	var rsp []byte
	var scode int
	var err error
	var hrsp domain.HealthStatus

	t := suite.T()

	suite.setupHandler()

	smServer := httptest.NewServer(http.HandlerFunc(suite.handler.GetLiveness))
	defer smServer.Close()
	_, scode, err = suite.doHTTP(smServer.URL, http.MethodGet, nil)
	suite.Assert().Equal(nil, err, "ERROR doing HTTP call to /liveness API: %v", err)
	suite.Assert().Equal(http.StatusNoContent, scode,
		"Bad status code: %d, was expecting %d", scode, http.StatusNoContent)

	smServer2 := httptest.NewServer(http.HandlerFunc(suite.handler.GetReadiness))
	defer smServer2.Close()
	_, scode, err = suite.doHTTP(smServer2.URL, http.MethodGet, nil)
	suite.Assert().Equal(nil, err, "ERROR doing HTTP call to /readiness API: %v", err)
	suite.Assert().Equal(http.StatusNoContent, scode,
		"Bad status code: %d, was expecting %d", scode, http.StatusNoContent)

	smServer3 := httptest.NewServer(http.HandlerFunc(suite.handler.GetHealth))
	defer smServer3.Close()
	rsp, scode, err = suite.doHTTP(smServer3.URL, http.MethodGet, nil)
	suite.Assert().Equal(nil, err, "ERROR doing HTTP call to /health API: %v", err)
	suite.Assert().Equal(http.StatusOK, scode,
		"Bad status code: %d, was expecting %d", scode, http.StatusOK)

	err = json.Unmarshal(rsp, &hrsp)
	suite.Assert().Equal(nil, err, "ERROR unmarshalling /health response: %v", err)

	t.Logf("RSP: '%s'", string(rsp))

	crsp := "connected, responsive"
	suite.Assert().Equal(crsp, hrsp.KvStore,
		"Mismatching KVStore status, exp: '%s' got: '%s'", crsp, hrsp.KvStore)
	suite.Assert().Equal(crsp, hrsp.StateManager,
		"Mismatching StateManager status, exp: '%s' got: '%s'",
		crsp, hrsp.StateManager)
	suite.Assert().Equal(crsp, hrsp.Vault,
		"Mismatching Vault status, exp: '%s' got: '%s'",
		crsp, hrsp.Vault)
	suite.Assert().Equal(crsp+", local mode", hrsp.TaskRunner,
		"Mismatching TaskRunner status, exp: '%s' got: '%s'",
		crsp, hrsp.TaskRunner)
}

func Test_Stuff(t *testing.T) {
	suite.Run(t, new(Models_TS))
}

type fakeHealth struct {
	ready  bool
	status domain.HealthStatus
}

func (f fakeHealth) IsReady() bool               { return f.ready }
func (f fakeHealth) Health() domain.HealthStatus { return f.status }

func TestHealthHandlerValidation(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	_, err := NewHealthHandler(nil, log)
	require.Error(t, err)
	_, err = NewHealthHandler(fakeHealth{}, nil)
	require.Error(t, err)
}

func TestHealthHandlerRoutes(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	handler, err := NewHealthHandler(fakeHealth{
		ready: true,
		status: domain.HealthStatus{
			KvStore:      "connected, responsive",
			StateManager: "connected, responsive",
			Vault:        "disabled",
			TaskRunner:   "connected, responsive, local mode",
		},
	}, log)
	require.NoError(t, err)

	router, err := NewRouter(noopAuth{}, log, []RouteGroup{handler}, nil)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/readiness", nil))
	require.Equal(t, http.StatusNoContent, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var got domain.HealthStatus
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "disabled", got.Vault)
}
