package linux

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

func TestRestartArgumentsDropsStartupSourcesAndNormalizesPaths(t *testing.T) {
	initial := filepath.Join(t.TempDir(), "initial")
	selected := filepath.Join(initial, "project")
	args := []string{
		"--profile", "first", "--profile=second", "--cwd", "project",
		"--config", "settings.json", "--extension=./extensions/custom.js",
		"--session-dir", "sessions", "--system-prompt-template", "prompts/base.txt",
		"--resume", "old-session", "--continue", "--fork", "fork-id", "--goal", "initial goal",
		"first prompt", "--", "literal prompt",
	}
	got, profile, cwd, err := restartArguments(args, initial, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--profile", "first", "--profile=second",
		"--config", filepath.Join(selected, "settings.json"),
		"--extension=" + filepath.Join(selected, "extensions/custom.js"),
		"--session-dir", filepath.Join(selected, "sessions"),
		"--system-prompt-template", filepath.Join(selected, "prompts/base.txt"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restart argv mismatch\n got: %#v\nwant: %#v", got, want)
	}
	if profile != "second" || cwd != selected {
		t.Fatalf("scope capture profile=%q cwd=%q", profile, cwd)
	}
}

func TestRestartArgumentsDropsNativeRestoreSources(t *testing.T) {
	for _, restore := range [][]string{
		{"--restore"},
		{"--restore=session"},
		{"--restore", "session"},
		{"--session", "session", "--restore"},
		{"--restore", "--resume=session"},
		{"-r", "session", "--restore"},
	} {
		t.Run(strings.Join(restore, " "), func(t *testing.T) {
			var builtinFlags []string
			args := append(restore, "--no-tools", "--system-prompt=--restore", "--custom=--restore")
			got, _, _, err := restartArguments(args, "/initial", &builtinFlags)
			want := []string{"--no-tools", "--system-prompt=--restore", "--custom=--restore"}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("restart argv = %#v, want %#v; err=%v", got, want, err)
			}
			if !contains(builtinFlags, "restore") {
				t.Fatalf("native restore missing from the extension collision guard: %#v", builtinFlags)
			}
		})
	}
}

func TestRestartArgumentsDoesNotTreatAliasAsProfile(t *testing.T) {
	_, profile, _, err := restartArguments([]string{"--alias", "command"}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if profile != "" {
		t.Fatalf("command alias was mistaken for a profile: %q", profile)
	}
}

func TestRestartArgumentsConservativelyRejectsUnknownStringArity(t *testing.T) {
	_, _, _, err := restartArguments([]string{"--custom-flag", "startup prompt"}, t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), "--custom-flag") || !strings.Contains(err.Error(), "--custom=value") {
		t.Fatalf("expected explicit ambiguity explanation, got %v", err)
	}
	got, _, _, err := restartArguments([]string{"--custom-flag=value", "--no-tools", "prompt"}, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"--custom-flag=value", "--no-tools"}) {
		t.Fatalf("unexpected safe restart args: %#v", got)
	}
}

func TestNonInteractiveAndSubcommandArgumentsBypassLauncher(t *testing.T) {
	for _, args := range [][]string{
		{"--help"},
		{"--version"},
		{"-p", "startup prompt"},
		{"--mode", "json"},
		{"models", "list"},
		{"help"},
		{"--profile", "work", "update"},
	} {
		if isInteractiveLaunch(args) {
			t.Errorf("expected passthrough classification for %#v", args)
		}
	}
}

func TestRestartArgumentsKeepsInlineFlagLookingValuesLiteral(t *testing.T) {
	args := []string{"--system-prompt=--config", "--model", "MODEL"}
	got, _, _, err := restartArguments(args, "/initial", nil)
	if err != nil || !reflect.DeepEqual(got, args) {
		t.Fatalf("restart reinterpreted a literal flag value: got=%#v err=%v", got, err)
	}
}

func TestRestartArgumentsRejectsIncompleteRetainedStringOptions(t *testing.T) {
	for _, option := range []string{"--system-prompt", "--config", "--model", "--plan"} {
		t.Run(option, func(t *testing.T) {
			_, _, _, err := restartArguments([]string{option}, t.TempDir(), nil)
			if err == nil {
				t.Fatal("incomplete string option could consume an injected restart argument")
			}
		})
	}
}

