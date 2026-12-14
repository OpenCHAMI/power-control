/*
 * MIT License
 *
 * (C) Copyright [2022-2024,2025] Hewlett Packard Enterprise Development LP
 *
 * Permission is hereby granted, free of charge, to any person obtaining a
 * copy of this software and associated documentation files (the "Software"),
 * to deal in the Software without restriction, including without limitation
 * the rights to use, copy, modify, merge, publish, distribute, sublicense,
 * and/or sell copies of the Software, and to permit persons to whom the
 * Software is furnished to do so, subject to the following conditions:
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
 *
 */

package domain

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	base "github.com/Cray-HPE/hms-base/v2"
	"github.com/Cray-HPE/hms-xname/xnametypes"
	"github.com/hashicorp/go-retryablehttp"
	rf "github.com/openchami/smd/v2/pkg/redfish"
	"github.com/sirupsen/logrus"

	"github.com/openchami/power-control/v2/internal/credstore"
	"github.com/openchami/power-control/v2/internal/endpoint"
	pcshsm "github.com/openchami/power-control/v2/internal/hsm"
	pcsmodel "github.com/openchami/power-control/v2/internal/model"
	"github.com/openchami/power-control/v2/internal/storage"
	"github.com/openchami/power-control/v2/internal/taskrun"
)

// Power monitoring framework.  The general flow of this framework:
//
// o Read all components and supporting info from HSM (includes various RF
//   URLs), and store them in an internal memory-cached map.
// o Periodically use this map to figure out which BMCs to query for HW state.
// o Query BMCs for HW state, and store the results both in the in-memory
//   cached component map and also in ETCD storage.
// o If user asks for power status on a set of components, it is fetched from
//   the ETCD-stored data.  This makes it possible for any instance of a
//   multi-instance PCS service to be able to serve data retrieved by any other
//   instance.

// This is what gets stored in the in-memory component map.
type componentPowerInfo struct {
	PSComp      pcsmodel.PowerStatusComponent
	HSMData     pcshsm.HsmData
	BmcUsername string
	BmcPassword string
	smdPending  bool
	smdRevision uint64
}

// Used for local TRS response handling
type rspStuff struct {
	task *taskrun.HttpTask
	body []byte
}

const (
	PSTATE_KEYRANGE_START = "x0"
	PSTATE_KEYRANGE_END   = "xz"
)

// JawsConfig holds configuration for JAWS PDU monitoring.
type JawsConfig struct {
	Enabled            bool
	MonitorInterval    int
	InsecureSkipVerify bool
	CAURI              string
}

// PowerStatusConfig holds dependencies and tuning parameters for PowerStatusMonitor.
type PowerStatusConfig struct {
	Storage             storage.StorageProvider
	HSM                 pcshsm.HSMProvider
	Credentials         credstore.CredStoreProvider
	TaskRunner          taskrun.TrsAPI
	VaultEnabled        bool
	PodName             string
	Logger              logrus.Ext1FieldLogger
	SampleInterval      time.Duration
	StatusTimeout       int
	HTTPRetries         int
	MaxIdleConns        int
	MaxIdleConnsPerHost int
	MasterInterval      int
	Jaws                JawsConfig
	URLBuilder          endpoint.URLBuilder
}

// PowerStatusMonitor owns hardware power status polling, the in-memory
// component power state cache, master election state, and JAWS PDU polling.
type PowerStatusMonitor struct {
	hsmHandle           pcshsm.HSMProvider
	kvStore             storage.StorageProvider
	ccStore             credstore.CredStoreProvider
	tloc                taskrun.TrsAPI
	vaultEnabled        bool
	podName             string
	logger              logrus.Ext1FieldLogger
	sampleIntervalNanos atomic.Int64
	statusTimeout       int
	httpRetries         int
	maxIdleConns        int
	maxIdleConnsPerHost int
	masterInterval      int
	jawsConfig          JawsConfig
	urlBuilder          endpoint.URLBuilder

	// Guards hwStateMap and the PSComp fields of its entries. The map is
	// accessed by monitorHW() and JAWS PDU polling via updateHWState().
	hwStateMap          map[string]*componentPowerInfo
	hwStateMapLock      sync.RWMutex
	isPowerStatusMaster atomic.Bool // written by monitorHW() and keep-alive goroutine, read by runJawsMonitor()

	mu      sync.Mutex
	cancel  context.CancelFunc
	stopped bool
	wg      sync.WaitGroup

	jawsTLSOnce    sync.Once
	jawsTLSConfig  *tls.Config
	jawsClientOnce sync.Once
	jawsClient     *retryablehttp.Client
}

/////////////////////////////////////////////////////////////////////////////
//                P U B L I C   M E T H O D S
/////////////////////////////////////////////////////////////////////////////

