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
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	openchami_logger "github.com/openchami/chi-middleware/log"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/auth"
)

// Route describes a single HTTP endpoint.
type Route struct {
	Name        string
	Method      string
	Pattern     string
	HandlerFunc http.HandlerFunc
}

// Routes is a collection of Route definitions.
type Routes []Route

// RouteGroup is implemented by each per-resource HTTP handler.
type RouteGroup interface {
	Routes() Routes
}

func loggerMiddleware(inner http.Handler, name string, log logrus.Ext1FieldLogger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		inner.ServeHTTP(w, r)

		if name == "GetLiveness" ||
			name == "GetReadiness" ||
			name == "GetHealth" {
			log.Debugf(
				"%s %s %s %s",
				r.Method,
				r.RequestURI,
				name,
				time.Since(start),
			)
		} else {
			log.Printf(
				"%s %s %s %s",
				r.Method,
				r.RequestURI,
				name,
				time.Since(start),
			)
		}
	})
}

// NewRouter registers public and protected route groups with request logging.
func NewRouter(authentication auth.Auth, log logrus.Ext1FieldLogger, public []RouteGroup, protected []RouteGroup) (http.Handler, error) {
	if authentication == nil {
		return nil, errors.New("must supply valid auth provider")
	}
	if log == nil {
		return nil, errors.New("must supply valid logger")
	}
	router := chi.NewRouter()

	zlogger := zlog.Output(zerolog.ConsoleWriter{Out: os.Stderr})

	router.Use(middleware.RedirectSlashes)
	router.Use(middleware.RequestID)
	router.Use(openchami_logger.OpenCHAMILogger(zlogger))

	protectedRouter := router.With(authentication.Wrap)
	registerGroups(protectedRouter, protected, log)
	registerGroups(router, public, log)
	RegisterPProfHandlers(router)

	return router, nil
}

func registerGroups(target chi.Router, groups []RouteGroup, log logrus.Ext1FieldLogger) {
	for _, group := range groups {
		for _, route := range group.Routes() {
			handler := loggerMiddleware(route.HandlerFunc, route.Name, log)
			target.Method(route.Method, route.Pattern, handler)
			target.Method(route.Method, "/v1"+route.Pattern, handler)
		}
	}
}
