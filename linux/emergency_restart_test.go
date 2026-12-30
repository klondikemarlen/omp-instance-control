package linux

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestEmergencyRestartRelaunchesStalledChildInSavedSession(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "stalled")
	stale := fixture.record
	stale.InstanceID = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if response := fixture.request(t, stale); response.OK || response.Error == nil || response.Error.Code != "RESTART_CONTEXT_UNVERIFIED" {
		t.Fatalf("stale binding was not rejected: %+v", response)
	}
	requestID := fixture.accept(t)
	if duplicate := fixture.request(t, fixture.record); duplicate.Error == nil || duplicate.Error.Code != "RESTART_PENDING" {
		t.Fatalf("concurrent request was not rejected: %+v", duplicate)
	}
	fixture.assertReplacement(t, requestID)
}

func TestEmergencyRestartHonorsCorrelatedGracefulTeardown(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "graceful")
	requestID := fixture.accept(t)
	fixture.assertReplacement(t, requestID)
	if _, err := os.Stat(filepath.Join(fixture.root, "teardown-complete")); err != nil {
		t.Fatalf("responsive child never completed graceful teardown: %v", err)
	}
}

func TestEmergencyRestartRejectsAStaleConversationGuard(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "guarded-stalled")
	response := fixture.requestWithGuard(t, fixture.record, fixture.record.SessionID, strings.Repeat("2", 32))
	if response.OK || response.Error == nil || response.Error.Code != "CONVERSATION_CHANGED" {
		t.Fatalf("stale conversation generation was not rejected: %+v", response)
	}
	fixture.allowExit(t)
	fixture.assertExit(t, 0)
	fixture.assertNoReplacement(t)
}

func TestEmergencyRestartRechecksConversationAfterAcknowledgement(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "guarded-stalled")
	record := fixture.record
	response := fixture.requestWithGuard(t, record, record.SessionID, record.Conversation)
	if !response.OK {
		t.Fatalf("current guarded restart was refused: %v", response.Error)
	}

	witness := filepath.Join(fixture.launchDir, emergencySessionFilename)
	var current emergencySession
	if err := ReadPrivateJSON(witness, &current); err != nil {
		t.Fatal(err)
	}
	// Returning to the very same session is still a new binding.
	current.Conversation = strings.Repeat("2", 32)
	record.Conversation = current.Conversation
	if err := WritePrivateJSON(witness, current); err != nil {
		t.Fatal(err)
	}
	if err := WritePrivateJSON(filepath.Join(fixture.transport.directory, record.InstanceID+".json"), record); err != nil {
		t.Fatal(err)
	}

	fixture.assertRefusal(t, *response.Data.OperationID, "emergency-context-changed")
	fixture.allowExit(t)
	fixture.assertExit(t, 0)
	fixture.assertNoReplacement(t)
}

func TestEmergencyRestartPassesTheOriginalGuardToGracefulTeardown(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "guarded-graceful")
	record := fixture.record
	response := fixture.requestWithGuard(t, record, record.SessionID, record.Conversation)
	if !response.OK {
		t.Fatalf("guarded graceful restart was refused: %v", response.Error)
	}
	fixture.assertReplacement(t, *response.Data.OperationID)
	if _, err := os.Stat(filepath.Join(fixture.root, "teardown-complete")); err != nil {
		t.Fatalf("guarded graceful teardown did not finish: %v", err)
	}
}

func TestEmergencyRestartDeclinesAfterCurrentWitnessIsRevoked(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "stalled")
	requestID := fixture.accept(t)
	if err := os.Remove(filepath.Join(fixture.launchDir, emergencySessionFilename)); err != nil {
		t.Fatal(err)
	}
	fixture.assertRefusal(t, requestID, "emergency-context-changed")
	fixture.allowExit(t)
	fixture.assertExit(t, 0)
	fixture.assertNoReplacement(t)
}

func TestEmergencyRestartDoesNotResumeAlreadyStoppedChild(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "stalled")
	requestID := fixture.accept(t)
	process, err := os.FindProcess(fixture.record.PID)
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	defer process.Signal(syscall.SIGCONT)
	if err := process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	waitEmergencyTest(t, func() bool {
		return childProcessState(process.Pid) == 'T'
	})
	fixture.assertRefusal(t, requestID, "emergency-child-unavailable")
	if state := childProcessState(process.Pid); state != 'T' {
		t.Fatalf("launcher changed job control state to %q", state)
	}
	fixture.allowExit(t)
	if err := process.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	fixture.assertExit(t, 0)
	fixture.assertNoReplacement(t)
}