// NewPowerStatusMonitor validates configuration and creates a PowerStatusMonitor.
// Call Start(ctx) to launch the background polling goroutines.
func NewPowerStatusMonitor(cfg PowerStatusConfig) (*PowerStatusMonitor, error) {
	if cfg.HSM == nil {
		return nil, fmt.Errorf("must supply valid HSM handle")
	}
	if cfg.Storage == nil {
		return nil, fmt.Errorf("must supply valid storage provider")
	}
	if cfg.Credentials == nil && cfg.VaultEnabled {
		return nil, fmt.Errorf("must supply valid credential store handle when vault is enabled")
	}
	if cfg.TaskRunner == nil {
		return nil, fmt.Errorf("must supply valid task runner service handle")
	}
	if cfg.SampleInterval < time.Second {
		return nil, fmt.Errorf("power monitor sample interval must be >= 1 second")
	}
	if cfg.Logger == nil {
		return nil, fmt.Errorf("must supply valid logger")
	}

	log := cfg.Logger
	statusTimeout := cfg.StatusTimeout
	if statusTimeout <= 0 {
		statusTimeout = 30
	}
	httpRetries := cfg.HTTPRetries
	if httpRetries < 0 {
		httpRetries = 3
	}
	maxIdleConns := cfg.MaxIdleConns
	if maxIdleConns <= 0 {
		maxIdleConns = 4000
	}
	maxIdleConnsPerHost := cfg.MaxIdleConnsPerHost
	if maxIdleConnsPerHost <= 0 {
		maxIdleConnsPerHost = 4
	}
	masterInterval := cfg.MasterInterval
	if masterInterval <= 0 {
		masterInterval = 15
	}
	jawsCfg := cfg.Jaws
	if jawsCfg.Enabled && jawsCfg.MonitorInterval <= 0 {
		log.Errorf("Invalid value of JAWS_MONITOR_INTERVAL, defaulting to 30")
		jawsCfg.MonitorInterval = 30
	}

	m := &PowerStatusMonitor{
		hsmHandle:           cfg.HSM,
		kvStore:             cfg.Storage,
		ccStore:             cfg.Credentials,
		tloc:                cfg.TaskRunner,
		vaultEnabled:        cfg.VaultEnabled,
		podName:             cfg.PodName,
		logger:              log,
		statusTimeout:       statusTimeout,
		httpRetries:         httpRetries,
		maxIdleConns:        maxIdleConns,
		maxIdleConnsPerHost: maxIdleConnsPerHost,
		masterInterval:      masterInterval,
		jawsConfig:          jawsCfg,
		urlBuilder:          cfg.URLBuilder,
		hwStateMap:          make(map[string]*componentPowerInfo),
	}
	m.sampleIntervalNanos.Store(int64(cfg.SampleInterval))
	return m, nil
}

func (m *PowerStatusMonitor) sampleInterval() time.Duration {
	return time.Duration(m.sampleIntervalNanos.Load())
}

// Start launches the hardware power status polling loop (and the JAWS PDU
// polling loop when enabled) until Stop is called or ctx is cancelled.
// Calling Start while already running is a no-op.
func (m *PowerStatusMonitor) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.stopped = false
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		m.monitorHW(runCtx)
	}()
	if m.jawsConfig.Enabled {
		m.logger.Infof("Monitoring JAWS devices.")
		m.logger.Infof("Using JAWS_MONITOR_INTERVAL: %v", m.jawsConfig.MonitorInterval)
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.runJawsMonitor(runCtx)
		}()
	} else {
		m.logger.Infof("JAWS Monitoring set to False")
	}
}

// Stop cancels all background polling goroutines and waits for them to exit.
func (m *PowerStatusMonitor) Stop() {
	m.mu.Lock()
	m.stopped = true
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
		m.wg.Wait()
	}
}

// ChangeInterval changes the power status monitoring interval on the fly.
func (m *PowerStatusMonitor) ChangeInterval(newInterval time.Duration) error {
	if newInterval < time.Second {
		return fmt.Errorf("power monitor sample interval must be >= 1 second")
	}
	m.sampleIntervalNanos.Store(int64(newInterval))
	return nil
}

