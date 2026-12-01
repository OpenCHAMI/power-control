/*
 * (C) Copyright [2021-2024] Hewlett Packard Enterprise Development LP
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
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/openchami/power-control/v2/internal/auth"
	"github.com/openchami/power-control/v2/internal/endpoint"
	"github.com/openchami/power-control/v2/internal/logger"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	openchami_logger "github.com/openchami/chi-middleware/log"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
)

// Route - struct containing name,method, pattern and handlerFunction to invoke.
type Route struct {
	Name        string
	Method      string
	Pattern     string
	HandlerFunc http.HandlerFunc
}

// Routes - a collection of Route
type Routes []Route

// Logger - used for logging what methods were invoked and how long they took to complete
func Logger(inner http.Handler, name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		inner.ServeHTTP(w, r)

		if name == "GetLiveness" ||
			name == "GetReadiness" ||
			name == "GetHealth" {
			logger.Log.Debugf(
				"%s %s %s %s",
				r.Method,
				r.RequestURI,
				name,
				time.Since(start),
			)
		} else {
			logger.Log.Printf(
				"%s %s %s %s",
				r.Method,
				r.RequestURI,
				name,
				time.Since(start),
			)
		}
	})
}

// NewRouter registers public and protected routes with request logging.
// urlBuilder is used to build endpoint URLs for operations the API starts.
func NewRouter(authentication auth.Auth, urlBuilder endpoint.URLBuilder) *chi.Mux {
	router := chi.NewRouter()
	// Setup logger
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	logger := zlog.Output(zerolog.ConsoleWriter{Out: os.Stderr})

	router.Use(middleware.RedirectSlashes)
	router.Use(middleware.RequestID)
	router.Use(openchami_logger.OpenCHAMILogger(logger))

	protected := router.With(authentication.Wrap)
	registerRoutes(router, protected, urlBuilder)
	RegisterPProfHandlers(router)

	return router
}

func registerRoutes(public, protected chi.Router, urlBuilder endpoint.URLBuilder) {
	for _, route := range protectedRoutes(urlBuilder) {
		handler := Logger(route.HandlerFunc, route.Name)
		protected.Method(route.Method, route.Pattern, handler)
		protected.Method(route.Method, "/v1"+route.Pattern, handler)
	}

	// Health routes bypass authentication and authorization.
	for _, route := range publicRoutes {
		var handler http.Handler = route.HandlerFunc
		handler = Logger(handler, route.Name)

		public.Method(route.Method, route.Pattern, handler)

		// With v1
		public.Method(route.Method, "/v1"+route.Pattern, handler)
	}
}

// protectedRoutes returns the routes that require authentication. Handlers
// that start operations against BMCs are given urlBuilder.
func protectedRoutes(urlBuilder endpoint.URLBuilder) Routes {
	return Routes{
		Route{
			"Index",
			"GET",
			"/",
			Index,
		},
		// Transitions
		Route{
			"GetTransitions",
			strings.ToUpper("get"),
			"/transitions",
			GetTransitions,
		},
		Route{
			"CreateTransition",
			strings.ToUpper("post"),
			"/transitions",
			CreateTransition(urlBuilder),
		},
		Route{
			"GetTransitionID",
			strings.ToUpper("get"),
			"/transitions/{transitionID}",
			GetTransitions,
		},
		Route{
			"AbortTransitionID",
			strings.ToUpper("delete"),
			"/transitions/{transitionID}",
			AbortTransitionID,
		},
		// Power Status
		Route{
			"GetPowerStatus",
			strings.ToUpper("get"),
			"/power-status",
			GetPowerStatus,
		},
		Route{
			"PostPowerStatus",
			strings.ToUpper("post"),
			"/power-status",
			PostPowerStatus,
		},
		// Power Cap
		Route{
			"SnapshotPowerCap",
			strings.ToUpper("post"),
			"/power-cap/snapshot",
			SnapshotPowerCap(urlBuilder),
		},
		Route{
			"PatchPowerCap",
			strings.ToUpper("patch"),
			"/power-cap",
			PatchPowerCap(urlBuilder),
		},
		Route{
			"GetPowerCap",
			strings.ToUpper("get"),
			"/power-cap",
			GetPowerCap,
		},
		Route{
			"GetPowerCapQuery",
			strings.ToUpper("get"),
			"/power-cap/{taskID}",
			GetPowerCapQuery,
		},
	}
}

var publicRoutes = Routes{
	Route{
		"GetLiveness",
		strings.ToUpper("get"),
		"/liveness",
		GetLiveness,
	},
	Route{
		"GetReadiness",
		strings.ToUpper("get"),
		"/readiness",
		GetReadiness,
	},
	Route{
		"GetHealth",
		strings.ToUpper("get"),
		"/health",
		GetHealth,
	},
}
