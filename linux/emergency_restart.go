package linux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const (
	emergencySessionFilename = "emergency-session.json"
	emergencyGraceFilename   = "emergency-grace.json"
	emergencyGrace           = 500 * time.Millisecond
	emergencyStopTimeout     = 250 * time.Millisecond
	emergencyReapTimeout     = 2 * time.Second
	emergencyRequestTimeout  = 2 * time.Second
)

// publishEmergencySession in omp/emergency-restart.js writes one witness per
// live binding; the launcher endpoint belongs to the whole child boot.
type emergencySession struct {
	Version      int    `json:"version"`
	Token        string `json:"token"`
	Scope        string `json:"scope"`
	InstanceID   string `json:"instanceId"`
	PID          int    `json:"pid"`
	SessionID    string `json:"sessionId"`
	Conversation string `json:"conversation,omitempty"`
	SessionFile  string `json:"sessionFile"`
	CWD          string `json:"cwd"`
}

type emergencyRecovery struct {
	session    emergencySession
	transcript restartFileIdentity
	directory  restartFileIdentity
}

func (session emergencySession) recovery() (emergencyRecovery, error) {
	if !filepath.IsAbs(session.SessionFile) || filepath.Clean(session.SessionFile) != session.SessionFile ||
		!filepath.IsAbs(session.CWD) || filepath.Clean(session.CWD) != session.CWD {
		return emergencyRecovery{}, errors.New("session paths are not normalized and absolute")
	}
	transcript, err := restartPathIdentity(session.SessionFile, false)
	if err != nil {
		return emergencyRecovery{}, err
	}
	sessionID, valid, err := readLegacySessionID(session.SessionFile)
	if err != nil {
		return emergencyRecovery{}, err
	}
	if !valid || sessionID != session.SessionID {
		return emergencyRecovery{}, errors.New("the saved transcript does not identify the current session")
	}
	directory, err := restartPathIdentity(session.CWD, true)
	if err != nil {
		return emergencyRecovery{}, err
	}
	if err := ensureWorkingDirectory(session.CWD); err != nil {
		return emergencyRecovery{}, err
	}
	return emergencyRecovery{
		session:    session,
		transcript: transcript,
		directory:  directory,
	}, nil
}

type emergencyLaunch struct {
	directory  string
	token      string
	endpointID string
	scope      protocol.Scope
}

func (launch emergencyLaunch) verify(transport *Transport, childPID int, instanceID, graceOperationID string) (emergencyRecovery, error) {
	var session emergencySession
	if err := readRestoreJSON(filepath.Join(launch.directory, emergencySessionFilename), &session); err != nil {
		return emergencyRecovery{}, fmt.Errorf("read current emergency session: %w", err)
	}
	if session.Version != protocol.Version || session.Token != launch.token || session.Scope != launch.scope.ID ||
		session.InstanceID != instanceID || session.PID != childPID {
		return emergencyRecovery{}, errors.New("emergency session does not match this child and binding")
	}
	var registration launchRegistration
	registrationPath := filepath.Join(launch.directory, launchRegistrationPrefix+instanceID+launchRegistrationSuffix)
	if err := readRestoreJSON(registrationPath, &registration); err != nil {
		return emergencyRecovery{}, fmt.Errorf("read current child registration: %w", err)
	}
	if registration != (launchRegistration{
		Version:    protocol.Version,
		Token:      launch.token,
		Scope:      launch.scope.ID,
		InstanceID: instanceID,
		PID:        childPID,
	}) {
		return emergencyRecovery{}, errors.New("registration does not match this child and binding")
	}
	var encoded json.RawMessage
	if err := readRestoreJSON(filepath.Join(transport.directory, instanceID+".json"), &encoded); err != nil {
		return emergencyRecovery{}, fmt.Errorf("read current discovery record: %w", err)
	}
	if err := validateRecordShape(encoded); err != nil {
		return emergencyRecovery{}, err
	}
	var record protocol.Record
	if err := json.Unmarshal(encoded, &record); err != nil {
		return emergencyRecovery{}, err
	}
	if err := protocol.ValidateRecord(record, launch.scope); err != nil {
		return emergencyRecovery{}, err
	}
	if !record.LauncherManaged || record.InstanceID != instanceID || record.PID != childPID ||
		record.EmergencyEndpointID != launch.endpointID || record.SessionID != session.SessionID || record.CWD != session.CWD ||
		record.Conversation != session.Conversation || record.SessionFile == nil || *record.SessionFile != session.SessionFile {
		return emergencyRecovery{}, errors.New("discovery record does not match the current emergency session")
	}
	running := record.State == "running" && record.OperationID == nil
	gracePending := graceOperationID != "" && record.State == "restart-requested" &&
		record.OperationID != nil && *record.OperationID == graceOperationID
	if !running && !gracePending {
		return emergencyRecovery{}, errors.New("another lifecycle operation is already pending; it cannot be promoted safely")
	}
	return session.recovery()
}

