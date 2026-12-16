package linux

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const fakeExitOperation = "restart before exit 🚪"

func TestLaunchRetainsExactExitsWithoutHandoff(t *testing.T) {
	root, scope := prepareExitLaunch(t, "clean", "")
	first := fakeExitInstanceID(1)
	second := fakeExitInstanceID(2)

	for range 2 {
		code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
		if code != 0 || err != nil {
			t.Fatalf("launch outcome = (%d, %v)", code, err)
		}
	}
	calls := readInvocations(t, filepath.Join(root, "invocations.jsonl"))
	if len(calls) != 2 {
		t.Fatalf("clean exit launched an extra child: %d invocations", len(calls))
	}
	assertFakeRegistrationsRemoved(t, calls)

	transport, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	otherObserver, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	if !transport.RestartExited(first, fakeExitOperation) || !otherObserver.RestartExited(first, fakeExitOperation) {
		t.Fatal("the first exit was overwritten or consumed by another observer")
	}
	if !transport.RestartExited(second, fakeExitOperation) {
		t.Fatal("the other original with the same prefix was not confirmed")
	}
	if transport.RestartExited(first, "a different restart") {
		t.Fatal("the exit was attributed to another restart")
	}

	directory := filepath.Join(transport.directory, restartExitDirectory)
	file := restartExitPath(directory, first, fakeExitOperation)
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("exit receipt is not private: %v, %v", info, err)
	}
	expired := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(file, expired, expired); err != nil {
		t.Fatal(err)
	}
	if transport.RestartExited(first, fakeExitOperation) {
		t.Fatal("stale receipt confirmed an exit")
	}
	code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
	if code != 0 || err != nil {
		t.Fatalf("launch outcome = (%d, %v)", code, err)
	}
	if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired receipt was not pruned: %v", err)
	}
	if !transport.RestartExited(second, fakeExitOperation) {
		t.Fatal("pruning removed a still-current receipt")
	}
}

func TestLaunchConfirmsHangingUpAnAcceptedRestart(t *testing.T) {
	root, scope := prepareExitLaunch(t, "hangup", "")
	code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
	if code != 128+int(syscall.SIGHUP) || err != nil {
		t.Fatalf("hangup outcome = (%d, %v)", code, err)
	}
	calls := readInvocations(t, filepath.Join(root, "invocations.jsonl"))
	if len(calls) != 1 {
		t.Fatalf("hangup started a replacement: %d invocations", len(calls))
	}

	transport, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	if !transport.RestartExited(fakeExitInstanceID(1), fakeExitOperation) {
		t.Fatal("the accepted restart remained pending after terminal hangup")
	}
}

func TestLaunchRejectsUnprovenExit(t *testing.T) {
	for _, scenario := range []struct {
		mode     string
		handoff  string
		exitCode int
		children int
	}{
		{mode: "no-acceptance", children: 1},
		{mode: "stale-token", children: 1},
		{mode: "wrong-binding", children: 1},
		{mode: "public-marker", children: 1},
		{mode: "nonzero", exitCode: 27, children: 1},
		{mode: "signal", exitCode: 128 + int(syscall.SIGKILL), children: 1},
		{mode: "handoff", handoff: "valid", children: 2},
	} {
		t.Run(scenario.mode, func(t *testing.T) {
			root, scope := prepareExitLaunch(t, scenario.mode, scenario.handoff)
			code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
			if code != scenario.exitCode || err != nil {
				t.Fatalf("launch outcome = (%d, %v), want exit code %d", code, err, scenario.exitCode)
			}
			if calls := readInvocations(t, filepath.Join(root, "invocations.jsonl")); len(calls) != scenario.children {
				t.Fatalf("child invocations = %d, want %d", len(calls), scenario.children)
			}
			transport, err := NewTransport(scope)
			if err != nil {
				t.Fatal(err)
			}
			if transport.RestartExited(fakeExitInstanceID(1), fakeExitOperation) {
				t.Fatal("launcher confirmed an unproven exit")
			}
		})
	}
}

func TestRestartExitedRejectsMalformedReceipt(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	scope := protocol.Scope{ID: "0123456789abcdef"}
	transport, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	instanceID := fakeExitInstanceID(1)
	directory := filepath.Join(transport.directory, restartExitDirectory)
	file := restartExitPath(directory, instanceID, fakeExitOperation)
	malformed := map[string]any{
		"version":     protocol.Version,
		"scope":       []string{scope.ID},
		"instanceId":  instanceID,
		"operationId": fakeExitOperation,
	}
	if err := WritePrivateJSON(file, malformed); err != nil {
		t.Fatal(err)
	}
	if transport.RestartExited(instanceID, fakeExitOperation) {
		t.Fatal("an invalid scope field confirmed an exit")
	}
}

func prepareExitLaunch(t *testing.T, mode, handoff string) (string, protocol.Scope) {
	t.Helper()
	root, err := os.MkdirTemp("", "e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	session := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(session, []byte("session"), 0600); err != nil {
		t.Fatal(err)
	}
	prepareFakeOMP(t, root, filepath.Join(root, "invocations.jsonl"), session, root, handoff)
	t.Setenv("OMPI_TEST_REGISTER", "1")
	t.Setenv("OMPI_TEST_RESTART_EXIT", mode)
	scope, err := protocol.GetScope("", root)
	if err != nil {
		t.Fatal(err)
	}
	return root, scope
}

func fakeExitInstanceID(call int) string {
	return fmt.Sprintf("%032x", call)
}

func writeFakeAcceptedRestart(t *testing.T, invocation fakeInvocation, launchDir, mode string) {
	t.Helper()
	if mode == "no-acceptance" || (mode == "handoff" && invocation.CallNumber != 1) {
		return
	}
	accepted := acceptedRestart{
		launchRegistration: launchRegistration{
			Version:    protocol.Version,
			Token:      invocation.Token,
			Scope:      invocation.Launch["scope"].(map[string]any)["id"].(string),
			InstanceID: fakeExitInstanceID(invocation.CallNumber),
			PID:        os.Getpid(),
		},
		OperationID: fakeExitOperation,
	}
	switch mode {
	case "stale-token":
		accepted.Token = strings.Repeat("0", 32)
	case "wrong-binding":
		accepted.InstanceID = fakeExitInstanceID(invocation.CallNumber + 1)
	}
	file := filepath.Join(launchDir, restartAcceptedFilename)
	if err := WritePrivateJSON(file, accepted); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "public-marker":
		if err := os.Chmod(file, 0644); err != nil {
			t.Fatal(err)
		}
	case "nonzero":
		os.Exit(27)
	case "signal":
		if err := syscall.Kill(os.Getpid(), syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	case "hangup":
		if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
	}
}