// Get power status for given components.  Filter by power state and
// management state.  Any undefined filter results in all states for
// the state category.
//
// xnames:          Array of component names for which to get power data
// pwrStateFilter:  Power state filter.
// mgmtStateFilter: Management state filter.
// Return:          Passback object populated with model.PowerStatus object.
func (m *PowerStatusMonitor) GetPowerStatus(xnames []string,
	pwrStateFilter pcsmodel.PowerStateFilter,
	mgmtStateFilter pcsmodel.ManagementStateFilter) (pb pcsmodel.Passback) {
	//Grab all KVs from ETCD, cycle through them to make a map, then
	//match the xnames in the passed-in array.  Grab pertinent data and create
	//a pcsmodel.PowerStatus object 'pstatus', and return it.

	// TODO: We should consider the performance and scaling impact of
	// retrieving status for every single component in the system if the
	// caller only wants the status of a few components.
	statusObj, err := m.kvStore.GetAllPowerStatus()
	if err != nil {
		//TODO: we don't have an HTTP status code from a failed
		//GetAllPowerStatus() call; might need to pass that back in a
		//future mod.
		return pcsmodel.BuildErrorPassback(http.StatusInternalServerError, err)
	}

	//Make a map of all returned components for xnames array matching.

	compMap := make(map[string]*pcsmodel.PowerStatusComponent)

	allComps := false
	if len(xnames) == 0 {
		allComps = true
	}

	for ix, comp := range statusObj.Status {
		compMap[comp.XName] = &statusObj.Status[ix]
		if allComps {
			xnames = append(xnames, comp.XName)
		}
	}

	//Build a return object, filtering by xname.

	var rcomps pcsmodel.PowerStatus
	var robj pcsmodel.Passback
	rcomps.Status = make([]pcsmodel.PowerStatusComponent, 0, len(xnames))

	psUndef := pwrStateFilter == pcsmodel.PowerStateFilter_Nil
	msUndef := mgmtStateFilter == pcsmodel.ManagementStateFilter_Nil ||
		mgmtStateFilter == pcsmodel.ManagementStateFilter_undefined

	for _, name := range xnames {
		stateMatch := true
		mp, mapok := compMap[name]
		if !mapok {
			//Get the type.  If it has no support for power status, make the
			//error message reflect that.  Otherwise give a generic error.
			pcomp := pcsmodel.PowerStatusComponent{XName: name}
			htype := xnametypes.GetHMSType(name)
			switch htype {
			case xnametypes.Chassis:
				fallthrough
			case xnametypes.ChassisBMC:
				fallthrough
			case xnametypes.NodeBMC:
				fallthrough
			case xnametypes.RouterBMC:
				fallthrough
			case xnametypes.Node:
				fallthrough
			case xnametypes.ComputeModule:
				fallthrough
			case xnametypes.RouterModule:
				fallthrough
			case xnametypes.MgmtSwitch:
				fallthrough
			case xnametypes.MgmtHLSwitch:
				fallthrough
			case xnametypes.CDUMgmtSwitch:
				fallthrough
			case xnametypes.CabinetPDUPowerConnector:
				pcomp.Error = "Component not found in component map."

			case xnametypes.HMSTypeInvalid:
				pcomp.Error = "Invalid component name."

			default:
				pcomp.Error = "Component can not have power state and managment state data"
			}
			rcomps.Status = append(rcomps.Status, pcomp)
			continue
		}
		//Filter by pwrstate and mgmtstate
		if !psUndef {
			if strings.ToLower(pwrStateFilter.String()) != strings.ToLower(mp.PowerState) {
				stateMatch = false
			}
		}
		if !msUndef {
			if strings.ToLower(mgmtStateFilter.String()) != strings.ToLower(mp.ManagementState) {
				stateMatch = false
			}
		}

		if stateMatch {
			cmp := pcsmodel.PowerStatusComponent{
				SupportedPowerTransitions: make([]string, len(mp.SupportedPowerTransitions)),
				XName:                     name,
				PowerState:                mp.PowerState,
				ManagementState:           mp.ManagementState,
				LastUpdated:               mp.LastUpdated,
			}
			copy(cmp.SupportedPowerTransitions, mp.SupportedPowerTransitions)
			rcomps.Status = append(rcomps.Status, cmp)
		}
	}

	robj = pcsmodel.BuildSuccessPassback(200, rcomps)
	return robj
}

/////////////////////////////////////////////////////////////////////////////
//                I N T E R N A L   F U N C T I O N S
/////////////////////////////////////////////////////////////////////////////

// Update the cached HW state map using HSM.  This will add new components
// to the map but not the actual HW states.
func (m *PowerStatusMonitor) updateComponentMap() error {
	fname := "updateComponentMap()"

	//Get all components in HSM

	compMap, err := m.hsmHandle.FillHSMData([]string{"all"})
	if err != nil {
		return fmt.Errorf("Error fetching HSM data: %v", err)
	}

	if len(compMap) == 0 {
		return fmt.Errorf("HSM returned empty list of components!")
	}

	//TODO: Not sure if this is kosher... we'll remove any entry from
	//our in-memory component map if it is not returned by HSM.  That way
	//the in-memory map is "in sync" with HSM.   If for whatever reason
	//components are removed from HSM, we'll remove them from our internal
	//map too, so we don't keep trying to contact BMCs that may not exist.

	m.hwStateMapLock.Lock()
	defer m.hwStateMapLock.Unlock()

	for k := range m.hwStateMap {
		_, ok := compMap[k]
		if !ok {
			m.logger.Infof("Removing '%s' from local map (no longer in HSM component list).", k)
			delete(m.hwStateMap, k)
			m.kvStore.DeletePowerStatus(k)
		}
	}

	//Filter on all pertinent component types and add to the component map.

	for _, v := range compMap {
		if v.BaseData.State == string(base.StateEmpty) {
			continue
		}

		switch xnametypes.HMSType(v.BaseData.Type) {
		case xnametypes.Chassis:
			fallthrough
		case xnametypes.ChassisBMC:
			fallthrough
		case xnametypes.ComputeModule:
			fallthrough
		case xnametypes.RouterModule:
			fallthrough
		case xnametypes.NodeBMC:
			fallthrough
		case xnametypes.RouterBMC:
			fallthrough
		case xnametypes.Node:
			fallthrough
		case xnametypes.MgmtSwitch:
			fallthrough
		case xnametypes.MgmtHLSwitch:
			fallthrough
		case xnametypes.CDUMgmtSwitch:
			fallthrough
		case xnametypes.CabinetPDUPowerConnector:
			existing, ok := m.hwStateMap[v.BaseData.ID]
			if ok {
				// Refresh HSM metadata in place so late discovery updates
				// populate entries created before ComponentEndpoints existed
				existing.HSMData.RfFQDN = v.RfFQDN
				existing.HSMData.PowerStatusURI = v.PowerStatusURI
				existing.HSMData.PowerActionURI = v.PowerActionURI
				existing.HSMData.PowerCapURI = v.PowerCapURI
				existing.PSComp.SupportedPowerTransitions = toPCSPowerActions(v.AllowableActions)
			} else {
				// New component.
				newComp := componentPowerInfo{}
				newComp.PSComp.XName = v.BaseData.ID
				newComp.PSComp.PowerState = pcsmodel.PowerStateFilter_Undefined.String()
				newComp.PSComp.ManagementState = pcsmodel.ManagementStateFilter_unavailable.String()
				newComp.PSComp.SupportedPowerTransitions = toPCSPowerActions(v.AllowableActions)
				newComp.HSMData.RfFQDN = v.RfFQDN
				newComp.HSMData.PowerStatusURI = v.PowerStatusURI
				newComp.HSMData.PowerActionURI = v.PowerActionURI
				newComp.HSMData.PowerCapURI = v.PowerCapURI
				newComp.PSComp.LastUpdated = time.Now()
				m.hwStateMap[v.BaseData.ID] = &newComp
			}
		default:
			m.logger.Tracef("%s: Component type not handled: %s", fname, string(v.BaseData.Type))
		}
	}

	return nil
}

