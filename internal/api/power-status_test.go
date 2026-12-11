// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/openchami/power-control/v2/internal/model"
)

type fakePowerStatus struct {
	getFn func([]string, model.PowerStateFilter, model.ManagementStateFilter) model.Passback
}

func (f fakePowerStatus) GetPowerStatus(xnames []string, psf model.PowerStateFilter, msf model.ManagementStateFilter) model.Passback {
	return f.getFn(xnames, psf, msf)
}

func TestPowerStatusHandlerValidation(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	_, err := NewPowerStatusHandler(nil, log)
	require.Error(t, err)
	_, err = NewPowerStatusHandler(fakePowerStatus{}, nil)
	require.Error(t, err)
}

func TestPowerStatusHandlerRoutes(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	handler, err := NewPowerStatusHandler(fakePowerStatus{
		getFn: func(xnames []string, psf model.PowerStateFilter, msf model.ManagementStateFilter) model.Passback {
			require.Equal(t, []string{"x0c0s0b0n0"}, xnames)
			require.Equal(t, model.PowerStateFilter_On, psf)
			require.Equal(t, model.ManagementStateFilter_available, msf)
			return model.BuildSuccessPassback(http.StatusOK, model.PowerStatus{})
		},
	}, log)
	require.NoError(t, err)

	router, err := NewRouter(noopAuth{}, log, nil, []RouteGroup{handler})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/power-status?xname=x0c0s0b0n0&powerStateFilter=on&managementStateFilter=available", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/power-status", bytes.NewBufferString(`{"xname":["x0c0s0b0n0"],"powerStateFilter":"on","managementStateFilter":"available"}`)))
	require.Equal(t, http.StatusOK, rec.Code)
}
