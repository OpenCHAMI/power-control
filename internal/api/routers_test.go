// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

type noopAuth struct{}

func (noopAuth) Wrap(next http.Handler) http.Handler { return next }

type denyAuth struct{}

func (denyAuth) Wrap(http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
}

func TestNewRouterValidation(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	_, err := NewRouter(nil, log, nil, nil)
	require.Error(t, err)
	_, err = NewRouter(noopAuth{}, nil, nil, nil)
	require.Error(t, err)
}

type stubRouteGroup struct {
	routes Routes
}

func (s stubRouteGroup) Routes() Routes { return s.routes }

func TestNewRouterPublicAndProtectedRoutes(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	publicGroup := stubRouteGroup{
		routes: Routes{{
			Name:    "PublicPing",
			Method:  http.MethodGet,
			Pattern: "/readiness",
			HandlerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			},
		}},
	}

	protectedGroup := stubRouteGroup{
		routes: Routes{{
			Name:    "ProtectedPing",
			Method:  http.MethodGet,
			Pattern: "/protected",
			HandlerFunc: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			},
		}},
	}

	router, err := NewRouter(
		denyAuth{},
		log,
		[]RouteGroup{publicGroup},
		[]RouteGroup{protectedGroup},
	)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/readiness", nil))
	require.Equal(t, http.StatusNoContent, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/protected", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}
