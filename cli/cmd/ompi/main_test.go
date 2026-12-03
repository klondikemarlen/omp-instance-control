package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestParseRestartTargetRequiresOneTargetAndAcceptsTrailingNow(t *testing.T) {
	instanceID := strings.Repeat("a", 32)
	overlongID := strings.Repeat("a", 33)
	for _, testCase := range []struct {
		name        string
		positionals []string
		wantAll     bool
		wantID      string
		wantNow     bool
		wantError   bool
	}{
		{name: "all", positionals: []string{"all"}, wantAll: true},
		{name: "instance ID", positionals: []string{instanceID}, wantID: instanceID},
		{name: "single-character prefix", positionals: []string{"a"}, wantID: "a"},
		{name: "eight-character prefix", positionals: []string{"abcdef01"}, wantID: "abcdef01"},
		{name: "all now", positionals: []string{"all", "now"}, wantAll: true, wantNow: true},
		{name: "instance prefix now", positionals: []string{"abcdef01", "now"}, wantID: "abcdef01", wantNow: true},
		{name: "missing", wantError: true},
		{name: "multiple", positionals: []string{"all", instanceID}, wantError: true},
		{name: "now is not a target", positionals: []string{"now"}, wantError: true},
		{name: "now precedes target", positionals: []string{"now", "all"}, wantError: true},
		{name: "now is repeated", positionals: []string{"all", "now", "now"}, wantError: true},
		{name: "invalid ID", positionals: []string{"not-an-id"}, wantError: true},
		{name: "uppercase ID", positionals: []string{"ABCDEF01"}, wantError: true},
		{name: "overlong ID", positionals: []string{overlongID}, wantError: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			target, err := parseRestartTarget(testCase.positionals)
			if (err != nil) != testCase.wantError {
				t.Fatalf("parseRestartTarget() error = %v, want error %t", err, testCase.wantError)
			}
			if err == nil && (target.all != testCase.wantAll || target.instanceID != testCase.wantID || target.isEmergency != testCase.wantNow) {
				t.Fatalf("parseRestartTarget() = %#v, want (%t, %q, %t)", target, testCase.wantAll, testCase.wantID, testCase.wantNow)
			}
		})
	}
}

func TestParseSendArgumentsPreservesOptionLikeMessageAndRejectsAll(t *testing.T) {
	testParseMessageArguments(t, "send")
}

func TestParseSteerArgumentsPreservesOptionLikeMessage(t *testing.T) {
	testParseMessageArguments(t, "steer")
}

func testParseMessageArguments(t *testing.T, action string) {
	t.Helper()
	for _, testCase := range []struct {
		name        string
		args        []string
		wantID      string
		wantMessage string
		wantError   bool
	}{
		{name: "literal option-like message", args: []string{"abcd", "--profile all"}, wantID: "abcd", wantMessage: "--profile all"},
		{name: "literal dash message", args: []string{"abcd", "-x"}, wantID: "abcd", wantMessage: "-x"},
		{name: "all is forbidden", args: []string{"all", "hello"}, wantError: true},
		{name: "malformed target", args: []string{"bad-id", "hello"}, wantError: true},
		{name: "missing message", args: []string{"abcd"}, wantError: true},
		{name: "multiple message arguments", args: []string{"abcd", "hello", "world"}, wantError: true},
	} {
		t.Run(action+"/"+testCase.name, func(t *testing.T) {
			id, message, err := parseSendArguments(testCase.args, action)
			if (err != nil) != testCase.wantError {
				t.Fatalf("parseSendArguments() error = %v, want error %t", err, testCase.wantError)
			}
			if err == nil && (id != testCase.wantID || message != testCase.wantMessage) {
				t.Fatalf("parseSendArguments() = (%q, %q), want (%q, %q)", id, message, testCase.wantID, testCase.wantMessage)
			}
		})
	}
}

