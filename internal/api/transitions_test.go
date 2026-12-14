// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/openchami/power-control/v2/internal/model"
)

type fakeTransitions struct {
	createFn func(model.TransitionParameter) model.Passback
	getFn    func(uuid.UUID) model.Passback
	listFn   func() model.Passback
	abortFn  func(uuid.UUID) model.Passback
}

func (f fakeTransitions) CreateTransition(p model.TransitionParameter) model.Passback {
	return f.createFn(p)
}
func (f fakeTransitions) GetTransition(id uuid.UUID) model.Passback     { return f.getFn(id) }
func (f fakeTransitions) GetTransitionStatuses() model.Passback         { return f.listFn() }
func (f fakeTransitions) AbortTransitionID(id uuid.UUID) model.Passback { return f.abortFn(id) }

func TestTransitionHandlerValidation(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	_, err := NewTransitionHandler(nil, log)
	require.Error(t, err)
	_, err = NewTransitionHandler(fakeTransitions{}, nil)
	require.Error(t, err)
}

func TestTransitionHandlerRoutes(t *testing.T) {
	t.Parallel()
	transitionID := uuid.New()
	log := logrus.New()

	handler, err := NewTransitionHandler(fakeTransitions{
		createFn: func(p model.TransitionParameter) model.Passback {
			require.Equal(t, "Off", p.Operation)
			return model.BuildSuccessPassback(http.StatusOK, model.TransitionCreation{
				TransitionID: transitionID,
				Operation:    "Off",
			})
		},
		getFn: func(id uuid.UUID) model.Passback {
			require.Equal(t, transitionID, id)
			return model.BuildSuccessPassback(http.StatusOK, model.TransitionResp{TransitionID: id})
		},
		listFn: func() model.Passback {
			return model.BuildSuccessPassback(http.StatusOK, model.TransitionRespArray{})
		},
		abortFn: func(id uuid.UUID) model.Passback {
			require.Equal(t, transitionID, id)
			return model.BuildSuccessPassback(http.StatusAccepted, model.TransitionAbortResp{AbortStatus: "Accepted"})
		},
	}, log)
	require.NoError(t, err)

	router, err := NewRouter(noopAuth{}, log, nil, []RouteGroup{handler})
	require.NoError(t, err)

	t.Run("create transition sets location header", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodPost, "/v1/transitions", bytes.NewBufferString(`{"operation":"Off","location":[{"xname":"x0c0s0b0n0"}]}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "../transitions/"+transitionID.String(), rec.Header().Get("Location"))
	})

	t.Run("get and abort transition", func(t *testing.T) {
		t.Parallel()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/transitions/"+transitionID.String(), nil))
		require.Equal(t, http.StatusOK, rec.Code)

		rec = httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/v1/transitions/"+transitionID.String(), nil))
		require.Equal(t, http.StatusAccepted, rec.Code)
	})
}