type emergencyRequest struct {
	request protocol.Request
	result  chan *protocol.Error
}

type emergencyEndpoint struct {
	listener  *net.UnixListener
	transport *Transport
	requests  chan emergencyRequest
	done      chan struct{}
}

func (launch emergencyLaunch) listen() (*emergencyEndpoint, error) {
	transport, err := NewTransport(launch.scope)
	if err != nil {
		return nil, err
	}
	path, err := emergencySocketPath(transport.directory, launch.endpointID)
	if err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// The parent directory is private from before bind; chmod also makes the
	// socket itself private for clients that verify its mode.
	if err := os.Chmod(path, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	return &emergencyEndpoint{
		listener:  listener,
		transport: transport,
		requests:  make(chan emergencyRequest),
		done:      make(chan struct{}),
	}, nil
}

func (endpoint *emergencyEndpoint) serve() {
	for {
		connection, err := endpoint.listener.AcceptUnix()
		if err != nil {
			return
		}
		endpoint.serveRequest(connection)
	}
}

func (endpoint *emergencyEndpoint) close() {
	close(endpoint.done)
	_ = endpoint.listener.Close()
}

func (endpoint *emergencyEndpoint) serveRequest(connection *net.UnixConn) {
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(emergencyRequestTimeout))
	encoded, err := readFrame(connection)
	if err != nil {
		return
	}
	var request protocol.Request
	if err := json.Unmarshal(encoded, &request); err != nil {
		return
	}
	response := protocol.Response{
		Version:    protocol.Version,
		InstanceID: request.InstanceID,
		RequestID:  request.RequestID,
	}
	if err := protocol.ValidateRequest(request); err != nil {
		response.Error = &protocol.Error{Code: "INVALID_REQUEST", Message: err.Error()}
	} else if request.Action != "restart-now" {
		response.Error = &protocol.Error{Code: "UNSUPPORTED_ACTION", Message: "The owning launcher only accepts explicit restart now requests."}
	} else {
		result := make(chan *protocol.Error, 1)
		select {
		case endpoint.requests <- emergencyRequest{request: request, result: result}:
		case <-endpoint.done:
			return
		}
		select {
		case response.Error = <-result:
		case <-endpoint.done:
			return
		}
		if response.Error == nil {
			response.OK = true
			response.Data = &protocol.Data{State: "accepted", OperationID: &request.RequestID}
		}
	}
	_ = json.NewEncoder(connection).Encode(response)
}

// Only the child wait loop mutates this state. Socket workers hand requests to
// that loop and never have a process handle or authority to signal anything.
type emergencySupervisor struct {
	launch              emergencyLaunch
	endpoint            *emergencyEndpoint
	operation           *emergencyOperation
	deadline            *time.Timer
	stopGrace           context.CancelFunc
	waitingForGraceExit bool
	interrupted         bool
	terminal            syscall.Termios
	savedTerminal       bool
}

func newEmergencySupervisor(launch emergencyLaunch) (*emergencySupervisor, error) {
	endpoint, err := launch.listen()
	if err != nil {
		return nil, err
	}
	supervisor := &emergencySupervisor{launch: launch, endpoint: endpoint}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&supervisor.terminal)))
	supervisor.savedTerminal = errno == 0
	return supervisor, nil
}

func (supervisor *emergencySupervisor) close() {
	supervisor.endpoint.close()
	supervisor.revokeGrace()
	if supervisor.deadline != nil {
		supervisor.deadline.Stop()
	}
	// A forcibly interrupted OMP never restores the inherited terminal mode.
	if supervisor.interrupted && supervisor.savedTerminal {
		_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, os.Stdin.Fd(), syscall.TCSETS, uintptr(unsafe.Pointer(&supervisor.terminal)))
	}
}