// Check the comp map and populate the creds of any entries that have no
// cred info.  If a previous RF access failed due to bad creds, those creds
// will be deleted from the HW map entry, causing them to get re-populated
// here.
func (m *PowerStatusMonitor) updateVaultCreds() error {
	tmpMap := make(map[string]*componentPowerInfo)

	m.hwStateMapLock.RLock()
	for k, v := range m.hwStateMap {
		if v.BmcUsername == "" || v.BmcPassword != "" {
			tmpMap[k] = v
		}
	}
	m.hwStateMapLock.RUnlock()

	err := m.getVaultCredsAll(tmpMap)
	return err
}

func (m *PowerStatusMonitor) getVaultCredsAll(compMap map[string]*componentPowerInfo) error {
	var un, pw string
	var err error
	fname := "getVaultCredsAll()"

	if !m.vaultEnabled || m.ccStore == nil {
		m.logger.Warnf("%s: Vault is disabled.", fname)
		return nil
	}

	//The credstore layer caches creds, so this should be fast.

	for k, v := range compMap {
		un, pw, err = m.ccStore.GetControllerCredentials(k)
		if err != nil {
			return fmt.Errorf("ERROR: Can't get BMC creds for '%s': %v", k, err)
		}
		if un == "" || pw == "" {
			m.logger.Warnf("%s: Missing/empty creds for '%s'", fname, k)
		}
		v.BmcUsername = un
		v.BmcPassword = pw
	}

	return nil
}

// Return the HTTP status code from a completed TRS task.  This is a little
// funky... if a valid transaction yields no response, there will be no
// Response structure.  This would basically be a 204.  But if there is an
// error, you also get no Response struct, and thus no return code.  The
// "Err" field should have something in it, but the messages don't give good
// details.
//
// So for now, if there is no Response data and Err is nil, we will consider
// that a 204.  If there is no Response and Err is populated, it will be a 500.
func (m *PowerStatusMonitor) getStatusCode(tp *taskrun.HttpTask) int {
	var ecode int
	if tp.Request.Response != nil {
		ecode = int(tp.Request.Response.StatusCode)
	} else {
		if tp.Err != nil {
			m.logger.Tracef("getStatusCode, no response, err: '%v'", tp.Err)
			ecode = int(http.StatusInternalServerError)
		} else {
			ecode = int(http.StatusNoContent)
		}
	}
	return ecode
}

