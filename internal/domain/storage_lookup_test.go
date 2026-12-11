package domain

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/openchami/power-control/v2/internal/hsm"
	"github.com/openchami/power-control/v2/internal/model"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

type lookupStorage struct {
	storage.StorageProvider
	err error
}

func (s lookupStorage) GetTransition(uuid.UUID) (*model.Transition, *model.Transition, error) {
	return nil, nil, s.err
}
func (s lookupStorage) GetPowerCapTask(uuid.UUID) (*model.PowerCapTask, error) {
	return nil, s.err
}
func (s lookupStorage) GetPowerStatus(string) (*model.PowerStatusComponent, error) {
	return nil, s.err
}

func TestMissingEntitiesAndStorageErrors(t *testing.T) {
	t.Parallel()
	log := logrus.New()
	for _, tc := range []struct {
		name   string
		err    error
		status int
	}{
		{"missing", nil, http.StatusNotFound},
		{"backend failure", errors.New("connection lost"), http.StatusInternalServerError},
		{"backend error containing old sentinel", errors.New("database does not exist"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := lookupStorage{err: tc.err}
			transitions := &TransitionService{dsp: store, logger: log}
			powerCap := &PowerCapService{dsp: store, logger: log}
			id := uuid.New()
			for name, call := range map[string]func(uuid.UUID) model.Passback{
				"get transition":   transitions.GetTransition,
				"abort transition": transitions.AbortTransitionID,
				"get power cap":    powerCap.GetPowerCapQuery,
			} {
				t.Run(name, func(t *testing.T) {
					response := call(id)
					require.True(t, response.IsError)
					require.Equal(t, tc.status, response.StatusCode)
				})
			}
			aborted, err := transitions.checkAbort(model.Transition{TransitionID: id})
			require.False(t, aborted)
			require.ErrorIs(t, err, tc.err)

			states, missing, err := transitions.getPowerStateHierarchy([]string{"x0c0s0b0n0"})
			require.ErrorIs(t, err, tc.err)
			require.Empty(t, states)
			if tc.err == nil {
				require.Equal(t, []string{"x0c0s0b0n0"}, missing)
			}

			// Missing records or failed reads must stop workers before generating tasks.
			require.NotPanics(t, func() { transitions.doTransition(context.Background(), id) })
			require.NotPanics(t, func() { powerCap.doPowerCapTask(id) })

			supplies := transitions.getPowerSupplies(&hsm.HsmData{PoweredBy: []string{"x0m0p0v1"}})
			require.Len(t, supplies, 1)
			require.Equal(t, model.PowerStateFilter_Undefined, supplies[0].State)

			if tc.err != nil {
				// A storage failure must not turn into a write of a supposedly new record.
				_, err := transitions.storeTransition(model.Transition{TransitionID: id})
				require.ErrorIs(t, err, tc.err)
			}
		})
	}
}

func TestStoreMissingTransition(t *testing.T) {
	log := logrus.New()
	sp := &storage.MEMStorage{}
	require.NoError(t, sp.Init(nil))
	t.Cleanup(func() { require.NoError(t, sp.Close()) })
	transitions := &TransitionService{dsp: sp, logger: log}
	tr := model.Transition{TransitionID: uuid.New(), Status: model.TransitionStatusNew}
	aborted, err := transitions.storeTransition(tr)
	require.NoError(t, err)
	require.False(t, aborted)
	got, _, err := sp.GetTransition(tr.TransitionID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, tr.TransitionID, got.TransitionID)
	require.Equal(t, tr.Status, got.Status)
}

func TestConstructorValidation(t *testing.T) {
	t.Parallel()
	store := lookupStorage{}
	hsmProv := &hsm.HSMv2{}
	tloc := &taskrun.TRSHTTPLocal{}
	req, err := http.NewRequest(http.MethodGet, "", nil)
	require.NoError(t, err)
	baseTask := taskrun.HttpTask{Request: req}
	log := logrus.New()

	_, err = NewTransitionService(TransitionConfig{})
	require.Error(t, err)
	_, err = NewTransitionService(TransitionConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log, VaultEnabled: true})
	require.Error(t, err)
	_, err = NewTransitionService(TransitionConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask})
	require.Error(t, err)
	ts, err := NewTransitionService(TransitionConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log})
	require.NoError(t, err)
	ts.Start(context.Background())
	ts.Stop()

	_, err = NewPowerCapService(PowerCapConfig{})
	require.Error(t, err)
	_, err = NewPowerCapService(PowerCapConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask})
	require.Error(t, err)
	pc, err := NewPowerCapService(PowerCapConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log})
	require.NoError(t, err)
	pc.Start(context.Background())
	pc.Stop()

	_, err = NewHealthService(HealthConfig{})
	require.Error(t, err)
	_, err = NewHealthService(HealthConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc})
	require.Error(t, err)
	hs, err := NewHealthService(HealthConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, Logger: log})
	require.NoError(t, err)
	require.NotNil(t, hs)

	_, err = NewPowerStatusMonitor(PowerStatusConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, Logger: log, SampleInterval: 100 * time.Millisecond})
	require.Error(t, err)
	_, err = NewPowerStatusMonitor(PowerStatusConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, SampleInterval: time.Second})
	require.Error(t, err)
	pm, err := NewPowerStatusMonitor(PowerStatusConfig{
		Storage:        store,
		HSM:            hsmProv,
		TaskRunner:     tloc,
		Logger:         log,
		SampleInterval: time.Second,
		Jaws:           JawsConfig{Enabled: true, MonitorInterval: 0},
	})
	require.NoError(t, err)
	require.Equal(t, 30, pm.jawsConfig.MonitorInterval)
	pm.Start(context.Background())
	pm.Stop()
	// Restart after Stop should succeed cleanly without leaking or duplicating loops.
	pm.Start(context.Background())
	pm.Stop()
}