func (supervisor *emergencySupervisor) admit(childPID int, incoming emergencyRequest, signals <-chan os.Signal) <-chan time.Time {
	if supervisor.operation != nil || supervisor.interrupted {
		incoming.result <- &protocol.Error{Code: "RESTART_PENDING", Message: "An emergency restart is already in progress."}
		return nil
	}
	if !canStopChild(childProcessState(childPID)) || len(signals) != 0 {
		incoming.result <- &protocol.Error{Code: "INSTANCE_CLOSING", Message: "The current child is exiting or already stopped."}
		return nil
	}
	recovery, err := supervisor.launch.verify(supervisor.endpoint.transport, childPID, incoming.request.InstanceID, "")
	if err != nil {
		incoming.result <- &protocol.Error{Code: "RESTART_CONTEXT_UNVERIFIED", Message: err.Error()}
		return nil
	}
	if incoming.request.Conversation != "" &&
		(incoming.request.ExpectedSessionID != recovery.session.SessionID || incoming.request.Conversation != recovery.session.Conversation) {
		incoming.result <- &protocol.Error{Code: "CONVERSATION_CHANGED", Message: "The instance no longer has the selected conversation."}
		return nil
	}
	operation := emergencyOperation{request: incoming.request, recovery: recovery}
	supervisor.operation = &operation
	incoming.result <- nil

	supervisor.deadline = time.NewTimer(emergencyGrace)
	if err := WritePrivateJSON(supervisor.gracePath(), emergencyGraceRequest{
		emergencySession: recovery.session,
		OperationID:      operation.request.RequestID,
	}); err == nil {
		var ctx context.Context
		ctx, supervisor.stopGrace = context.WithTimeout(context.Background(), emergencyGrace)
		go offerEmergencyGrace(ctx, supervisor.endpoint.transport, operation)
	}
	return supervisor.deadline.C
}

func (supervisor *emergencySupervisor) expire(process *os.Process, signals <-chan os.Signal) <-chan time.Time {
	if supervisor.waitingForGraceExit {
		supervisor.waitingForGraceExit = false
		supervisor.reject("emergency-grace-exit-timeout")
		return nil
	}
	if supervisor.interrupted {
		supervisor.reject("emergency-reap-timeout")
		return nil
	}
	operation := *supervisor.operation
	refusal := supervisor.launch.interrupt(process, supervisor.endpoint.transport, operation, signals)
	if refusal != "" {
		if supervisor.stopGrace == nil || len(signals) != 0 || !supervisor.launch.gracefulShutdownStarted(operation) {
			supervisor.reject(refusal)
			return nil
		}
		// A matching teardown can have retired the witness already. Do
		// not force it; allow a bounded wait for its correlated handoff.
		supervisor.waitingForGraceExit = true
	} else {
		supervisor.interrupted = true
		supervisor.revokeGrace()
	}
	supervisor.deadline.Reset(emergencyReapTimeout)
	return supervisor.deadline.C
}

func (supervisor *emergencySupervisor) completed(signal syscall.Signal) *emergencyOperation {
	if supervisor == nil || supervisor.operation == nil {
		return nil
	}
	operation := supervisor.operation
	if supervisor.interrupted && signal == syscall.SIGKILL {
		return operation
	}
	if signal == 0 && supervisor.stopGrace != nil && supervisor.launch.completedGrace(*operation) {
		return operation
	}
	supervisor.reject("emergency-child-exited")
	return nil
}

func (supervisor *emergencySupervisor) reject(reason string) {
	if supervisor == nil || supervisor.operation == nil {
		return
	}
	supervisor.revokeGrace()
	supervisor.operation.observer(supervisor.launch.scope).observe("replacement-failed", reason, nil, 0)
	supervisor.operation = nil
}

func (supervisor *emergencySupervisor) gracePath() string {
	return filepath.Join(supervisor.launch.directory, emergencyGraceFilename)
}

func (supervisor *emergencySupervisor) revokeGrace() {
	if supervisor.stopGrace != nil {
		supervisor.stopGrace()
		_ = os.Remove(supervisor.gracePath())
		supervisor.stopGrace = nil
	}
}

type emergencyGraceRequest struct {
	emergencySession
	OperationID string `json:"operationId"`
}

func offerEmergencyGrace(ctx context.Context, transport *Transport, operation emergencyOperation) {
	path, err := socketPath(transport.directory, operation.recovery.session.InstanceID)
	if err != nil {
		return
	}
	connection, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return
	}
	defer connection.Close()
	stopCancellation := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stopCancellation()
	if json.NewEncoder(connection).Encode(operation.request) == nil {
		// Let the host finish the usual acknowledgement before shutdown.
		// Only an actual matching exit and handoff can authorize recovery.
		_, _ = readFrame(connection)
	}
}

