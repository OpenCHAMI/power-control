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
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/model"
)

type PowerCapService interface {
	SnapshotPowerCap(parameters model.PowerCapSnapshotParameter) model.Passback
	PatchPowerCap(parameters model.PowerCapPatchParameter) model.Passback
	GetPowerCap() model.Passback
	GetPowerCapQuery(taskID uuid.UUID) model.Passback
}

// PowerCapHandler serves power-capping HTTP endpoints.
type PowerCapHandler struct {
	service PowerCapService
	logger  logrus.Ext1FieldLogger
}

// NewPowerCapHandler constructs a PowerCapHandler. Callers must pass a
// non-nil service implementation (not a typed nil pointer).
func NewPowerCapHandler(service PowerCapService, logger logrus.Ext1FieldLogger) (*PowerCapHandler, error) {
	if service == nil {
		return nil, errors.New("must supply valid power-cap service")
	}
	if logger == nil {
		return nil, errors.New("must supply valid logger")
	}
	return &PowerCapHandler{
		service: service,
		logger:  logger,
	}, nil
}

func (h *PowerCapHandler) Routes() Routes {
	return Routes{
		{
			Name:        "SnapshotPowerCap",
			Method:      http.MethodPost,
			Pattern:     "/power-cap/snapshot",
			HandlerFunc: h.SnapshotPowerCap,
		},
		{
			Name:        "PatchPowerCap",
			Method:      http.MethodPatch,
			Pattern:     "/power-cap",
			HandlerFunc: h.PatchPowerCap,
		},
		{
			Name:        "GetPowerCap",
			Method:      http.MethodGet,
			Pattern:     "/power-cap",
			HandlerFunc: h.GetPowerCap,
		},
		{
			Name:        "GetPowerCapQuery",
			Method:      http.MethodGet,
			Pattern:     "/power-cap/{taskID}",
			HandlerFunc: h.GetPowerCapQuery,
		},
	}
}

// SnapshotPowerCap creates a power cap snapshot for an array of xnames.
func (h *PowerCapHandler) SnapshotPowerCap(w http.ResponseWriter, req *http.Request) {
	var pb model.Passback
	var parameters model.PowerCapSnapshotParameter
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

		if len(parameters.Xnames) == 0 {
			err := errors.New("Xname list is empty. A list of xnames is required")
			pb = model.BuildErrorPassback(http.StatusBadRequest, err)
			h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode}).Error("Empty xname list")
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

	//Call the domain logic to do something!
	pb = h.service.SnapshotPowerCap(parameters)

	if !pb.IsError {
		location := "../power-cap/" + (pb.Obj.(model.PowerCapTaskCreation).TaskID.String())

		writeHeadersWithLocation(w, pb, location, h.logger)
	} else {
		writeHeaders(w, pb, h.logger)
	}
}

// PatchPowerCap patches power-cap values.
func (h *PowerCapHandler) PatchPowerCap(w http.ResponseWriter, req *http.Request) {
	var pb model.Passback
	var parameters model.PowerCapPatchParameter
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

	var badCtls []string
	for _, comp := range parameters.Components {
		isBad := false
		for _, ctl := range comp.Controls {
			if ctl.Name == "" || ctl.Value < 0 {
				isBad = true
			}
		}
		if isBad {
			badCtls = append(badCtls, comp.Xname)
		}
	}
	if len(badCtls) > 0 {
		errormsg := "Invalid control parameters for xnames detected "
		for _, xname := range badCtls {
			errormsg += xname + " "
		}
		err := errors.New(errormsg)
		pb = model.BuildErrorPassback(http.StatusBadRequest, err)
		h.logger.WithFields(logrus.Fields{"ERROR": err, "HttpStatusCode": pb.StatusCode, "xnames": badCtls}).Error("Invalid control parameters for xnames detected")
		writeHeaders(w, pb, h.logger)
		return
	}

	//Call the domain logic to do something!
	pb = h.service.PatchPowerCap(parameters)

	if !pb.IsError {
		location := "../power-cap/" + (pb.Obj.(model.PowerCapTaskCreation).TaskID.String())

		writeHeadersWithLocation(w, pb, location, h.logger)
	} else {
		writeHeaders(w, pb, h.logger)
	}
}

// GetPowerCap gets the PowerCap tasks array.
func (h *PowerCapHandler) GetPowerCap(w http.ResponseWriter, req *http.Request) {
	base.DrainAndCloseRequestBody(req)

	pb := h.service.GetPowerCap()
	writeHeaders(w, pb, h.logger)
}

// GetPowerCapQuery gets PowerCap information by ID.
func (h *PowerCapHandler) GetPowerCapQuery(w http.ResponseWriter, req *http.Request) {
	pb := getUUIDFromVars("taskID", req, h.logger)

	base.DrainAndCloseRequestBody(req)

	if pb.IsError {
		writeHeaders(w, pb, h.logger)
		return
	}
	taskID := pb.Obj.(uuid.UUID)
	pb = h.service.GetPowerCapQuery(taskID)
	writeHeaders(w, pb, h.logger)
}
