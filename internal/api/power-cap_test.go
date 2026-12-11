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

type fakePowerCap struct {
	snapshotFn func(model.PowerCapSnapshotParameter) model.Passback
	patchFn    func(model.PowerCapPatchParameter) model.Passback
	listFn     func() model.Passback
	queryFn    func(uuid.UUID) model.Passback
}

func (f fakePowerCap) SnapshotPowerCap(p model.PowerCapSnapshotParameter) model.Passback {
	return f.snapshotFn(p)
}
func (f fakePowerCap) PatchPowerCap(p model.PowerCapPatchParameter) model.Passback {
	return f.patchFn(p)
}
func (f fakePowerCap) GetPowerCap() model.Passback                  { return f.listFn() }
func (f fakePowerCap) GetPowerCapQuery(id uuid.UUID) model.Passback { return f.queryFn(id) }

func TestPowerCapHandlerValidation(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	_, err := NewPowerCapHandler(nil, log)
	require.Error(t, err)
	_, err = NewPowerCapHandler(fakePowerCap{}, nil)
	require.Error(t, err)
}

func TestPowerCapHandlerRoutes(t *testing.T) {
	t.Parallel()
	powerCapID := uuid.New()
	log := logrus.New()

	handler, err := NewPowerCapHandler(fakePowerCap{
		snapshotFn: func(p model.PowerCapSnapshotParameter) model.Passback {
			require.Equal(t, []string{"x0c0s0b0n0"}, p.Xnames)
			return model.BuildSuccessPassback(http.StatusOK, model.PowerCapTaskCreation{TaskID: powerCapID})
		},
		patchFn: func(p model.PowerCapPatchParameter) model.Passback {
			return model.BuildSuccessPassback(http.StatusOK, model.PowerCapTaskCreation{TaskID: powerCapID})
		},
		listFn: func() model.Passback {
			return model.BuildSuccessPassback(http.StatusOK, model.PowerCapTaskRespArray{})
		},
		queryFn: func(id uuid.UUID) model.Passback {
			require.Equal(t, powerCapID, id)
			return model.BuildSuccessPassback(http.StatusOK, model.PowerCapTaskResp{TaskID: id})
		},
	}, log)
	require.NoError(t, err)

	router, err := NewRouter(noopAuth{}, log, nil, []RouteGroup{handler})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/power-cap/snapshot", bytes.NewBufferString(`{"xnames":["x0c0s0b0n0"]}`)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "../power-cap/"+powerCapID.String(), rec.Header().Get("Location"))

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/power-cap/"+powerCapID.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)
}
