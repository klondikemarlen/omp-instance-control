package linux

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const testPRResumeURL = "https://github.com/example/project/pull/116"
const testPRSessionID = "019abcde-0192-7410-af2d-44ea96a1ba04"

func TestLaunchPullRequestPassesSelectedPathToNativeResumeWithoutReplayingItOnRestart(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "invocations.jsonl")
	destination := filepath.Join(root, "worktree with spaces")
	if err := os.Mkdir(destination, 0700); err != nil {
		t.Fatal(err)
	}
	session := filepath.Join(root, "config", "profiles", "work", "agent", "sessions", "-worktree", "conversation with spaces.jsonl")
	target := testPRCandidate(session, destination)
	writePRTestSession(t, target)
	replacement := filepath.Join(root, "replacement.jsonl")
	if err := os.WriteFile(replacement, nil, 0600); err != nil {
		t.Fatal(err)
	}
	prepareFakeOMP(t, root, logPath, replacement, destination, "valid")
	changeDirectory(t, root)
	t.Setenv("HOME", "operator-home")
	t.Setenv("OMP_PROFILE", "other-profile")
	t.Setenv("PI_CONFIG_FILES", "operator.yml")
	t.Setenv("OMPI_TEST_CONFIG_FILES", filepath.Join(root, "operator.yml"))

	other := testPRCandidate(filepath.Join(filepath.Dir(session), "related.jsonl"), root)
	other.SessionID = "related-conversation-different-full-id"
	other.Evidence = "Session reported pushing changes to this pull request"
	adapter := prepareFakePRLookup(t, root, "work", []prSessionCandidate{other, target})
	setPRResumeInput(t, "2\n")
	code, err := LaunchPullRequest(testPRResumeURL, "work", adapter, "test")

	if err != nil || code != 0 {
		t.Fatalf("LaunchPullRequest returned code=%d err=%v", code, err)
	}
	calls := readInvocations(t, logPath)
	if len(calls) != 2 {
		t.Fatalf("expected initial child and subsequent restart, got %d launches", len(calls))
	}
	if want := []string{"-e", adapter, "-r", session}; !reflect.DeepEqual(calls[0].Args, want) {
		t.Fatalf("initial argv = %q; want %q", calls[0].Args, want)
	}
	if calls[0].CWD != destination || calls[1].CWD != destination {
		t.Fatalf("launch and restart should use %q, got %q and %q", destination, calls[0].CWD, calls[1].CWD)
	}
	if want := []string{"-e", adapter, "-r", replacement}; !reflect.DeepEqual(calls[1].Args, want) {
		t.Fatalf("replacement argv = %q; want %q", calls[1].Args, want)
	}
}