func TestResumeRequiresOneCanonicalGitHubPullRequestURL(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
	}{
		{
			name: "no URL",
		},
		{
			name: "GitHub issue where the owner is named pull",
			args: []string{"https://github.com/pull/example/issues/116"},
		},
		{
			name: "PR discussion link",
			args: []string{"https://github.com/example/project/pull/116#issuecomment-1"},
		},
		{
			name: "multiple PR URLs",
			args: []string{"https://github.com/example/project/pull/116", "https://github.com/example/project/pull/117"},
		},
		{
			name: "consent bypass flag",
			args: []string{"https://github.com/example/project/pull/116", "--yes"},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := runControl(append([]string{"resume"}, testCase.args...))

			if !errors.Is(err, errUsage) {
				t.Fatalf("control resume returned %v; want a usage error", err)
			}
		})
	}
}

func TestControlRejectsRetiredWorkCommand(t *testing.T) {
	for _, args := range [][]string{
		{"work", "list"},
		{"work", "--help"},
		{"help", "work"},
	} {
		if _, err := runControl(args); !errors.Is(err, errUsage) {
			t.Errorf("ompi control %v returned %v; want a usage error", args, err)
		}
	}
}

func TestControlRejectsRetiredAndUnsupportedRestartFlags(t *testing.T) {
	for _, option := range []string{"--no-wait", "--no-wait=false", "--now"} {
		if _, err := runControl([]string{"restart", "all", option}); !errors.Is(err, errUsage) {
			t.Errorf("ompi control restart all %s returned %v; want a usage error", option, err)
		}
	}
}

func TestNativeRestartInsideVerifiedLaunchReturnsAcceptance(t *testing.T) {
	scope := protocol.Scope{ID: "managed-scope"}
	instanceID := strings.Repeat("a", 32)
	token := strings.Repeat("b", 32)
	record := protocol.Record{
		InstanceID:      instanceID,
		Scope:           scope.ID,
		PID:             42,
		LauncherManaged: true,
	}
	directory, err := os.MkdirTemp("", "ompi-self-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	t.Setenv("OMP_INSTANCE_CONTROL_LAUNCH_DIR", directory)
	t.Setenv("OMP_INSTANCE_CONTROL_LAUNCH_TOKEN", token)
	// Older launch manifests contain no emergency endpoint ID.
	if err := linux.WritePrivateJSON(filepath.Join(directory, "launch.json"), map[string]any{
		"version": protocol.Version,
		"token":   token,
		"scope":   scope,
	}); err != nil {
		t.Fatal(err)
	}
	if err := linux.WritePrivateJSON(filepath.Join(directory, "registration-"+instanceID+".json"), map[string]any{
		"version":    protocol.Version,
		"token":      token,
		"scope":      scope.ID,
		"instanceId": instanceID,
		"pid":        record.PID,
	}); err != nil {
		t.Fatal(err)
	}

	for _, scenario := range []struct {
		isEmergency bool
		action      string
	}{
		{action: "restart-wrapper"},
		{isEmergency: true, action: "restart-now"},
	} {
		t.Run(scenario.action, func(t *testing.T) {
			transport := &selfRestartTransport{record: record, action: scenario.action}
			code, err := runRestart(transport, scope, restartSelection{
				instanceID:  instanceID,
				isEmergency: scenario.isEmergency,
			}, true)
			if err != nil || code != 0 || transport.requested != scenario.action {
				t.Fatalf("inside launch, %s returned code %d, error %v, last request %q", scenario.action, code, err, transport.requested)
			}
		})
	}
}

type selfRestartTransport struct {
	record    protocol.Record
	action    string
	requested string
}

func (transport *selfRestartTransport) ReadRecords() ([]protocol.Record, error) {
	return []protocol.Record{transport.record}, nil
}

func (transport *selfRestartTransport) Request(_ context.Context, _ protocol.Record, request protocol.Request) (protocol.Response, error) {
	transport.requested = request.Action
	if request.Action != transport.action {
		return protocol.Response{}, fmt.Errorf("unexpected request %q", request.Action)
	}
	return protocol.Response{
		OK: true,
		Data: &protocol.Data{
			State:       "accepted",
			OperationID: &request.RequestID,
		},
	}, nil
}
