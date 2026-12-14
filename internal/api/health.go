/*
 * (C) Copyright [2022-2023,2025] Hewlett Packard Enterprise Development LP
 *
 * Permission is hereby granted, free of charge, to any person obtaining a
 * copy of this software and associated documentation files (the "Software"),
 * to deal in the Software without restriction, including without limitation
 * the rights to use, copy, modify, merge, publish, distribute, sublicense,
 * and/or sell copies of the Software, and to permit persons to whom the
 * Software is furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included
 * in all copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL
 * THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR
 * OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE,
 * ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR
 * OTHER DEALINGS IN THE SOFTWARE.
 */

package api

import (
	"errors"
	"net/http"

	base "github.com/Cray-HPE/hms-base/v2"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/domain"
	"github.com/openchami/power-control/v2/internal/model"
)

type HealthService interface {
	IsReady() bool
	Health() domain.HealthStatus
}

// HealthHandler serves liveness, readiness, and health endpoints.
type HealthHandler struct {
	service HealthService
	logger  logrus.Ext1FieldLogger
}

// NewHealthHandler constructs a HealthHandler. Callers must pass a
// non-nil service implementation (not a typed nil pointer).
func NewHealthHandler(service HealthService, logger logrus.Ext1FieldLogger) (*HealthHandler, error) {
	if service == nil {
		return nil, errors.New("must supply valid health service")
	}
	if logger == nil {
		return nil, errors.New("must supply valid logger")
	}
	return &HealthHandler{
		service: service,
		logger:  logger,
	}, nil
}

func (h *HealthHandler) Routes() Routes {
	return Routes{
		{
			Name:        "GetLiveness",
			Method:      http.MethodGet,
			Pattern:     "/liveness",
			HandlerFunc: h.GetLiveness,
		},
		{
			Name:        "GetReadiness",
			Method:      http.MethodGet,
			Pattern:     "/readiness",
			HandlerFunc: h.GetReadiness,
		},
		{
			Name:        "GetHealth",
			Method:      http.MethodGet,
			Pattern:     "/health",
			HandlerFunc: h.GetHealth,
		},
	}
}

// GetLiveness returns the microservice liveness indicator. Any response means we're live.
func (h *HealthHandler) GetLiveness(w http.ResponseWriter, req *http.Request) {
	base.DrainAndCloseRequestBody(req)

	w.WriteHeader(http.StatusNoContent)
}

// GetReadiness returns the microservice readiness indicator.
func (h *HealthHandler) GetReadiness(w http.ResponseWriter, req *http.Request) {
	base.DrainAndCloseRequestBody(req)

	if h.service.IsReady() {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// GetHealth returns various health information.
func (h *HealthHandler) GetHealth(w http.ResponseWriter, req *http.Request) {
	base.DrainAndCloseRequestBody(req)

	rspData := h.service.Health()
	pb := model.Passback{StatusCode: http.StatusOK, Obj: rspData}
	writeHeaders(w, pb, h.logger)
}