func TestPRLookupReportsEscapedHelperErrorWithoutStartingOMP(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	adapter := prepareFakePRLookup(t, root, "", []prSessionCandidate{})
	node := "#!/bin/sh\nprintf 'Cannot read saved sessions\\033[31m\\n' >&2\nexit 9\n"
	if err := os.WriteFile(filepath.Join(root, "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}

	code, err := LaunchPullRequest(testPRResumeURL, "", adapter, "test")

	if code == 0 || err == nil || !strings.Contains(err.Error(), `Cannot read saved sessions\x1b[31m`) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("expected safe lookup diagnostic, got code=%d err=%v", code, err)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("lookup failure unexpectedly started interactive OMP: %v", err)
	}
}

func TestLaunchPullRequestRefusesRedirectedOutputWithoutStartingOMP(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	stdoutIsTerminal = func() bool { return false }

	code, err := LaunchPullRequest(testPRResumeURL, "", filepath.Join(root, "adapter.js"), "test")

	if code == 0 || err == nil || !strings.Contains(err.Error(), "requires an interactive terminal") {
		t.Fatalf("expected a terminal refusal, got code=%d err=%v", code, err)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refusal unexpectedly invoked OMP: %v", err)
	}
}

func TestLaunchPullRequestRefusesHeldOrUncertainOMPLease(t *testing.T) {
	for _, scenario := range []struct {
		name, response, wantError string
	}{
		{"held", `{"held":["` + testPRSessionID + `"],"unknown":[]}`, "active OMP owner"},
		{"unknown", `{"held":[],"unknown":["` + testPRSessionID + `"]}`, "could not verify"},
		{"malformed", `{"held":[]}`, "could not verify"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			logPath := filepath.Join(root, "invocations.jsonl")
			prepareFakeOMP(t, root, logPath, "", "", "")
			target := testPRCandidate(filepath.Join(root, "config", "agent", "sessions", "-worktree", "conversation.jsonl"), root)
			writePRTestSession(t, target)
			adapter := prepareFakePRLookup(t, root, "", []prSessionCandidate{target})
			t.Setenv("OMPI_TEST_LEASE_RESULT", scenario.response)
			setPRResumeInput(t, "y\n")

			code, err := LaunchPullRequest(testPRResumeURL, "", adapter, "test")

			if code == 0 || err == nil || !strings.Contains(err.Error(), scenario.wantError) {
				t.Fatalf("expected refusal %q, got code=%d err=%v", scenario.wantError, code, err)
			}
			if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("refusal unexpectedly started interactive OMP: %v", err)
			}
		})
	}
}

func TestLaunchPullRequestRefusesExistingManagedOwnerBeforeStartingOMP(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "invocations.jsonl")
	prepareFakeOMP(t, root, logPath, "", "", "")
	scope, err := protocol.GetScope("work", root)
	if err != nil {
		t.Fatal(err)
	}
	target := testPRCandidate(filepath.Join(scope.AgentDir, "sessions", "-worktree", "conversation.jsonl"), root)
	transport, err := NewTransport(scope)
	if err != nil {
		t.Fatal(err)
	}
	owner := protocol.Record{
		Version: protocol.Version, Scope: scope.ID, InstanceID: strings.Repeat("a", 32),
		PID: os.Getpid(), CWD: root, SessionID: target.SessionID, SessionFile: &target.SessionFile,
		LauncherManaged: true, State: "running",
	}
	if err := WritePrivateJSON(filepath.Join(transport.directory, owner.InstanceID+".json"), owner); err != nil {
		t.Fatal(err)
	}
	adapter := prepareFakePRLookup(t, root, "work", []prSessionCandidate{target})
	setPRResumeInput(t, "y\n")

	code, err := LaunchPullRequest(testPRResumeURL, "work", adapter, "test")

	if code == 0 || err == nil || !strings.Contains(err.Error(), "use its existing terminal") {
		t.Fatalf("expected active owner refusal, got code=%d err=%v", code, err)
	}
	if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refusal unexpectedly invoked OMP: %v", err)
	}
}

func TestLaunchPullRequestDoesNotStartOMPWithoutApprovedAvailableTarget(t *testing.T) {
	for _, scenario := range []struct {
		name, input, wantError string
		candidate              bool
		directory              bool
		invalidLookup          bool
	}{
		{name: "no match", wantError: "no saved conversation"},
		{name: "invalid lookup", invalidLookup: true, wantError: "lookup did not return a candidate list"},
		{name: "cancelled", input: "\n", candidate: true, directory: true, wantError: "PR resume cancelled"},
		{name: "missing directory", input: "y\n", candidate: true, wantError: "resolve recorded PR conversation directory"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root := t.TempDir()
			logPath := filepath.Join(root, "invocations.jsonl")
			prepareFakeOMP(t, root, logPath, "", "", "")
			destination := filepath.Join(root, "worktree")
			if scenario.directory {
				if err := os.Mkdir(destination, 0700); err != nil {
					t.Fatal(err)
				}
			}
			candidates := []prSessionCandidate{}
			if scenario.candidate {
				session := filepath.Join(root, "config", "agent", "sessions", "-worktree", "conversation.jsonl")
				candidates = append(candidates, testPRCandidate(session, destination))
			}
			if scenario.invalidLookup {
				candidates = nil // The finder must return [], not null, for no matches.
			}
			adapter := prepareFakePRLookup(t, root, "", candidates)
			setPRResumeInput(t, scenario.input)

			code, err := LaunchPullRequest(testPRResumeURL, "", adapter, "test")

			if code == 0 || err == nil || !strings.Contains(err.Error(), scenario.wantError) {
				t.Fatalf("expected refusal %q, got code=%d err=%v", scenario.wantError, code, err)
			}
			if _, err := os.Stat(logPath); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("refusal unexpectedly invoked OMP: %v", err)
			}
		})
	}
}

