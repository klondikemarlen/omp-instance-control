package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/cli"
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

func TestControlResumeRejectsMissingOrInvalidTargets(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
	}{
		{
			name: "no target",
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
			name: "non-GitHub URL",
			args: []string{"https://example.com/example/project/pull/116"},
		},
		{
			name: "transcript path",
			args: []string{"./session.jsonl"},
		},
		{
			name: "option-like ID",
			args: []string{"--", "--help"},
		},
		{
			name: "multiple PR URLs",
			args: []string{"https://github.com/example/project/pull/116", "https://github.com/example/project/pull/117"},
		},
		{
			name: "ID and PR URL",
			args: []string{"019abcde", "https://github.com/example/project/pull/116"},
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

func TestControlResumePassesOnlyTheSessionIDAndOptionalProfileToNativeOMP(t *testing.T) {
	const id = "019abcde-0192-7410-af2d-44ea96a1ba04"
	const url = "https://github.com/Example/Project/pull/116"
	for _, testCase := range []struct {
		name       string
		args       []string
		nativeArgs []string
		lookup     bool
	}{
		{name: "full ID", args: []string{id}, nativeArgs: []string{"-r", id}},
		{name: "one-character ID prefix", args: []string{"0"}, nativeArgs: []string{"-r", "0"}},
		{name: "ID with profile", args: []string{id, "--profile", "work"}, nativeArgs: []string{"--profile", "work", "-r", id}},
		{name: "PR URL", args: []string{url}, nativeArgs: []string{"-r", id}, lookup: true},
		{name: "PR URL with profile", args: []string{"--profile=work", url}, nativeArgs: []string{"--profile", "work", "-r", id}, lookup: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Chdir(directory)
			t.Setenv("OMPI_USAGE", "0")
			t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("OMP_PROFILE", "inherited")
			t.Setenv("OMP_INSTANCE_CONTROL_OMP", filepath.Join(directory, "omp"))

			stdin, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			originalStdin := os.Stdin
			os.Stdin = stdin
			t.Cleanup(func() {
				os.Stdin = originalStdin
				_ = stdin.Close()
			})

			native := "#!/bin/sh\n{ pwd; printf '%s\\n' \"$@\"; } > launch\n"
			if err := os.WriteFile("omp", []byte(native), 0700); err != nil {
				t.Fatal(err)
			}
			// The finder returns a transcript path and directory that don't
			// exist. Native OMP, not the shell helper, resolves the ID.
			finder := `#!/bin/sh
printf '%s\n' "$4" > looked-up
printf '%s\n' '[{"sessionId":"` + id + `","sessionFile":"/missing/archive/session.jsonl","cwd":"/missing/worktree","evidence":"Created this pull request","updatedAt":"2026-12-03T23:42:01.123Z"}]'
`
			if err := os.WriteFile("node", []byte(finder), 0700); err != nil {
				t.Fatal(err)
			}

			code, err := runControl(append([]string{"resume"}, testCase.args...))

			if code != 0 || err != nil {
				t.Fatalf("control resume returned code=%d err=%v", code, err)
			}
			launch, err := os.ReadFile("launch")
			if err != nil {
				t.Fatal(err)
			}
			want := directory + "\n" + strings.Join(testCase.nativeArgs, "\n") + "\n"
			if string(launch) != want {
				t.Fatalf("native OMP working directory and argv = %q; want %q", launch, want)
			}
			lookedUp, err := os.ReadFile("looked-up")
			if testCase.lookup {
				const canonicalURL = "https://github.com/example/project/pull/116\n"
				if err != nil || string(lookedUp) != canonicalURL {
					t.Fatalf("finder called with %q; want %q (error: %v)", lookedUp, canonicalURL, err)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("direct resume invoked the PR finder: %q (error: %v)", lookedUp, err)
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

func TestNativeRestartJSONReportsExplicitExitAsCompleted(t *testing.T) {
	t.Setenv("OMP_INSTANCE_CONTROL_LAUNCH_DIR", "")
	scope := protocol.Scope{ID: "managed-scope"}
	record := protocol.Record{
		InstanceID:      strings.Repeat("a", 32),
		Scope:           scope.ID,
		PID:             42,
		LauncherManaged: true,
	}
	transport := &exitingRestartTransport{
		selfRestartTransport: selfRestartTransport{record: record, action: "restart-wrapper"},
	}
	output, err := os.CreateTemp(t.TempDir(), "stdout-")
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	originalStdout := os.Stdout
	defer func() { os.Stdout = originalStdout }()
	os.Stdout = output

	code, err := runRestart(transport, scope, restartSelection{instanceID: record.InstanceID}, true)
	if err != nil || code != 0 {
		t.Fatalf("explicit exit returned code %d, error %v", code, err)
	}
	contents, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	var rows []cli.Row
	if err := json.Unmarshal(contents, &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].InstanceID != record.InstanceID || rows[0].Status != "exited" ||
		rows[0].Error != "" || rows[0].ErrorCode != "" {
		t.Fatalf("expected a successful explicit exit for the original target, got %s", contents)
	}
}

type exitingRestartTransport struct {
	selfRestartTransport
	operationID string
	observed    bool
}

func (transport *exitingRestartTransport) ReadRecords() ([]protocol.Record, error) {
	if transport.observed {
		return nil, errors.New("explicit exit did not stop observation")
	}
	if transport.operationID != "" {
		transport.observed = true
		return nil, nil
	}
	return transport.selfRestartTransport.ReadRecords()
}

func (transport *exitingRestartTransport) Request(ctx context.Context, record protocol.Record, request protocol.Request) (protocol.Response, error) {
	response, err := transport.selfRestartTransport.Request(ctx, record, request)
	if err == nil {
		transport.operationID = request.RequestID
	}
	return response, err
}

func (transport *exitingRestartTransport) RestartExited(instanceID, operationID string) bool {
	return instanceID == transport.record.InstanceID && operationID == transport.operationID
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