// Fetch actual hardware status from hardware.
func (m *PowerStatusMonitor) getHWStatesFromHW() error {
	var rspErr error
	var powerState pcsmodel.PowerStateFilter

	fname := "getHWStatesFromHW"
	hashXName := http.CanonicalHeaderKey("XName")
	hashCType := http.CanonicalHeaderKey("CType")
	hashFQDN := http.CanonicalHeaderKey("FQDN")

	// IdleConnTimeout is the time after which idle connections are closed.
	// For these big status operations in PCS, we want connections in the
	// connection pool to stay open between polling intervals so they
	// can be reused for the next poll.  Thus, we set it to the worst case
	// time it takes for one poll (statusTimeout) plus the time until
	// the next poll (sampleInterval).  We then add an additional 50% to
	// that sum for a buffer (ie. multiply by 150%).

	idleConnTimeout := (m.statusTimeout + int(m.sampleInterval()/time.Second)) * 15 / 10

	sourceTL := taskrun.HttpTask{
		Timeout: time.Duration(m.statusTimeout) * time.Second,
		CPolicy: taskrun.ClientPolicy{
			Retry: taskrun.RetryPolicy{
				Retries: m.httpRetries,
			},
			Tx: taskrun.HttpTxPolicy{
				Enabled:             true,
				MaxIdleConns:        m.maxIdleConns,
				MaxIdleConnsPerHost: m.maxIdleConnsPerHost,
				IdleConnTimeout:     time.Duration(idleConnTimeout) * time.Second,
			},
		},
	}

	//Get vault creds where needed

	cerr := m.updateVaultCreds()
	if cerr != nil {
		return cerr
	}

	//TODO: maybe ask HBTD for current HB status of node elements, and if
	//they're heartbeating, set the status to ON and don't ask the HW.  This
	//can have a pretty large window of error however.

	//Use TRS to get all HW states.  Create a map so the TRS task completion
	//notifications can map back to an XName.

	m.hwStateMapLock.RLock()
	taskList := m.tloc.CreateTaskList(&sourceTL, len(m.hwStateMap))
	activeTasks := 0
	taskIX := 0

	for k, v := range m.hwStateMap { //key is component XName, val is HSM RF EP info
		ctype := xnametypes.GetHMSType(k)
		switch ctype {
		case xnametypes.NodeBMC:
			fallthrough
		case xnametypes.RouterBMC:
			fallthrough
		case xnametypes.ChassisBMC:
			fallthrough
		case xnametypes.Node:
			fallthrough
		case xnametypes.Chassis:
			fallthrough
		case xnametypes.ComputeModule:
			fallthrough
		case xnametypes.RouterModule:
			fallthrough
		case xnametypes.MgmtSwitch:
			fallthrough
		case xnametypes.MgmtHLSwitch:
			fallthrough
		case xnametypes.CDUMgmtSwitch:
			fallthrough
		case xnametypes.CabinetPDUPowerConnector:
			if v.HSMData.RfFQDN == "" || v.HSMData.PowerStatusURI == "" {
				m.logger.Warnf("%s: Missing FQDN or power status URI for %s", fname, k)
				taskList[taskIX].Ignore = true
				taskIX++
				// PDU JAWS Device, handled in its own monitoring loop
				// (only skipped when that loop is actually enabled)
			} else if isJawsURI(v.HSMData.PowerStatusURI) && m.JawsMonitorEnabled() {
				taskList[taskIX].Ignore = true
				taskIX++
			} else if statusURL, err := m.urlBuilder.BuildString(v.HSMData.RfFQDN, v.HSMData.PowerStatusURI); err != nil {
				m.logger.Warnf("%s: Unable to build power status URL for %s: %v", fname, k, err)
				taskList[taskIX].Ignore = true
				taskIX++
			} else {
				taskList[taskIX].Request, _ = http.NewRequest(http.MethodGet, statusURL, nil)
				taskList[taskIX].Request.SetBasicAuth(v.BmcUsername, v.BmcPassword)
				taskList[taskIX].Request.Header.Set("Accept", "*/*")

				// Set keep-alive in case target BMCs are HTTP/1.0 or
				// HTTP/1.1 configured non-default.
				taskList[taskIX].Request.Header.Set("Connection", "keep-alive")

				//Hack alert: set the xname and comp type in the req header
				//so we can use it when processing the responses.
				taskList[taskIX].Request.Header.Add(hashXName, k)
				taskList[taskIX].Request.Header.Add(hashCType, string(ctype))
				taskList[taskIX].Request.Header.Add(hashFQDN, v.HSMData.RfFQDN)
				taskIX++
				activeTasks++
			}

		default:
			m.logger.Errorf("%s: Component type not handled: %s", fname, string(ctype))
			taskList[taskIX].Ignore = true
			taskIX++
		}
	}
	m.hwStateMapLock.RUnlock()

	if activeTasks == 0 {
		m.logger.Warnf("%s: No TRS tasks to launch", fname)
		m.tloc.Close(taskList)
		return nil
	}

	//Launch

	m.logger.Infof("%s: Initiating %d/%d status requests to BMCs "+
		"(timeout %v) (%s)",
		fname, activeTasks, taskIX, m.statusTimeout, m.podName)

	rchan, err := m.tloc.Launch(taskList)
	if err != nil {
		return fmt.Errorf("%s: TRS Launch() error: %v.", fname, err)
	}

	//Pick off responses.

	rspMap := make(map[string]*rspStuff)
	nDone := 0

	for {
		task := <-rchan
		xnameArr := task.Request.Header[hashXName]
		fqdnArr := task.Request.Header[hashFQDN]
		xname := ""
		fqdn := ""
		if len(xnameArr) > 0 && len(fqdnArr) > 0 {
			xname = xnameArr[0]
			fqdn = fqdnArr[0]
		}
		if xname == "" {
			m.logger.Errorf("%s: INTERNAL ERROR: xname not found in task headers! Can't process response.",
				fname)

			// Still need to drain and close the response body
			base.DrainAndCloseResponseBody(task.Request.Response)
		} else {
			rmp := rspStuff{task: task}

			m.logger.Tracef("%s: Task %d complete, xname: %s, FQDN: %s, "+
				"URL: '%s', status code: %d (rchan status: %d/%d)",
				fname, nDone+1, xname, fqdn,
				task.Request.URL.Path, m.getStatusCode(task),
				len(rchan), cap(rchan))

			if task.Request.Response != nil {
				m.logger.Tracef("%s: Response received from %s,%s,%s, status: %d",
					fname, xname, fqdn, task.Request.URL.Path,
					task.Request.Response.StatusCode)

				//TODO: an optimization would be to unmarshall stuff here.
				//But, that makes the code quite a bit messier and scattered.
				rmp.body, rspErr = io.ReadAll(task.Request.Response.Body)

				// Close the response body now that we've copied it
				base.DrainAndCloseResponseBody(task.Request.Response)

				// If there was an error reading the response body, log it and
				// free up the entire response structure.  This prevents it
				// from attempting to be unmarshalled later
				if rspErr != nil {
					m.logger.Errorf("%s: ERROR reading response body for '%s' '%s' '%s': %v",
						fname, xname, fqdn, task.Request.URL.Path, rspErr)
					rmp.body = nil
					task.Request.Response = nil
				}
			} else {
				rspErr = nil
				if task.Err != nil {
					rspErr = task.Err
				}
				m.logger.Errorf("%s: ERROR no response body for '%s' '%s' "+
					"'%s', err: %v (rchan status: %d/%d)",
					fname, xname, fqdn, task.Request.URL.Path,
					rspErr, len(rchan), cap(rchan))
			}
			rspMap[xname] = &rmp
		}

		nDone++
		if nDone >= activeTasks {
			break
		}
	}
	m.tloc.Close(taskList)
	close(rchan)

	m.logger.Infof("%s: Processing BMC status responses (%s)", fname, m.podName)

	//For each response, get the XName via Request.Header["XName"].
	//Get it's type via Request.Header["CType"].

	for xname, v := range rspMap {
		if v.task.Ignore {
			continue
		}

		//Grab the XName and component type from the header (put into
		//place in the requests above).
		needState := false
		ctypeArr := v.task.Request.Header[hashCType]
		fqdnArr := v.task.Request.Header[hashFQDN]
		if len(ctypeArr) == 0 || len(fqdnArr) == 0 {
			// TODO: Probably not good to leave all the other responses
			// unprocessed
			return fmt.Errorf("Internal error: response headers for xname/ctype/fqdn are empty: '%v', '%v'",
				ctypeArr, fqdnArr)
		}
		ctype := ctypeArr[0]
		fqdn := fqdnArr[0]

		if v.task.Request.Response == nil {
			//TODO: should this "ride through" transient failures?
			m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
				pcsmodel.ManagementStateFilter_unavailable,
				"No response from target")
			continue
		}

		scode := m.getStatusCode(v.task)

		switch scode {
		case http.StatusBadRequest:
			fallthrough
		case http.StatusNotFound:
			fallthrough
		case http.StatusMethodNotAllowed:
			fallthrough
		case http.StatusForbidden:
			fallthrough
		case http.StatusNotImplemented:
			fallthrough
		case http.StatusInternalServerError:
			fallthrough
		case http.StatusBadGateway:
			fallthrough
		case http.StatusServiceUnavailable:
			m.logger.Errorf("%s: Bad response from '%s', power state undefined: %d/%s",
				fname, xname, scode, http.StatusText(scode))
			m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
				pcsmodel.ManagementStateFilter_unavailable,
				v.task.Request.Response.Status)

		case http.StatusUnauthorized:
			m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
				pcsmodel.ManagementStateFilter_unavailable,
				v.task.Request.Response.Status)
			//Insure the next sweep gets new creds from Vault.
			m.hwStateMapLock.Lock()
			if comp, ok := m.hwStateMap[xname]; ok {
				comp.BmcUsername = ""
				comp.BmcPassword = ""
			}
			m.hwStateMapLock.Unlock()

		default:
			if scode >= 206 {
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_unavailable,
					v.task.Request.Response.Status)
			} else {
				needState = true
			}
		}

		m.logger.Tracef("%s: %s needState: %t", fname, xname, needState)
		if !needState {
			continue
		}

		//At this point we have to actually decode the returned state info.

		rqURL := v.task.Request.URL.Path

		if string(v.body) == "" {
			m.logger.Errorf("%s: ERROR no response body for '%s' '%s' '%s'", fname, xname, fqdn, rqURL)
			//Power state unknown, but got a response, so mgmt state OK
			m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
				pcsmodel.ManagementStateFilter_available,
				"Unable to read response body")
			continue
		}

		switch xnametypes.HMSType(ctype) {
		case xnametypes.NodeBMC:
			fallthrough
		case xnametypes.RouterBMC:
			fallthrough
		case xnametypes.ChassisBMC:
			//Any valid response means ON
			m.updateHWState(xname, pcsmodel.PowerStateFilter_On, pcsmodel.ManagementStateFilter_available, "")

		case xnametypes.Node:
			//Nodes: look for "PowerState" in response payload.
			var info rf.ComputerSystem
			err = json.Unmarshal(v.body, &info)
			if err != nil {
				m.logger.Errorf("%s: ERROR unmarshalling power payload for '%s': %v", fname, rqURL, err)
				//Power state unknown, but got a response, so mgmt state OK
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_available,
					"Unable to unmarshal power payload")
				break
			}
			powerState, err = pcsmodel.ToPowerStateFilter(info.PowerState)
			if err != nil {
				m.logger.Errorf("%s: Invalid power state from HW: '%s', setting to undefined.", fname, info.PowerState)
				powerState = pcsmodel.PowerStateFilter_Undefined
			}
			m.updateHWState(xname, powerState, pcsmodel.ManagementStateFilter_available, "")

		case xnametypes.Chassis:
			fallthrough
		case xnametypes.ComputeModule:
			fallthrough
		case xnametypes.RouterModule:
			var info rf.Chassis
			err = json.Unmarshal(v.body, &info)
			if err != nil {
				m.logger.Errorf("%s: ERROR unmarshalling power payload for '%s': %v", fname, rqURL, err)
				//Power state unknown, but got a response, so mgmt state OK
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_available,
					"Unable to unmarshal power payload")
				break
			}
			powerState, _ = pcsmodel.ToPowerStateFilter(info.PowerState)
			m.updateHWState(xname, powerState, pcsmodel.ManagementStateFilter_available, "")

		case xnametypes.MgmtSwitch:
			fallthrough
		case xnametypes.MgmtHLSwitch:
			fallthrough
		case xnametypes.CDUMgmtSwitch:
			var info rf.Chassis
			err = json.Unmarshal(v.body, &info)
			if err != nil {
				m.logger.Errorf("%s: ERROR unmarshalling power payload for '%s': %v", fname, rqURL, err)
				//Power state unknown, but got a response, so mgmt state OK
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_available,
					"Unable to unmarshal power payload")
				break
			}
			if strings.ToLower(string(info.Status.State)) == "unavailableoffline" {
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_unavailable,
					"Management switch is unreachable")
			} else {
				powerState, _ = pcsmodel.ToPowerStateFilter(info.PowerState)
				m.updateHWState(xname, powerState, pcsmodel.ManagementStateFilter_available, "")
			}

		case xnametypes.CabinetPDUPowerConnector:
			var info rf.Outlet
			err = json.Unmarshal(v.body, &info)
			if err != nil {
				m.logger.Errorf("%s: ERROR unmarshalling power payload for '%s': %v", fname, rqURL, err)
				//Power state unknown, but got a response, so mgmt state OK
				m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
					pcsmodel.ManagementStateFilter_available,
					"Unable to unmarshal power payload")
				break
			}
			powerState, _ = pcsmodel.ToPowerStateFilter(info.PowerState)
			m.updateHWState(xname, powerState, pcsmodel.ManagementStateFilter_available, "")
		default:
			m.logger.Errorf("%s: Error: %s: unknown component type.", fname, ctype)
			m.updateHWState(xname, pcsmodel.PowerStateFilter_Undefined,
				pcsmodel.ManagementStateFilter_available,
				"Unknown component type")
		}
	}

	m.logger.Infof("%s: Done processing BMC responses (%s)", fname, m.podName)

	return nil
}