func TestEmergencyRestartDoesNotRecoverUnrelatedExitsDuringGrace(t *testing.T) {
	for _, scenario := range []struct {
		mode string
		code int
	}{
		{mode: "unrelated-exit", code: 0},
		{mode: "unrelated-kill", code: 128 + int(syscall.SIGKILL)},
		{mode: "uncorrelated-handoff", code: 0},
	} {
		t.Run(scenario.mode, func(t *testing.T) {
			fixture := startEmergencyTestLaunch(t, scenario.mode)
			fixture.accept(t)
			fixture.allowExit(t)
			fixture.assertExit(t, scenario.code)
			fixture.assertNoReplacement(t)
		})
	}
}

func TestEmergencyRestartRefusesMismatchedSavedSessionHeader(t *testing.T) {
	fixture := startEmergencyTestLaunch(t, "stalled")
	if err := os.WriteFile(*fixture.record.SessionFile, []byte("{\"type\":\"session\",\"id\":\"another-session\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := fixture.request(t, fixture.record)
	if response.OK || response.Error == nil || response.Error.Code != "RESTART_CONTEXT_UNVERIFIED" {
		t.Fatalf("unrecoverable transcript was not rejected: %+v", response)
	}
	fixture.allowExit(t)
	fixture.assertExit(t, 0)
	fixture.assertNoReplacement(t)
}

type emergencyTestResult struct {
	code int
	err  error
}

type emergencyTestLaunch struct {
	root      string
	launchDir string
	scope     protocol.Scope
	transport *Transport
	record    protocol.Record
	done      <-chan emergencyTestResult
}

func startEmergencyTestLaunch(t *testing.T, mode string) emergencyTestLaunch {
	t.Helper()
	root, err := os.MkdirTemp("", "en-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	cwd := filepath.Join(root, "project")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "conversation.jsonl")
	if err := os.WriteFile(transcript, []byte("{\"type\":\"session\",\"id\":\"current-session\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prepareFakeOMP(t, root, filepath.Join(root, "unused.log"), transcript, cwd, "")
	t.Setenv("OMPI_EMERGENCY_TEST_CHILD", mode)
	t.Setenv("OMPI_EMERGENCY_TEST_ROOT", root)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec " + shellQuote(binary) + " -test.run='^TestEmergencyRestartChild$' -- \"$@\"\n"
	if err := os.WriteFile(os.Getenv(ompExecutableEnv), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	done := make(chan emergencyTestResult, 1)
	launcherExited := make(chan struct{})
	t.Cleanup(func() {
		_ = os.WriteFile(filepath.Join(root, "exit"), nil, 0o600)
		select {
		case <-launcherExited:
		case <-time.After(3 * time.Second):
			t.Error("test launcher did not exit")
		}
	})
	go func() {
		defer close(launcherExited)
		code, err := Launch([]string{"--no-tools", "do not replay"}, filepath.Join(root, "adapter.js"), "test")
		done <- emergencyTestResult{code: code, err: err}
	}()
	var ready struct {
		Record    protocol.Record
		Scope     protocol.Scope
		LaunchDir string
	}
	waitEmergencyTest(t, func() bool {
		return ReadPrivateJSON(filepath.Join(root, "ready.json"), &ready) == nil
	})
	transport, err := NewTransport(ready.Scope)
	if err != nil {
		t.Fatal(err)
	}
	return emergencyTestLaunch{
		root:      root,
		launchDir: ready.LaunchDir,
		scope:     ready.Scope,
		transport: transport,
		record:    ready.Record,
		done:      done,
	}
}

func (fixture emergencyTestLaunch) request(t *testing.T, record protocol.Record) protocol.Response {
	t.Helper()
	return fixture.requestWithGuard(t, record, "", "")
}

func (fixture emergencyTestLaunch) requestWithGuard(t *testing.T, record protocol.Record, sessionID, conversation string) protocol.Response {
	t.Helper()
	request, err := protocol.CreateRequest(record.InstanceID, "restart-now")
	if err != nil {
		t.Fatal(err)
	}
	request.ExpectedSessionID, request.Conversation = sessionID, conversation
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	response, err := fixture.transport.Request(ctx, record, request)
	if err != nil {
		t.Fatal(err)
	}
	if response.OK && (response.Data == nil || response.Data.OperationID == nil || *response.Data.OperationID != request.RequestID || response.Data.State != "accepted") {
		t.Fatalf("uncorrelated acknowledgement: %+v", response.Data)
	}
	return response
}

func (fixture emergencyTestLaunch) accept(t *testing.T) string {
	t.Helper()
	response := fixture.request(t, fixture.record)
	if !response.OK {
		t.Fatalf("restart now was refused: %v", response.Error)
	}
	return *response.Data.OperationID
}

func (fixture emergencyTestLaunch) allowExit(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(fixture.root, "exit"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture emergencyTestLaunch) assertRefusal(t *testing.T, requestID, reason string) {
	t.Helper()
	observer := observeRestart(fixture.scope, restartRecord{
		OperationID:        requestID,
		PreviousInstanceID: fixture.record.InstanceID,
	})
	var observation restartObservation
	waitEmergencyTest(t, func() bool {
		return readRestartJSON(observer.path(), &observation) && observation.Stage == "replacement-failed"
	})
	if observation.restartRecord != observer.id || observation.Error != reason {
		t.Fatalf("expected correlated refusal %q, got %+v", reason, observation)
	}
}

func (fixture emergencyTestLaunch) assertExit(t *testing.T, code int) {
	t.Helper()
	select {
	case result := <-fixture.done:
		if result.err != nil || result.code != code {
			t.Fatalf("launcher exited with status %d, error %v; want status %d", result.code, result.err, code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("launcher did not exit")
	}
	path, err := emergencySocketPath(fixture.transport.directory, fixture.record.EmergencyEndpointID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reaped child left a launcher socket: %v", err)
	}
}

func (fixture emergencyTestLaunch) assertNoReplacement(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(fixture.root, "replacement.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected replacement: %v", err)
	}
}

func (fixture emergencyTestLaunch) assertReplacement(t *testing.T, requestID string) {
	t.Helper()
	fixture.assertExit(t, 0)
	var replacement struct {
		Launch launchRecord
		PID    int
		CWD    string
		Args   []string
	}
	if err := ReadPrivateJSON(filepath.Join(fixture.root, "replacement.json"), &replacement); err != nil {
		t.Fatal(err)
	}
	previous := fixture.record
	wantRestart := restartRecord{
		OperationID:          requestID,
		PreviousInstanceID:   previous.InstanceID,
		EmergencySessionID:   previous.SessionID,
		EmergencySessionFile: *previous.SessionFile,
		EmergencyCWD:         previous.CWD,
		ResumeConversation: restartConversation{
			SessionID: previous.SessionID, SessionFile: *previous.SessionFile, CWD: previous.CWD,
		},
	}
	if replacement.Launch.LastRestart == nil || *replacement.Launch.LastRestart != wantRestart || replacement.PID == previous.PID ||
		replacement.Launch.EmergencyInstanceID == previous.EmergencyEndpointID || replacement.CWD != previous.CWD ||
		!containsPair(replacement.Args, "-r", previous.SessionID) || !contains(replacement.Args, "--session-dir="+filepath.Dir(*previous.SessionFile)) ||
		contains(replacement.Args, "--no-tools") || contains(replacement.Args, "do not replay") {
		t.Fatalf("unexpected replacement: %+v, want restart %+v", replacement, wantRestart)
	}
}

func waitEmergencyTest(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for emergency restart test condition")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestEmergencyRestartChild(t *testing.T) {
	mode := os.Getenv("OMPI_EMERGENCY_TEST_CHILD")
	if mode == "" {
		t.Skip("helper process only")
	}
	root, launchDir := os.Getenv("OMPI_EMERGENCY_TEST_ROOT"), os.Getenv(launchDirectoryEnv)
	var launch launchRecord
	if err := ReadPrivateJSON(filepath.Join(launchDir, "launch.json"), &launch); err != nil {
		t.Fatal(err)
	}
	if launch.LastRestart != nil {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := WritePrivateJSON(filepath.Join(root, "replacement.json"), struct {
			Launch launchRecord
			PID    int
			CWD    string
			Args   []string
		}{Launch: launch, PID: os.Getpid(), CWD: cwd, Args: os.Args}); err != nil {
			t.Fatal(err)
		}
		return
	}
	session := emergencySession{
		Version:     protocol.Version,
		Token:       os.Getenv(launchTokenEnv),
		Scope:       launch.Scope.ID,
		InstanceID:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		PID:         os.Getpid(),
		SessionID:   "current-session",
		SessionFile: os.Getenv("OMPI_TEST_SESSION"),
		CWD:         os.Getenv("OMPI_TEST_CWD"),
	}
	if strings.HasPrefix(mode, "guarded-") {
		session.Conversation = strings.Repeat("1", 32)
	}
	transport, err := NewTransport(launch.Scope)
	if err != nil {
		t.Fatal(err)
	}
	record := protocol.Record{
		Version:             session.Version,
		InstanceID:          session.InstanceID,
		EmergencyEndpointID: launch.EmergencyInstanceID,
		Scope:               session.Scope,
		PID:                 session.PID,
		CWD:                 session.CWD,
		SessionID:           session.SessionID,
		Conversation:        session.Conversation,
		SessionFile:         &session.SessionFile,
		LauncherManaged:     true,
		State:               "running",
	}
	registration := launchRegistration{
		Version:    record.Version,
		Token:      session.Token,
		Scope:      record.Scope,
		InstanceID: record.InstanceID,
		PID:        record.PID,
	}
	socket, err := socketPath(transport.directory, record.InstanceID)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	for path, value := range map[string]any{
		filepath.Join(launchDir, launchRegistrationPrefix+record.InstanceID+launchRegistrationSuffix): registration,
		filepath.Join(transport.directory, record.InstanceID+".json"):                                 record,
		filepath.Join(launchDir, emergencySessionFilename):                                            session,
	} {
		if err := WritePrivateJSON(path, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := WritePrivateJSON(filepath.Join(root, "ready.json"), struct {
		Record    protocol.Record
		Scope     protocol.Scope
		LaunchDir string
	}{Record: record, Scope: launch.Scope, LaunchDir: launchDir}); err != nil {
		t.Fatal(err)
	}
	if mode == "graceful" || mode == "guarded-graceful" {
		finishEmergencyTestGrace(t, listener, launchDir, root, session, launch.Scope)
		return
	}
	waitEmergencyTest(t, func() bool {
		_, err := os.Stat(filepath.Join(root, "exit"))
		return err == nil
	})
	if mode == "unrelated-kill" {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		t.Fatal("self-signal did not terminate the test helper")
	}
	if mode == "uncorrelated-handoff" {
		writeEmergencyTestHandoff(t, launchDir, session, "different-operation")
	}
}

func finishEmergencyTestGrace(t *testing.T, listener *net.UnixListener, launchDir, root string, session emergencySession, scope protocol.Scope) {
	t.Helper()
	_ = listener.SetDeadline(time.Now().Add(2 * time.Second))
	connection, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
	frame, err := readFrame(connection)
	if err != nil {
		t.Fatal(err)
	}
	var request protocol.Request
	if err := json.Unmarshal(frame, &request); err != nil {
		t.Fatal(err)
	}
	var permit emergencyGraceRequest
	if err := ReadPrivateJSON(filepath.Join(launchDir, emergencyGraceFilename), &permit); err != nil {
		t.Fatal(err)
	}
	if request.Action != "restart-now" || request.InstanceID != session.InstanceID || permit.OperationID != request.RequestID || permit.emergencySession != session {
		t.Fatalf("invalid grace request: %+v", request)
	}
	if session.Conversation != "" && (request.ExpectedSessionID != session.SessionID || request.Conversation != session.Conversation) {
		t.Fatalf("grace request lost its conversation binding: %+v", request)
	}
	observer := observeRestart(scope, restartRecord{OperationID: request.RequestID, PreviousInstanceID: session.InstanceID})
	if err := WritePrivateJSON(filepath.Join(launchDir, restartObservationFilename), observer.id); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(launchDir, emergencySessionFilename)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(emergencyGrace + 50*time.Millisecond)
	if _, err := os.Stat(filepath.Join(launchDir, emergencyGraceFilename)); err != nil {
		t.Fatalf("grace was revoked during matching teardown: %v", err)
	}
	writeEmergencyTestHandoff(t, launchDir, session, request.RequestID)
	if err := os.WriteFile(filepath.Join(root, "teardown-complete"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeEmergencyTestHandoff(t *testing.T, launchDir string, session emergencySession, operationID string) {
	t.Helper()
	if err := WritePrivateJSON(filepath.Join(launchDir, "handoff.json"), handoffRecord{
		Version:     session.Version,
		Token:       session.Token,
		OperationID: operationID,
		InstanceID:  session.InstanceID,
		Emergency:   true,
		SessionFile: session.SessionFile,
		CWD:         session.CWD,
	}); err != nil {
		t.Fatal(err)
	}
}