func TestPRResumeChoiceShowsExactIDAndWorkEvidence(t *testing.T) {
	creator := testPRCandidate("unused", "/tmp/first-worktree")
	related := testPRCandidate("unused", "/tmp/second-worktree")
	related.SessionID = "different-019abcde-0192-7410-af2d-44ea96a1ba04"
	related.Evidence = "Session reported pushing changes to this pull request"
	var output bytes.Buffer

	selected, err := choosePRSession([]prSessionCandidate{creator, related}, strings.NewReader("2\n"), &output)

	if err != nil || selected != related {
		t.Fatalf("selected %+v, err=%v; want %+v", selected, err, related)
	}
	for _, detail := range []string{creator.SessionID, related.SessionID, creator.Evidence, related.Evidence, related.CWD} {
		if !strings.Contains(output.String(), detail) {
			t.Fatalf("choice did not show %q: %s", detail, &output)
		}
	}
}

func testPRCandidate(session, cwd string) prSessionCandidate {
	return prSessionCandidate{
		SessionID:   testPRSessionID,
		SessionFile: session,
		CWD:         cwd,
		Evidence:    "Created this pull request",
		UpdatedAt:   "2026-12-03T23:42:01.123Z",
	}
}

func prepareFakePRLookup(t *testing.T, root, profile string, candidates []prSessionCandidate) string {
	t.Helper()
	scope, err := protocol.GetScope(profile, "")
	if err != nil {
		t.Fatal(err)
	}
	adapter := filepath.Join(root, "omp", "index.js")
	if err := os.Mkdir(filepath.Dir(adapter), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adapter, nil, 0600); err != nil {
		t.Fatal(err)
	}
	output, err := json.Marshal(candidates)
	if err != nil {
		t.Fatal(err)
	}
	finder := filepath.Join(root, "linux", "find-pr-sessions.js")
	node := "#!/bin/sh\n" +
		"test \"$#\" -eq 4 && test \"$1\" = " + shellQuote(finder) +
		" && test \"$2\" = " + shellQuote(scope.AgentDir) +
		" && test \"$3\" = " + shellQuote(scope.ID) +
		" && test \"$4\" = " + shellQuote(testPRResumeURL) + " || exit 9\n" +
		"printf '%s\\n' " + shellQuote(string(output)) + "\n"
	if err := os.WriteFile(filepath.Join(root, "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("OMPI_TEST_LAUNCH_SCOPE", scope.ID)
	return adapter
}

func setPRResumeInput(t *testing.T, choice string) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.WriteString(choice); err != nil {
		reader.Close()
		writer.Close()
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		reader.Close()
		t.Fatal(err)
	}
	original := os.Stdin
	os.Stdin = reader
	t.Cleanup(func() {
		os.Stdin = original
		reader.Close()
	})
}

func writePRTestSession(t *testing.T, candidate prSessionCandidate) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(candidate.SessionFile), 0700); err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(map[string]string{"type": "session", "id": candidate.SessionID, "cwd": candidate.CWD})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(candidate.SessionFile, append(header, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}