// Goroutine for monitoring HW and updating the HW state database.  For now,
// we'll do all of the checking in a single instance rather than sharding.
// Since we are using TRS that should be OK -- small systems thread off the
// work, large systems will use remote/worker mode which will shard things for
// us.
func (m *PowerStatusMonitor) monitorHW(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}

		timer := time.NewTimer(m.sampleInterval())
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		if ctx.Err() != nil {
			return
		}

		if !m.isPowerStatusMaster.Load() {
			m.isPowerStatusMaster.Store(m.getPowerStatusMaster(ctx))
		}

		if !m.isPowerStatusMaster.Load() {
			continue
		}

		//Get map of all components in HSM and their BMCs.  This maybe only
		//needs to be done once in a while.

		err := m.updateComponentMap()
		if err != nil {
			m.logger.Errorf("Error getting component list from HSM: %v", err)
		} else {
			//Update the current power states of all components in the component
			//map by reading the actual hardware.
			if err = m.getHWStatesFromHW(); err != nil {
				m.logger.Errorf("ERROR getting HW states: %v", err)
			}
		}

		if err = m.flushPendingSmdPowerStates(); err != nil {
			m.logger.Errorf("ERROR updating SMD power states: %v", err)
		}
	}
}

// Update the HW state of all components, in our backing store.

