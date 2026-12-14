/*
 * (C) Copyright [2021-2023] Hewlett Packard Enterprise Development LP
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
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	logrus "github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/model"
)

type IDList struct {
	IDs []uuid.UUID `json:"ids"`
}

type IDResp struct {
	ID uuid.UUID `json:"id"`
}

// writeJSON writes JSON to the open HTTP connection.
func writeJSON(w http.ResponseWriter, i interface{}, log logrus.Ext1FieldLogger) {
	obj, err := json.Marshal(i)
	if err != nil {
		log.Error(err)
	}
	_, err = w.Write(obj)
	if err != nil {
		log.Error(err)
	}
}

// writeHeaders writes JSON to the open HTTP connection along with headers.
func writeHeaders(w http.ResponseWriter, pb model.Passback, log logrus.Ext1FieldLogger) {
	if pb.IsError {
		w.Header().Add("Content-Type", "application/problem+json")
		w.WriteHeader(pb.StatusCode)
		writeJSON(w, pb.Error, log)
	} else if pb.Obj != nil {
		w.Header().Add("Content-Type", "application/json")
		w.WriteHeader(pb.StatusCode)
		switch val := pb.Obj.(type) {
		case []uuid.UUID:
			writeJSON(w, IDList{IDs: val}, log)
		case uuid.UUID:
			writeJSON(w, IDResp{ID: val}, log)
		default:
			writeJSON(w, pb.Obj, log)
		}
	} else {
		w.WriteHeader(pb.StatusCode)
	}
}

func writeHeadersWithLocation(w http.ResponseWriter, pb model.Passback, location string, log logrus.Ext1FieldLogger) {
	w.Header().Add("Location", location)
	writeHeaders(w, pb, log)
}

// getUUIDFromVars retrieves and parses a UUID URL parameter.
func getUUIDFromVars(key string, r *http.Request, log logrus.Ext1FieldLogger) (passback model.Passback) {
	value := chi.URLParam(r, key)
	log.WithFields(logrus.Fields{"key": value}).Debug("Attempting to parse UUID")

	UUID, err := uuid.Parse(value)
	if err != nil {
		passback = model.BuildErrorPassback(http.StatusBadRequest, err)
		log.WithFields(logrus.Fields{"ERROR": err}).Error("Could not parse UUID: " + key)
		return passback
	}
	passback = model.BuildSuccessPassback(http.StatusOK, UUID)
	return passback
}
