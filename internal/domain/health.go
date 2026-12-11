// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package domain

import (
	"errors"
	"reflect"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/credstore"
	"github.com/openchami/power-control/v2/internal/hsm"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

type HealthStatus struct {
	KvStore      string `json:"KvStore"`
	StateManager string `json:"StateManager"`
	Vault        string `json:"Vault"`
	TaskRunner   string `json:"TaskRunner"`
}

type HealthConfig struct {
	Storage      storage.StorageProvider
	HSM          hsm.HSMProvider
	Credentials  credstore.CredStoreProvider
	TaskRunner   taskrun.TrsAPI
	VaultEnabled bool
	Logger       logrus.Ext1FieldLogger
}

type HealthService struct {
	dsp          storage.StorageProvider
	hsm          hsm.HSMProvider
	cs           credstore.CredStoreProvider
	rfTloc       taskrun.TrsAPI
	vaultEnabled bool
	logger       logrus.Ext1FieldLogger
}

func NewHealthService(cfg HealthConfig) (*HealthService, error) {
	if cfg.Storage == nil {
		return nil, errors.New("must supply valid storage provider")
	}
	if cfg.HSM == nil {
		return nil, errors.New("must supply valid HSM handle")
	}
	if cfg.VaultEnabled && cfg.Credentials == nil {
		return nil, errors.New("must supply valid credential store handle when vault is enabled")
	}
	if cfg.TaskRunner == nil {
		return nil, errors.New("must supply valid task runner service handle")
	}
	if cfg.Logger == nil {
		return nil, errors.New("must supply valid logger")
	}
	return &HealthService{
		dsp:          cfg.Storage,
		hsm:          cfg.HSM,
		cs:           cfg.Credentials,
		rfTloc:       cfg.TaskRunner,
		vaultEnabled: cfg.VaultEnabled,
		logger:       cfg.Logger,
	}, nil
}

// IsReady checks whether all required backing dependencies are ready.
func (s *HealthService) IsReady() bool {
	fname := "GetReadiness"
	ready := true

	// Check KVStore and dist locks
	if s.dsp == nil || s.dsp.Ping() != nil {
		s.logger.Errorf("%s: Ping() failed to storage provider.", fname)
		ready = false
	}

	// Check HSM
	if s.hsm == nil || s.hsm.Ping() != nil {
		s.logger.Errorf("%s: Ping() failed to HSM.", fname)
		ready = false
	}

	// Check Vault
	if s.vaultEnabled {
		if s.cs == nil || !s.cs.IsReady() {
			s.logger.Errorf("%s: Cred store is not ready.", fname)
			ready = false
		}
	}

	// Check TRS
	if s.rfTloc == nil {
		s.logger.Infof("%s: TRS not alive, err: %v", fname, nil)
		ready = false
	} else {
		alive, terr := s.rfTloc.Alive()
		if !alive || (terr != nil) {
			s.logger.Infof("%s: TRS not alive, err: %v", fname, terr)
			ready = false
		}
	}

	return ready
}

// Health returns detailed status strings for each backing dependency.
func (s *HealthService) Health() HealthStatus {
	var rspData HealthStatus

	const (
		connected    = "connected"
		unconnected  = "not connected"
		responsive   = "responsive"
		unresponsive = "not responsive"
		localmode    = "local mode"
		remotemode   = "remote mode"
		sep          = ", "
	)

	// Check KVStore
	if s.dsp == nil {
		rspData.KvStore = unconnected
	} else {
		if err := s.dsp.Ping(); err == nil {
			rspData.KvStore = connected + sep + responsive
		} else {
			rspData.KvStore = connected + sep + unresponsive
		}
	}

	// Check HSM
	if s.hsm == nil {
		rspData.StateManager = unconnected
	} else {
		if err := s.hsm.Ping(); err == nil {
			rspData.StateManager = connected + sep + responsive
		} else {
			rspData.StateManager = connected + sep + unresponsive
		}
	}

	// Check Vault
	if s.vaultEnabled {
		if s.cs == nil {
			rspData.Vault = unconnected
		} else if s.cs.IsReady() {
			rspData.Vault = connected + sep + responsive
		} else {
			rspData.Vault = connected + sep + unresponsive
		}
	} else {
		rspData.Vault = "disabled"
	}

	// Check TRS
	if s.rfTloc == nil {
		rspData.TaskRunner = unconnected
	} else {
		alive, terr := s.rfTloc.Alive()
		if terr != nil {
			rspData.TaskRunner = unconnected + sep + unresponsive
		} else if !alive {
			rspData.TaskRunner = connected + sep + unresponsive
		} else {
			rspData.TaskRunner = connected + sep + responsive
		}

		ktype := reflect.TypeOf(s.rfTloc).String()
		if strings.Contains(strings.ToLower(ktype), "local") {
			rspData.TaskRunner += sep + localmode
		} else {
			rspData.TaskRunner += sep + remotemode
		}
	}

	return rspData
}