func (m *PowerStatusMonitor) updateHWState(xname string, hwState pcsmodel.PowerStateFilter,
	mgmtState pcsmodel.ManagementStateFilter, errInfo string) {
	funcname := "updateHWState()"

	m.hwStateMapLock.Lock()
	comp, ok := m.hwStateMap[xname]
	if !ok {
		m.hwStateMapLock.Unlock()
		//Something's wrong...
		m.logger.Errorf("%s: INTERNAL ERROR: no HW map entry for '%s'",
			funcname, xname)
		return
	}

	//See if the HW state has changed, and if so, update the ETCD record.

	hwStateStr := strings.ToLower(hwState.String())
	mgmtStateStr := strings.ToLower(mgmtState.String())

	if hwStateStr == strings.ToLower(comp.PSComp.PowerState) &&
		mgmtStateStr == strings.ToLower(comp.PSComp.ManagementState) {
		m.hwStateMapLock.Unlock()
		return
	}

	//Update local map

	comp.PSComp.PowerState = hwStateStr
	comp.PSComp.ManagementState = mgmtStateStr
	comp.PSComp.LastUpdated = time.Now()
	comp.PSComp.Error = errInfo
	comp.smdPending = true
	comp.smdRevision++

	//Update stored map

	var psc pcsmodel.PowerStatusComponent
	psc.XName = xname
	psc.PowerState = hwStateStr
	psc.ManagementState = mgmtStateStr
	psc.Error = errInfo
	psc.SupportedPowerTransitions = comp.PSComp.SupportedPowerTransitions
	psc.LastUpdated = comp.PSComp.LastUpdated
	m.hwStateMapLock.Unlock()

	err := m.kvStore.StorePowerStatus(psc)
	if err != nil {
		m.logger.Errorf("%s: ERROR storing component state for '%s': %v",
			funcname, xname, err)
		return
	}
}

