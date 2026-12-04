package linux

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const testPRResumeURL = "https://github.com/example/project/pull/116"
const testPRSessionID = "019abcde-0192-7410-af2d-44ea96a1ba04"

func TestFindPullRequestSessionReturnsSingleMatchWithoutTerminal(t *testing.T) {
	setPRResumeTerminal(t, false)
	target := testPRCandidate()
	adapter := prepareFakePRLookup(t, t.TempDir(), "work", []prSessionCandidate{target})

	id, err := FindPullRequestSession(testPRResumeURL, "work", adapter)

	if err != nil || id != target.SessionID {
		t.Fatalf("lookup returned %q, err=%v; want %q", id, err, target.SessionID)
	}
}

func TestFindPullRequestSessionDoesNotGuessWhenNoChoiceCanBeMade(t *testing.T) {
	target := testPRCandidate()
	other := target
	other.SessionID = "another-session"
	for _, scenario := range []struct {
		name       string
		candidates []prSessionCandidate
		wantError  string
	}{
		{name: "no match", candidates: []prSessionCandidate{}, wantError: "no saved conversation"},
		{name: "invalid lookup result", wantError: "lookup did not return a candidate list"},
		{name: "multiple matches without a terminal", candidates: []prSessionCandidate{target, other}, wantError: "use an interactive terminal"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			setPRResumeTerminal(t, false)
			adapter := prepareFakePRLookup(t, t.TempDir(), "", scenario.candidates)

			id, err := FindPullRequestSession(testPRResumeURL, "", adapter)

			if id != "" || err == nil || !strings.Contains(err.Error(), scenario.wantError) {
				t.Fatalf("lookup returned %q, err=%v; want no ID and error %q", id, err, scenario.wantError)
			}
		})
	}
}

func TestFindPullRequestSessionChoosesAmongMultipleMatches(t *testing.T) {
	setPRResumeTerminal(t, true)
	setPRResumeInput(t, "2\n")
	target := testPRCandidate()
	other := target
	other.SessionID = "another-session"
	adapter := prepareFakePRLookup(t, t.TempDir(), "", []prSessionCandidate{other, target})

	id, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if err != nil || id != target.SessionID {
		t.Fatalf("lookup returned %q, err=%v; want chosen ID %q", id, err, target.SessionID)
	}
}

func TestFindPullRequestSessionCanCancelWhenMultipleCandidatesMatch(t *testing.T) {
	setPRResumeTerminal(t, true)
	setPRResumeInput(t, "\n")
	target := testPRCandidate()
	other := target
	other.SessionID = "another-session"
	adapter := prepareFakePRLookup(t, t.TempDir(), "", []prSessionCandidate{other, target})

	id, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if id != "" || err == nil || !strings.Contains(err.Error(), "PR resume cancelled") {
		t.Fatalf("lookup returned %q, err=%v; want cancellation without an ID", id, err)
	}
}

func TestPRLookupReportsEscapedHelperError(t *testing.T) {
	root := t.TempDir()
	adapter := prepareFakePRLookup(t, root, "", nil)
	node := "#!/bin/sh\nprintf 'Cannot read saved sessions\\033[31m\\n' >&2\nexit 9\n"
	if err := os.WriteFile(filepath.Join(root, "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}

	id, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if id != "" || err == nil || !strings.Contains(err.Error(), `Cannot read saved sessions\x1b[31m`) || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("expected safe lookup diagnostic and no ID, got id=%q err=%v", id, err)
	}
}

func TestPRResumeChoiceShowsExactIDAndWorkEvidence(t *testing.T) {
	creator := testPRCandidate()
	related := prSessionCandidate{
		SessionID: "different-019abcde-0192-7410-af2d-44ea96a1ba04",
		CWD:       "/tmp/second-worktree",
		Evidence:  "Reviewed this pull request",
		UpdatedAt: "2026-12-02T08:42:01.123Z",
	}
	var output bytes.Buffer

	_, err := choosePRSession([]prSessionCandidate{creator, related}, strings.NewReader("2\n"), &output)

	if err != nil {
		t.Fatal(err)
	}
	for _, detail := range []string{creator.SessionID, related.SessionID, creator.Evidence, related.Evidence, related.CWD, related.UpdatedAt} {
		if !strings.Contains(output.String(), detail) {
			t.Fatalf("choice did not show %q: %s", detail, &output)
		}
	}
}

func testPRCandidate() prSessionCandidate {
	return prSessionCandidate{
		SessionID: testPRSessionID,
		CWD:       "/tmp/first-worktree",
		Evidence:  "Created this pull request",
		UpdatedAt: "2026-12-03T23:42:01.123Z",
	}
}

func prepareFakePRLookup(t *testing.T, root, profile string, candidates []prSessionCandidate) string {
	t.Helper()
	t.Setenv("PI_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_PROFILE", "")
	scope, err := protocol.GetScope(profile, "")
	if err != nil {
		t.Fatal(err)
	}
	adapter := filepath.Join(root, "omp", "index.js")
	output, err := json.Marshal(candidates)
	if err != nil {
		t.Fatal(err)
	}
	finder := filepath.Join(root, "linux", "find-pr-sessions.js")
	node := "#!/bin/sh\n" +
		"test \"$#\" -eq 5 && test \"$1\" = " + shellQuote(finder) +
		" && test \"$2\" = " + shellQuote(scope.AgentDir) +
		" && test \"$3\" = " + shellQuote(scope.ID) +
		" && test \"$4\" = " + shellQuote(testPRResumeURL) +
		" && test \"$5\" = " + shellQuote(scope.Profile) + " || exit 9\n" +
		"printf '%s\\n' " + shellQuote(string(output)) + "\n"
	if err := os.WriteFile(filepath.Join(root, "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	return adapter
}

func setPRResumeTerminal(t *testing.T, isTerminal bool) {
	t.Helper()
	originalInput, originalOutput := stdinIsTerminal, stdoutIsTerminal
	stdinIsTerminal, stdoutIsTerminal = func() bool { return isTerminal }, func() bool { return isTerminal }
	t.Cleanup(func() { stdinIsTerminal, stdoutIsTerminal = originalInput, originalOutput })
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
