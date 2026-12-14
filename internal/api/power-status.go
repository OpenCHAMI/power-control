/*
 * (C) Copyright [2021-2025] Hewlett Packard Enterprise Development LP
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
	"encoding/json"
	"errors"
	"io"
	"net/http"

	base "github.com/Cray-HPE/hms-base/v2"
	"github.com/Cray-HPE/hms-xname/xnametypes"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/model"
)

type PowerStatusService interface {
	GetPowerStatus(xnames []string, pwrStateFilter model.PowerStateFilter, mgmtStateFilter model.ManagementStateFilter) model.Passback
}

// PowerStatusHandler serves power-status HTTP endpoints.
type PowerStatusHandler struct {
	service PowerStatusService
	logger  logrus.Ext1FieldLogger
}

// NewPowerStatusHandler constructs a PowerStatusHandler. Callers must pass a
// non-nil service implementation (not a typed nil pointer).
func NewPowerStatusHandler(service PowerStatusService, logger logrus.Ext1FieldLogger) (*PowerStatusHandler, error) {
	if service == nil {
		return nil, errors.New("must supply valid power-status service")
	}
	if logger == nil {
		return nil, errors.New("must supply valid logger")
	}
	return &PowerStatusHandler{
		service: service,
		logger:  logger,
	}, nil
}

func (h *PowerStatusHandler) Routes() Routes {
	return Routes{
		{
			Name:        "GetPowerStatus",
			Method:      http.MethodGet,
			Pattern:     "/power-status",
			HandlerFunc: h.GetPowerStatus,
		},
		{
			Name:        "PostPowerStatus",
			Method:      http.MethodPost,
			Pattern:     "/power-status",
			HandlerFunc: h.PostPowerStatus,
		},
	}
}

// Helper function that does the real work of GetPowerStatus and PostPowerStatus.
func (h *PowerStatusHandler) doGetPowerStatus(w http.ResponseWriter,
	xnamesReq []string,
	powerStateFilterReq, managementStateFilterReq string) {
	var pb model.Passback

	psf, err := model.ToPowerStateFilter(powerStateFilterReq)
	if err != nil {
		pb = model.BuildErrorPassback(http.StatusBadRequest, err)
		h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("Invalid PowerStateFilter")
		writeHeaders(w, pb, h.logger)
		return
	}

	msf, err := model.ToManagementStateFilter(managementStateFilterReq)
	if err != nil {
		pb = model.BuildErrorPassback(http.StatusBadRequest, err)
		h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("Invalid ManagementStateFilter")
		writeHeaders(w, pb, h.logger)
		return
	}
	//validates the schema of the xname, not that the xname actually exists; that requires a HSM call.
	xnames, badXnames := xnametypes.ValidateCompIDs(xnamesReq, true)
	if len(badXnames) > 0 {
		errormsg := "invalid xnames detected:"
		for _, badxname := range badXnames {
			errormsg += " " + badxname
		}
		err := errors.New(errormsg)
		pb = model.BuildErrorPassback(http.StatusBadRequest, err)
		h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode, "xnames": badXnames}).Error("Invalid xnames detected")
		writeHeaders(w, pb, h.logger)
		return
	}

	pb = h.service.GetPowerStatus(xnames, psf, msf)
	writeHeaders(w, pb, h.logger)
}

// GetPowerStatus returns the power status of the hardware.
func (h *PowerStatusHandler) GetPowerStatus(w http.ResponseWriter, req *http.Request) {
	queryParams := req.URL.Query()

	base.DrainAndCloseRequestBody(req)

	xnamesReq := queryParams["xname"]
	powerStateFilterReq := queryParams.Get("powerStateFilter")
	managementStateFilterReq := queryParams.Get("managementStateFilter")

	h.doGetPowerStatus(w, xnamesReq, powerStateFilterReq, managementStateFilterReq)
}

// PostPowerStatus returns the power status of the hardware with parameters in the request payload.
func (h *PowerStatusHandler) PostPowerStatus(w http.ResponseWriter, req *http.Request) {
	var pb model.Passback
	var parameters model.PowerStatusParameter
	if req.Body != nil {
		body, err := io.ReadAll(req.Body)

		base.DrainAndCloseRequestBody(req)

		h.logger.WithFields(logrus.Fields{"body": string(body)}).Trace("Printing request body")

		if err != nil {
			pb := model.BuildErrorPassback(http.StatusInternalServerError, err)
			h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("Error detected retrieving body")
			writeHeaders(w, pb, h.logger)
			return
		}

		err = json.Unmarshal(body, &parameters)
		if err != nil {
			pb = model.BuildErrorPassback(http.StatusBadRequest, err)
			h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("Unparseable json")
			writeHeaders(w, pb, h.logger)
			return
		}
	} else {
		err := errors.New("empty body not allowed")
		pb = model.BuildErrorPassback(http.StatusBadRequest, err)
		h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("empty body")
		writeHeaders(w, pb, h.logger)
		return
	}

	h.doGetPowerStatus(w, parameters.Xnames, parameters.PowerStateFilter, parameters.ManagementStateFilter)
}