// Translate redfish resetType values into PCS values
func toPCSPowerActions(rfPowerActions []string) []string {
	pcsPowerActions := make([]string, 0)
	actionMap := make(map[pcsmodel.Operation]bool)
	for _, rfAction := range rfPowerActions {
		switch strings.ToLower(rfAction) {
		case "forceoff":
			if _, ok := actionMap[pcsmodel.Operation_ForceOff]; !ok {
				actionMap[pcsmodel.Operation_ForceOff] = true
				pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_ForceOff.String())
			}
		case "forcerestart":
			fallthrough
		case "gracefulrestart":
			if _, ok := actionMap[pcsmodel.Operation_SoftRestart]; !ok {
				actionMap[pcsmodel.Operation_SoftRestart] = true
				pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_SoftRestart.String())
			}
		case "off":
			fallthrough
		case "gracefulshutdown":
			if _, ok := actionMap[pcsmodel.Operation_SoftOff]; !ok {
				actionMap[pcsmodel.Operation_SoftOff] = true
				pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_SoftOff.String())
			}
			if _, ok := actionMap[pcsmodel.Operation_Off]; !ok {
				actionMap[pcsmodel.Operation_Off] = true
				pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_Off.String())
			}
		case "on":
			if _, ok := actionMap[pcsmodel.Operation_On]; !ok {
				actionMap[pcsmodel.Operation_On] = true
				pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_On.String())
			}
		// PCS doesn't currently support sending these reset types
		case "nmi":
			fallthrough
		case "forceon":
			fallthrough
		case "powercycle":
			fallthrough
		case "pushpowerbutton":
			fallthrough
		default:
			continue
		}
	}
	_, onOk := actionMap[pcsmodel.Operation_On]
	_, offOk := actionMap[pcsmodel.Operation_Off]
	if onOk && offOk {
		// Both on and off must be supported for init and hard-restart
		pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_Init.String(), pcsmodel.Operation_HardRestart.String())
		if _, ok := actionMap[pcsmodel.Operation_SoftRestart]; !ok {
			// Add soft-restart if not added already. GracefulShutdown->on is
			// used in place of *restart when *restart is not supported.
			pcsPowerActions = append(pcsPowerActions, pcsmodel.Operation_SoftRestart.String())
		}
	}
	return pcsPowerActions
}

// Attempts to become the power status master. Succeeds if there is no master
// yet or the current master has stopped refreshing its timestamp.
func (m *PowerStatusMonitor) getPowerStatusMaster(ctx context.Context) bool {
	now := time.Now()
	staleAfter := time.Duration(m.masterInterval*3) * time.Second
	acquired, err := m.kvStore.AcquirePowerStatusMaster(now, staleAfter)
	if err != nil {
		m.logger.Errorf("ERROR while trying to become the power status master: %v", err)
		return false
	}
	if !acquired {
		return false
	}

	m.mu.Lock()
	if m.stopped || ctx.Err() != nil {
		m.mu.Unlock()
		return false
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		m.startPowerStatusMaster(ctx, now)
	}()
	return true
}

func (m *PowerStatusMonitor) startPowerStatusMaster(ctx context.Context, lastUpdated time.Time) {
	m.logger.Infof("Starting keep alive for power status master")
	keepAlive := time.NewTicker(time.Duration(m.masterInterval) * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-ctx.Done():
			m.isPowerStatusMaster.Store(false)
			return
		case <-keepAlive.C:
			if ctx.Err() != nil {
				m.isPowerStatusMaster.Store(false)
				return
			}
			now := time.Now()
			success, err := m.kvStore.TASPowerStatusMaster(now, lastUpdated)
			if err != nil {
				m.logger.Errorf("ERROR while trying to refresh power status master: %v", err)
				continue
			}
			if !success {
				// Someone else became master
				m.logger.Infof("Lost power status master")
				m.isPowerStatusMaster.Store(false)
				return
			}
			lastUpdated = now
		}
	}
}

func (m *PowerStatusMonitor) flushPendingSmdPowerStates() error {
	type pendingUpdate struct {
		comp     *componentPowerInfo
		revision uint64
	}
	pending := make(map[string]pendingUpdate)
	var updatedComponents []pcsmodel.PowerStatusComponent
	m.hwStateMapLock.RLock()
	for xname, comp := range m.hwStateMap {
		if comp.smdPending {
			pending[xname] = pendingUpdate{comp: comp, revision: comp.smdRevision}
			updatedComponents = append(updatedComponents, comp.PSComp)
		}
	}
	m.hwStateMapLock.RUnlock()
	if len(updatedComponents) == 0 {
		return nil
	}

	if err := m.updateSmdPowerState(updatedComponents); err != nil {
		return err
	}

	m.hwStateMapLock.Lock()
	for xname, update := range pending {
		if comp := m.hwStateMap[xname]; comp == update.comp && comp.smdRevision == update.revision {
			comp.smdPending = false
		}
	}
	m.hwStateMapLock.Unlock()
	m.logger.Infof("Processed %d pending component updates for SMD", len(updatedComponents))
	return nil
}

func (m *PowerStatusMonitor) updateSmdPowerState(updatedComponents []pcsmodel.PowerStatusComponent) error {
	// The states we care about propagating to SMD, currently only On and Off?
	// Looking at the SMD code, it implies that only On and Off should be updated
	// via endpoints, the likes of Unknown, Empty are "internal" states:
	// https://github.com/OpenCHAMI/smd/blob/v2.19.0/SMD-DESIGN.md?plain=1#L339-L353
	stateToPropagate := []string{pcsmodel.PowerStateFilter_On.String(), pcsmodel.PowerStateFilter_Off.String()}

	// Split the updated components by state
	compsByState := make(map[string][]string)
	for _, state := range stateToPropagate {
		compsByState[state] = make([]string, 0)
	}

	for _, comp := range updatedComponents {
		if _, ok := compsByState[comp.PowerState]; ok {
			compsByState[comp.PowerState] = append(compsByState[comp.PowerState], comp.XName)
		}
	}

	// For each state, do a bulk update to SMD
	// Note if the number of components becomes excessive, we can do a series of
	// batch updates here.
	for state, components := range compsByState {
		// Skip if no components to update
		if len(components) == 0 {
			continue
		}

		err := m.hsmHandle.BulkComponentStateUpdate(components, state)
		if err != nil {
			return fmt.Errorf("Error performing SMD bulk state update: %v", err)
		}
	}

	return nil
}
