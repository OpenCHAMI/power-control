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
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/model"
)

type TransitionService interface {
	CreateTransition(parameters model.TransitionParameter) model.Passback
	GetTransition(transitionID uuid.UUID) model.Passback
	GetTransitionStatuses() model.Passback
	AbortTransitionID(transitionID uuid.UUID) model.Passback
}

// TransitionHandler serves transition HTTP endpoints.
type TransitionHandler struct {
	service TransitionService
	logger  logrus.Ext1FieldLogger
}

// NewTransitionHandler constructs a TransitionHandler. Callers must pass a
// non-nil service implementation (not a typed nil pointer).
func NewTransitionHandler(service TransitionService, logger logrus.Ext1FieldLogger) (*TransitionHandler, error) {
	if service == nil {
		return nil, errors.New("must supply valid transition service")
	}
	if logger == nil {
		return nil, errors.New("must supply valid logger")
	}
	return &TransitionHandler{
		service: service,
		logger:  logger,
	}, nil
}

func (h *TransitionHandler) Routes() Routes {
	return Routes{
		{
			Name:        "GetTransitions",
			Method:      http.MethodGet,
			Pattern:     "/transitions",
			HandlerFunc: h.GetTransitions,
		},
		{
			Name:        "CreateTransition",
			Method:      http.MethodPost,
			Pattern:     "/transitions",
			HandlerFunc: h.CreateTransition,
		},
		{
			Name:        "GetTransitionID",
			Method:      http.MethodGet,
			Pattern:     "/transitions/{transitionID}",
			HandlerFunc: h.GetTransitions,
		},
		{
			Name:        "AbortTransitionID",
			Method:      http.MethodDelete,
			Pattern:     "/transitions/{transitionID}",
			HandlerFunc: h.AbortTransitionID,
		},
	}
}

// CreateTransition creates a transition and triggers a transition flow.
func (h *TransitionHandler) CreateTransition(w http.ResponseWriter, req *http.Request) {
	var pb model.Passback
	var parameters model.TransitionParameter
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

		//This will validate that the uuid is valid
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

	//Call the domain logic to validate and trigger the transition
	pb = h.service.CreateTransition(parameters)

	if !pb.IsError {
		location := "../transitions/" + (pb.Obj.(model.TransitionCreation).TransitionID.String())

		writeHeadersWithLocation(w, pb, location, h.logger)
	} else {
		writeHeaders(w, pb, h.logger)
	}
}

// GetTransitions returns all transitions or a specific transition by ID.
func (h *TransitionHandler) GetTransitions(w http.ResponseWriter, req *http.Request) {
	var pb model.Passback

	defer base.DrainAndCloseRequestBody(req)

	//If actionID is not in the params, then do ALL
	if chi.URLParam(req, "transitionID") != "" {
		//parse uuid and if its good then call GetTransition
		pb = getUUIDFromVars("transitionID", req, h.logger)

		if pb.IsError {
			writeHeaders(w, pb, h.logger)
			return
		}
		transitionID := pb.Obj.(uuid.UUID)
		pb = h.service.GetTransition(transitionID)
	} else {
		pb = h.service.GetTransitionStatuses()
	}
	writeHeaders(w, pb, h.logger)
}

// AbortTransitionID aborts a transition by transitionID.
func (h *TransitionHandler) AbortTransitionID(w http.ResponseWriter, req *http.Request) {
	pb := getUUIDFromVars("transitionID", req, h.logger)

	base.DrainAndCloseRequestBody(req)

	if pb.IsError {
		writeHeaders(w, pb, h.logger)
		return
	}
	transitionID := pb.Obj.(uuid.UUID)
	pb = h.service.AbortTransitionID(transitionID)
	writeHeaders(w, pb, h.logger)
}