type unavailablePowerStatusStore struct {
	storage.StorageProvider
}

func (unavailablePowerStatusStore) StoreTransitionTask(model.TransitionTask) error { return nil }
func (unavailablePowerStatusStore) GetPowerStatus(string) (*model.PowerStatusComponent, error) {
	return &model.PowerStatusComponent{ManagementState: model.ManagementStateFilter_unavailable.String()}, nil
}

type cancelOnStorePowerCap struct {
	storage.StorageProvider
	onStore   func()
	workerRan chan struct{}
}

func (c *cancelOnStorePowerCap) StorePowerCapTask(model.PowerCapTask) error {
	c.onStore()
	return nil
}

func (c *cancelOnStorePowerCap) GetPowerCapTask(uuid.UUID) (*model.PowerCapTask, error) {
	close(c.workerRan)
	return nil, nil
}

func TestShutdownBehavior(t *testing.T) {
	t.Parallel()
	store := unavailablePowerStatusStore{}
	hsmProv := &hsm.HSMv2{}
	tloc := &taskrun.TRSHTTPLocal{}
	req, err := http.NewRequest(http.MethodGet, "", nil)
	require.NoError(t, err)
	baseTask := taskrun.HttpTask{Request: req}
	log := logrus.New()

	ts, err := NewTransitionService(TransitionConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log})
	require.NoError(t, err)
	ts.Start(context.Background())
	ts.Stop()

	pb := ts.TriggerTransition(model.Transition{TransitionID: uuid.New()})
	require.True(t, pb.IsError)
	require.Equal(t, http.StatusServiceUnavailable, pb.StatusCode)

	pc, err := NewPowerCapService(PowerCapConfig{Storage: store, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log})
	require.NoError(t, err)
	pc.Start(context.Background())
	pc.Stop()

	pb = pc.SnapshotPowerCap(model.PowerCapSnapshotParameter{Xnames: []string{"x0c0s0b0n0"}})
	require.True(t, pb.IsError)
	require.Equal(t, http.StatusServiceUnavailable, pb.StatusCode)

	pb = pc.PatchPowerCap(model.PowerCapPatchParameter{})
	require.True(t, pb.IsError)
	require.Equal(t, http.StatusServiceUnavailable, pb.StatusCode)

	// A power-cap request admitted before cancellation must still execute its
	// worker even if the service context cancels while StorePowerCapTask runs.
	runCtx, runCancel := context.WithCancel(context.Background())
	cancelStore := &cancelOnStorePowerCap{
		onStore:   runCancel,
		workerRan: make(chan struct{}),
	}
	pcRace, err := NewPowerCapService(PowerCapConfig{Storage: cancelStore, HSM: hsmProv, TaskRunner: tloc, BaseTRSTask: baseTask, Logger: log})
	require.NoError(t, err)
	pcRace.Start(runCtx)
	pb = pcRace.SnapshotPowerCap(model.PowerCapSnapshotParameter{Xnames: []string{"x0c0s0b0n0"}})
	require.False(t, pb.IsError)
	require.Equal(t, http.StatusOK, pb.StatusCode)
	select {
	case <-cancelStore.workerRan:
	case <-time.After(2 * time.Second):
		t.Fatal("admitted power-cap worker was skipped during shutdown")
	}
	pcRace.Stop()

	// waitForBMC must exit promptly on context cancellation instead of sleeping 15s.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		done <- ts.waitForBMC(ctx, []*TransitionComponent{{Task: &model.TransitionTask{Xname: "x0c0s0b0"}}})
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case ready := <-done:
		require.False(t, ready)
	case <-time.After(2 * time.Second):
		t.Fatal("waitForBMC did not exit promptly after context cancellation")
	}
}