func (launch emergencyLaunch) completedGrace(operation emergencyOperation) bool {
	handoff, err := readHandoff(filepath.Join(launch.directory, "handoff.json"), launch.token)
	session := operation.recovery.session
	return err == nil && handoff.Version == protocol.Version &&
		handoff.OperationID == operation.request.RequestID && handoff.InstanceID == session.InstanceID &&
		handoff.SessionFile == session.SessionFile && handoff.CWD == session.CWD && handoff.Emergency &&
		!handoff.RestartWrapper && handoff.NativeTarget == nil && handoff.FreshLaunch == nil
}

func (launch emergencyLaunch) gracefulShutdownStarted(operation emergencyOperation) bool {
	expected := operation.observer(launch.scope).id
	return expected.OperationID != "" && readRestartMarker(filepath.Join(launch.directory, restartObservationFilename)) == expected
}

type emergencyOperation struct {
	request  protocol.Request
	recovery emergencyRecovery
}

func (operation emergencyOperation) observer(scope protocol.Scope) restartObserver {
	return observeRestart(scope, restartRecord{
		OperationID:        operation.request.RequestID,
		PreviousInstanceID: operation.recovery.session.InstanceID,
	})
}

func (operation emergencyOperation) restartRecord() *restartRecord {
	session := operation.recovery.session
	return &restartRecord{
		OperationID:          operation.request.RequestID,
		PreviousInstanceID:   session.InstanceID,
		EmergencySessionID:   session.SessionID,
		EmergencySessionFile: session.SessionFile,
		EmergencyCWD:         session.CWD,
	}
}

// Pause the whole thread group before inspecting the last witness; the adapter
// cannot switch conversations or begin shutdown between that check and SIGKILL.
// Never resume a child the launcher did not stop.
func (launch emergencyLaunch) interrupt(process *os.Process, transport *Transport, operation emergencyOperation, signals <-chan os.Signal) string {
	state := childProcessState(process.Pid)
	if len(signals) != 0 || !canStopChild(state) {
		return "emergency-child-unavailable"
	}
	if err := process.Signal(syscall.SIGSTOP); err != nil {
		return "emergency-stop-failed"
	}
	interrupted := false
	defer func() {
		if !interrupted {
			_ = process.Signal(syscall.SIGCONT)
		}
	}()
	if err := waitForEmergencyStop(process.Pid, signals); err != nil {
		return "emergency-stop-failed"
	}
	current, err := launch.verify(transport, process.Pid, operation.recovery.session.InstanceID, operation.request.RequestID)
	if err != nil || current != operation.recovery {
		return "emergency-context-changed"
	}
	if len(signals) != 0 || childProcessState(process.Pid) != 'T' {
		return "emergency-child-unavailable"
	}
	if err := process.Kill(); err != nil {
		return "emergency-interrupt-failed"
	}
	interrupted = true
	return ""
}

func childProcessState(pid int) byte {
	contents, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	_, fields, ok := strings.Cut(string(contents), ") ")
	// A process name may itself contain ") "; the final delimiter ends it.
	if last := strings.LastIndex(fields, ") "); last >= 0 {
		fields = fields[last+2:]
	}
	if !ok || len(fields) < 2 || fields[1] != ' ' {
		return 0
	}
	return fields[0]
}

func canStopChild(state byte) bool {
	return state == 'R' || state == 'S' || state == 'D' || state == 'I'
}

func waitForEmergencyStop(pid int, signals <-chan os.Signal) error {
	until := time.Now().Add(emergencyStopTimeout)
	for time.Now().Before(until) && len(signals) == 0 {
		// WSTOPPED cannot reap an exit from the goroutine running cmd.Wait.
		// A nonzero si_signo reports a completed group stop, not just a
		// stopped leader while another OMP thread is still running.
		var info [32]int32
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, 1 /* P_PID */, uintptr(pid), uintptr(unsafe.Pointer(&info)), syscall.WSTOPPED|syscall.WNOHANG, 0, 0)
		if errno != 0 && errno != syscall.EINTR {
			return errno
		}
		if errno == 0 && info[0] != 0 && childProcessState(pid) == 'T' {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return errors.New("the current child did not stop within the emergency deadline")
}