func TestRestartArgumentsPreservesExplicitEmptyPlanValue(t *testing.T) {
	got, _, _, err := restartArguments([]string{"--plan", ""}, t.TempDir(), nil)
	if err != nil || !reflect.DeepEqual(got, []string{"--plan", ""}) {
		t.Fatalf("empty plan value became a bare option: got=%#v err=%v", got, err)
	}
}

func TestRestartArgumentsRejectsAmbiguousFlagLookingSpacedValues(t *testing.T) {
	for _, option := range []string{"--system-prompt", "--config", "--model", "--plan"} {
		_, _, _, err := restartArguments([]string{option, "--no-tools"}, t.TempDir(), nil)
		if err == nil {
			t.Errorf("flag-looking value for %s could hide an unused extension registration", option)
		}
	}
}

func TestRestartRejectionStillResolvesFirstLaunchOptions(t *testing.T) {
	var builtinFlags []string
	_, profile, cwd, err := restartArguments([]string{
		"--system-prompt", "--config", "--trusted-extension", "/custom.js",
		"--profile", "work", "--cwd", "/project",
	}, "/initial", &builtinFlags)
	if err == nil || profile != "work" || cwd != "/project" || !contains(builtinFlags, "trusted-extension") {
		t.Fatalf("restart rejection truncated original launch metadata: profile=%q cwd=%q flags=%#v err=%v", profile, cwd, builtinFlags, err)
	}
}

func TestReservedCommandsRetainProfileBootstrapRouting(t *testing.T) {
	for _, args := range [][]string{
		{"--profile", "default", "marketplace", "add", "example"},
		{"marketplace", "--profile=default", "add", "example"},
		{"list", "--profile", "default"},
	} {
		if !isReservedCommand(args) {
			t.Errorf("reserved invocation could become an initial prompt: %#v", args)
		}
	}
	for _, args := range [][]string{
		{"--", "--profile", "default", "marketplace", "add", "example"},
		{"--system-prompt", "--profile", "marketplace", "add", "example"},
	} {
		if isReservedCommand(args) {
			t.Errorf("literal profile token changed routing: %#v", args)
		}
	}
}

func TestHandoffIdentifierUsesProtocolUTF16Boundary(t *testing.T) {
	handoff := handoffRecord{
		Version: 1, OperationID: strings.Repeat("é", 65),
		InstanceID: strings.Repeat("a", 32), SessionFile: "/session.jsonl", CWD: "/project",
	}
	if err := validateHandoff(handoff); err != nil {
		t.Fatalf("protocol-valid handoff ID was rejected: %v", err)
	}
	handoff.OperationID = strings.Repeat("😀", 65)
	if err := validateHandoff(handoff); err == nil {
		t.Fatal("handoff exceeded the protocol UTF-16 boundary")
	}
}
func TestHandoffNativeTargetRequiresAutomaticWrapperRestart(t *testing.T) {
	handoff := handoffRecord{
		Version: 1, OperationID: "automatic",
		InstanceID: strings.Repeat("a", 32), SessionFile: "/session.jsonl", CWD: "/project",
		RestartWrapper: true,
		NativeTarget:   &protocol.NativeTarget{Device: "8", Inode: "19", Size: "20", ModifiedNs: "-1"},
	}
	if err := validateHandoff(handoff); err != nil {
		t.Fatalf("valid automatic native target was rejected: %v", err)
	}
	handoff.RestartWrapper = false
	if err := validateHandoff(handoff); err == nil {
		t.Fatal("manual restart handoff accepted an automatic native target")
	}
	handoff.RestartWrapper = true
	handoff.NativeTarget.Inode = "019"
	if err := validateHandoff(handoff); err == nil {
		t.Fatal("handoff accepted a non-canonical native target")
	}
}

type fakeInvocation struct {
	Args       []string       `json:"args"`
	CWD        string         `json:"cwd"`
	Token      string         `json:"token"`
	Launch     map[string]any `json:"launch"`
	CallNumber int            `json:"callNumber"`
}

