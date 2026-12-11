// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func TestServeStopsOnContextCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	log := logrus.New()

	shutdownCtx := func() context.Context { return context.Background() }

	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, "127.0.0.1:0", http.NewServeMux(), shutdownCtx, log)
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("serve did not return after context cancellation")
	}
}

func TestServeReturnsErrorOnBindFailure(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()

	log := logrus.New()
	done := make(chan error, 1)
	go func() {
		done <- serve(context.Background(), ln.Addr().String(), http.NewServeMux(), func() context.Context { return context.Background() }, log)
	}()

	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("serve hung instead of returning bind error")
	}
}

func TestBuildStorageRejectsUnknownType(t *testing.T) {
	t.Parallel()
	_, err := buildStorage("UNKNOWN", &etcdConfig{}, nil, logrus.New())
	require.ErrorContains(t, err, "UNKNOWN")
}

func TestBuildCredStoreFakeVaultRequiresEnv(t *testing.T) {
	t.Setenv(fakeVaultUserEnv, "")
	t.Setenv(fakeVaultPasswordEnv, "")
	require.NoError(t, os.Unsetenv(fakeVaultUserEnv))
	require.NoError(t, os.Unsetenv(fakeVaultPasswordEnv))

	_, err := buildCredStore(context.Background(), &pcsConfig{fakeVaultEnabled: true}, logrus.New())
	require.ErrorContains(t, err, fakeVaultUserEnv)

	t.Setenv(fakeVaultUserEnv, "user")
	_, err = buildCredStore(context.Background(), &pcsConfig{fakeVaultEnabled: true}, logrus.New())
	require.ErrorContains(t, err, fakeVaultPasswordEnv)

	t.Setenv(fakeVaultPasswordEnv, "pass")
	cs, err := buildCredStore(context.Background(), &pcsConfig{fakeVaultEnabled: true}, logrus.New())
	require.NoError(t, err)
	u, p, err := cs.GetCredentials("x0c0s0b0")
	require.NoError(t, err)
	require.Equal(t, "user", u)
	require.Equal(t, "pass", p)
}

type fakeRunner struct {
	stopDelay time.Duration
	stopped   chan struct{}
}

func (f *fakeRunner) Start(context.Context) {}
func (f *fakeRunner) Stop() {
	if f.stopDelay > 0 {
		time.Sleep(f.stopDelay)
	}
	close(f.stopped)
}

func TestStopAllRunsInParallelAndRespectsTimeout(t *testing.T) {
	t.Parallel()
	log := logrus.New()

	r1 := &fakeRunner{stopDelay: 40 * time.Millisecond, stopped: make(chan struct{})}
	r2 := &fakeRunner{stopDelay: 40 * time.Millisecond, stopped: make(chan struct{})}
	ctx1, cancel1 := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel1()
	require.True(t, stopAll(ctx1, log, []runnable{r1, r2}))

	slow := &fakeRunner{stopDelay: 150 * time.Millisecond, stopped: make(chan struct{})}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel2()
	require.False(t, stopAll(ctx2, log, []runnable{slow}))
	<-slow.stopped
}