func TestFakeOMPChild(t *testing.T) {
	if os.Getenv("OMPI_TEST_CHILD") != "1" {
		t.Skip("helper process only")
	}
	logPath := os.Getenv("OMPI_TEST_LOG")
	callPath := os.Getenv("OMPI_TEST_CALLS")
	callNumber := 0
	if bytes, err := os.ReadFile(callPath); err == nil {
		callNumber, _ = strconv.Atoi(strings.TrimSpace(string(bytes)))
	}
	callNumber++
	if err := os.WriteFile(callPath, []byte(strconv.Itoa(callNumber)), 0600); err != nil {
		t.Fatal(err)
	}
	args := os.Args
	for index, arg := range args {
		if arg == "--" {
			args = args[index+1:]
			break
		}
	}
	launchDir := os.Getenv(launchDirectoryEnv)
	launchBytes, err := os.ReadFile(filepath.Join(launchDir, "launch.json"))
	if err != nil {
		t.Fatal(err)
	}
	launch := make(map[string]any)
	if err := json.Unmarshal(launchBytes, &launch); err != nil {
		t.Fatal(err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	entry := fakeInvocation{Args: args, CWD: cwd, Token: os.Getenv(launchTokenEnv), Launch: launch, CallNumber: callNumber}
	encoded, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(file, string(encoded)); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if status := os.Getenv("OMPI_TEST_PR_RESUME_STATUS"); status != "" && callNumber == 1 {
		overlay := filepath.Join(launchDir, "pr-resume.yml")
		wantConfigFiles := os.Getenv("OMPI_TEST_PR_RESUME_INITIAL_CONFIG") + string(os.PathListSeparator) + overlay
		if got := os.Getenv("PI_CONFIG_FILES"); got != wantConfigFiles {
			t.Fatalf("first launch config files = %q; want %q", got, wantConfigFiles)
		}
		config, err := os.ReadFile(overlay)
		if err != nil || string(config) != "autoResume: false\n" {
			t.Fatalf("fresh launch overlay = %q, error = %v", config, err)
		}
		result := map[string]any{
			"version": 1,
			"token":   entry.Token,
			"status":  status,
			"message": "Host disposition",
		}
		if err := WritePrivateJSON(filepath.Join(launchDir, "pr-resume-result.json"), result); err != nil {
			t.Fatal(err)
		}
	}
	if initialConfig := os.Getenv("OMPI_TEST_PR_RESUME_INITIAL_CONFIG"); initialConfig != "" && callNumber > 1 {
		if got := os.Getenv("PI_CONFIG_FILES"); got != initialConfig {
			t.Fatalf("replacement replayed the launch overlay: %q", got)
		}
	}
	if os.Getenv("OMPI_TEST_REGISTER") == "1" {
		writeFakeRegistration(t, launch, entry.Token, callNumber)
	}
	if mode := os.Getenv("OMPI_TEST_RESTART_EXIT"); mode != "" {
		writeFakeRestartExitIntent(t, entry, launchDir, mode)
	}
	if os.Getenv("OMPI_TEST_CHECK_LOCK") == "1" && callNumber == 2 {
		restoreID, ok := launch["restoreId"].(string)
		if !ok || restoreID == "" {
			t.Fatal("replacement launch did not preserve its restore identity")
		}
		scopeFields, ok := launch["scope"].(map[string]any)
		if !ok {
			t.Fatal("replacement launch has no scope")
		}
		scope := protocol.Scope{
			ID: scopeFields["id"].(string), ConfigRoot: scopeFields["configRoot"].(string),
			Profile: scopeFields["profile"].(string), AgentDir: scopeFields["agentDir"].(string),
		}
		directories, err := ensureRestoreDirectories(scope)
		if err != nil {
			t.Fatal(err)
		}
		otherLock, err := lockRestoreSnapshot(directories, restoreID)
		if err == nil {
			_ = otherLock.Close()
			t.Fatal("restore lock was released across native wrapper exec")
		}
		if !strings.Contains(err.Error(), "already in progress") {
			t.Fatalf("replacement restore lock failed unexpectedly: %v", err)
		}
	}

	if os.Getenv("OMPI_TEST_BLOCK") == "1" {
		termination := make(chan os.Signal, 1)
		signal.Notify(termination, syscall.SIGTERM)
		defer signal.Stop(termination)
		if err := os.WriteFile(os.Getenv("OMPI_TEST_READY"), []byte("ready"), 0600); err != nil {
			t.Fatal(err)
		}
		<-termination
		return
	}
	if callNumber == 1 && os.Getenv("OMPI_TEST_HANDOFF") != "" {
		if replacement := os.Getenv("OMPI_TEST_WRAPPER_REPLACEMENT"); replacement != "" {
			if err := os.Rename(replacement, os.Getenv("OMPI_TEST_WRAPPER_PATH")); err != nil {
				t.Fatal(err)
			}
		}
		token := entry.Token
		if os.Getenv("OMPI_TEST_HANDOFF") == "invalid" {
			token = strings.Repeat("0", 32)
		}
		instanceID := fmt.Sprintf("%032x", callNumber)
		handoff := map[string]any{
			"version": 1, "token": token, "operationId": "operation-123",
			"instanceId":  instanceID,
			"sessionFile": os.Getenv("OMPI_TEST_SESSION"),
			"cwd":         os.Getenv("OMPI_TEST_CWD"),
		}
		if os.Getenv("OMPI_TEST_RESTART_WRAPPER") == "1" {
			handoff["restartWrapper"] = true
		}
		handoffBytes, _ := json.Marshal(handoff)
		if err := os.WriteFile(filepath.Join(launchDir, "handoff.json"), append(handoffBytes, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if mode := os.Getenv("OMPI_TEST_RESTART_DIAGNOSTICS"); mode != "" {
		fakeRestartDiagnostics(t, launchDir, launch["scope"].(map[string]any)["agentDir"].(string), callNumber, mode)
	}
	if exitCode := os.Getenv("OMPI_TEST_EXIT_CODE"); exitCode != "" {
		code, err := strconv.Atoi(exitCode)
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(code)
	}
}

func writeFakeRegistration(t *testing.T, launch map[string]any, token string, callNumber int) {
	t.Helper()
	launchScope, ok := launch["scope"].(map[string]any)
	if !ok {
		t.Fatal("fake launch record has no scope")
	}
	scopeID, ok := launchScope["id"].(string)
	if !ok {
		t.Fatal("fake launch record has no scope identity")
	}
	scope := protocol.Scope{ID: scopeID}
	transport, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	instanceID := fmt.Sprintf("%032x", callNumber)
	registration := launchRegistration{
		Version: protocol.Version, Token: token, Scope: scopeID, InstanceID: instanceID, PID: os.Getpid(),
	}
	registrationPath := filepath.Join(
		os.Getenv(launchDirectoryEnv),
		launchRegistrationPrefix+instanceID+launchRegistrationSuffix,
	)
	if err := WritePrivateJSON(registrationPath, registration); err != nil {
		t.Fatal(err)
	}

	file, err := socketPath(transport.directory, instanceID)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", file)
	if err != nil {
		t.Fatal(err)
	}
	listener.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	record := testRecord(scope, instanceID)
	if err := WritePrivateJSON(filepath.Join(transport.directory, instanceID+".json"), record); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchFakeOMPResumesWithCurrentCWDAndNoPromptReplay(t *testing.T) {
	root, err := os.MkdirTemp("", "l-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	cwd := filepath.Join(root, "handoff-cwd")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(session, []byte("session"), 0600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, session, cwd, "valid")
	t.Setenv("OMPI_TEST_REGISTER", "1")
	changeDirectory(t, root)
	code, err := Launch([]string{
		"--profile", "work", "--cwd", "project", "--config", "settings.json",
		"--system-prompt-template", "prompts/system.txt", "--resume", "old-session",
		"startup prompt", "--", "literal tail",
	}, filepath.Join(root, "adapter.js"), "test")
	if err != nil || code != 0 {
		t.Fatalf("Launch returned code=%d err=%v", code, err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 2 {
		t.Fatalf("expected two OMP launches, got %d", len(calls))
	}
	if !containsPair(calls[0].Args, "--config", "settings.json") || !contains(calls[0].Args, "startup prompt") || !contains(calls[0].Args, "literal tail") {
		t.Fatalf("first launch changed original arguments: %#v", calls[0].Args)
	}
	if calls[0].Launch["scope"].(map[string]any)["profile"] != "work" {
		t.Fatalf("launch scope did not preserve profile: %#v", calls[0].Launch)
	}
	if calls[0].Token == calls[1].Token || len(calls[0].Token) != 32 || len(calls[1].Token) != 32 {
		t.Fatalf("each OMP launch needs a fresh 32-hex token: %q %q", calls[0].Token, calls[1].Token)
	}
	second := calls[1].Args
	if contains(second, "startup prompt") || contains(second, "literal tail") || contains(second, "old-session") {
		t.Fatalf("restart replayed startup input: %#v", second)
	}
	if !containsPair(second, "--config", filepath.Join(root, "project", "settings.json")) || !containsPair(second, "--system-prompt-template", filepath.Join(root, "project", "prompts/system.txt")) {
		t.Fatalf("restart paths were not normalized against effective cwd: %#v", second)
	}
	if calls[1].CWD != cwd || !containsPair(second, "-r", session) || contains(second, "--cwd") {
		t.Fatalf("restart did not use the handoff process cwd/session: cwd=%q args=%#v", calls[1].CWD, second)
	}
	assertFakeRegistrationsRemoved(t, calls)
}

func TestLaunchRejectsInvalidHandoffWithoutSecondChild(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "handoff-cwd")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(session, []byte("session"), 0600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, session, cwd, "invalid")
	code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
	if err == nil || code != 1 {
		t.Fatalf("expected invalid handoff failure, got code=%d err=%v", code, err)
	}
	if calls := readInvocations(t, logPath); len(calls) != 1 {
		t.Fatalf("invalid handoff launched another child: %d calls", len(calls))
	}
}

func TestUnsafeRecoveryStoreDoesNotBlockOrdinaryLaunch(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	configRoot := filepath.Join(root, "config")
	if err := os.Mkdir(configRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(configRoot, 0770); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OMPI_TEST_EXIT_CODE", "23")

	code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
	if err != nil || code != 23 {
		t.Fatalf("unsafe recovery storage blocked standard OMP execution: code=%d err=%v", code, err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 1 {
		t.Fatalf("standard launch invoked %d children, want one", len(calls))
	}
	if restoreID := calls[0].Launch["restoreId"]; restoreID != "" {
		t.Fatalf("launch without a protected recovery store exposed a restorable slot: %v", restoreID)
	}
}

func TestLaunchCleansOwnedRegistrationAfterNonzeroChildExit(t *testing.T) {
	root, err := os.MkdirTemp("", "l-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	t.Setenv("OMPI_TEST_REGISTER", "1")
	t.Setenv("OMPI_TEST_EXIT_CODE", "23")

	code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
	if err != nil || code != 23 {
		t.Fatalf("Launch returned code=%d err=%v", code, err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 1 {
		t.Fatalf("expected one child launch, got %d", len(calls))
	}
	assertFakeRegistrationsRemoved(t, calls)
}

func TestLaunchForwardsSignalAndDoesNotRestart(t *testing.T) {
	root, err := os.MkdirTemp("", "l-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	readyPath := filepath.Join(root, "ready")
	t.Setenv("OMPI_TEST_REGISTER", "1")
	t.Setenv("OMPI_TEST_BLOCK", "1")
	t.Setenv("OMPI_TEST_READY", readyPath)
	type launchResult struct {
		code int
		err  error
	}
	done := make(chan launchResult, 1)
	go func() {
		code, err := Launch([]string{"--no-tools"}, filepath.Join(root, "adapter.js"), "test")
		done <- launchResult{code: code, err: err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake OMP did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	result := <-done
	if result.err != nil || result.code != 128+int(syscall.SIGTERM) {
		t.Fatalf("signal result code=%d err=%v", result.code, result.err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 1 {
		t.Fatalf("signal-triggered child exit was restarted: %d calls", len(calls))
	}
	assertFakeRegistrationsRemoved(t, calls)
}

func TestAmbiguousOptionDisablesRestartWithoutChangingFirstLaunch(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "handoff-cwd")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(session, []byte("session"), 0600); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, session, cwd, "valid")
	code, err := Launch([]string{"--custom-flag", "startup prompt"}, filepath.Join(root, "adapter.js"), "test")
	if err != nil || code != 0 {
		t.Fatalf("Launch returned code=%d err=%v", code, err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 1 || !containsPair(calls[0].Args, "--custom-flag", "startup prompt") {
		t.Fatalf("first launch changed ambiguous arguments or restarted: %#v", calls)
	}
	restartError, ok := calls[0].Launch["restartError"].(string)
	if !ok || !strings.Contains(restartError, "--custom-flag") || !strings.Contains(restartError, "--custom=value") {
		t.Fatalf("missing explicit restart limitation in launch record: %#v", calls[0].Launch)
	}
}

func assertFakeRegistrationsRemoved(t *testing.T, calls []fakeInvocation) {
	t.Helper()
	for _, call := range calls {
		scopeValue, ok := call.Launch["scope"].(map[string]any)
		if !ok {
			t.Fatal("fake launch record has no scope")
		}
		scopeID, ok := scopeValue["id"].(string)
		if !ok {
			t.Fatal("fake launch record has no scope identity")
		}
		transport, err := NewTransport(protocol.Scope{ID: scopeID})
		if err != nil {
			t.Fatal(err)
		}
		records, err := transport.ReadRecords()
		if err != nil {
			t.Fatal(err)
		}
		if len(records) != 0 {
			t.Fatalf("reaped child left instance records: %#v", records)
		}
		instanceID := fmt.Sprintf("%032x", call.CallNumber)
		file, err := socketPath(transport.directory, instanceID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(file); !os.IsNotExist(err) {
			t.Fatalf("reaped child left socket %s: %v", file, err)
		}
	}
}

func prepareFakeOMP(t *testing.T, root, logPath, session, cwd, handoff string) {
	t.Helper()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	originalInput, originalOutput := stdinIsTerminal, stdoutIsTerminal
	stdinIsTerminal, stdoutIsTerminal = func() bool { return true }, func() bool { return true }
	t.Cleanup(func() { stdinIsTerminal, stdoutIsTerminal = originalInput, originalOutput })
	t.Setenv("XDG_RUNTIME_DIR", root)
	t.Setenv("PI_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_PROFILE", "")
	t.Setenv("OMP_INSTANCE_CONTROL_OMP", filepath.Join(root, "fake-omp"))
	t.Setenv("OMPI_TEST_CHILD", "1")
	t.Setenv("OMPI_TEST_REGISTER", "0")
	t.Setenv("OMPI_TEST_EXIT_CODE", "")
	t.Setenv("OMPI_TEST_LOG", logPath)
	t.Setenv("OMPI_TEST_CALLS", filepath.Join(root, "calls"))
	t.Setenv("OMPI_TEST_HANDOFF", handoff)
	t.Setenv("OMPI_TEST_SESSION", session)
	t.Setenv("OMPI_TEST_PR_RESUME_STATUS", "")
	t.Setenv("OMPI_TEST_PR_RESUME_INITIAL_CONFIG", "")
	t.Setenv("OMPI_TEST_CWD", cwd)
	if err := os.WriteFile(filepath.Join(root, "adapter.js"), []byte(""), 0600); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nexec " + shellQuote(binary) + " -test.run=TestFakeOMPChild -- \"$@\"\n"
	fakeExecutable := filepath.Join(root, "fake-omp")
	if err := os.WriteFile(fakeExecutable, []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
}

func changeDirectory(t *testing.T, directory string) {
	t.Helper()
	original, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(directory); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(original); err != nil {
			t.Error(err)
		}
	})
}

func readInvocations(t *testing.T, path string) []fakeInvocation {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var calls []fakeInvocation
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var call fakeInvocation
		if err := json.Unmarshal(scanner.Bytes(), &call); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, call)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return calls
}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func containsPair(values []string, name, value string) bool {
	for index := 0; index+1 < len(values); index++ {
		if values[index] == name && values[index+1] == value {
			return true
		}
	}
	return false
}
