package linux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const testPRResumeURL = "https://github.com/example/project/pull/116"
const testPRSessionID = "019abcde-0192-7410-af2d-44ea96a1ba04"
const testPRSessionTitle = "Implement PR lookup"
const testPRSessionJSON = `{"sessionId":"` + testPRSessionID + `","title":"` + testPRSessionTitle + `"}`

func TestPRResumeUsesUniqueTitleWithoutLaunchingInteractiveOMP(t *testing.T) {
	setPRResumeTerminal(t, false)
	adapter := preparePRLookup(t, "work", "")
	scope, err := protocol.GetScope("work", "")
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(filepath.Dir(filepath.Dir(adapter)), "linux", "find-pr-session-title.js")
	node := "#!/bin/sh\n" +
		"test \"$#\" -eq 4 && test \"$1\" = " + shellQuote(helper) +
		" && test \"$2\" = " + shellQuote(scope.AgentDir) +
		" && test \"$3\" = " + shellQuote(scope.ID) +
		" && test \"$4\" = " + shellQuote(testPRResumeURL) + " || exit 9\n" +
		"printf '%s\\n' " + shellQuote(testPRSessionJSON) + "\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(filepath.Dir(adapter)), "node"), []byte(node), 0700); err != nil {
		t.Fatal(err)
	}

	session, err := FindPullRequestSession(testPRResumeURL, "work", adapter)

	if err != nil || session.SessionID != testPRSessionID || session.Title != testPRSessionTitle {
		t.Fatalf("lookup returned %+v, err=%v; want ID %q and title %q", session, err, testPRSessionID, testPRSessionTitle)
	}
}

func TestPRResumeRequiresTerminalWhenTitleLookupIsUnavailable(t *testing.T) {
	setPRResumeTerminal(t, false)
	adapter := preparePRLookup(t, "", "")

	session, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if session != (PRSession{}) || err == nil || !strings.Contains(err.Error(), "requires an interactive terminal") {
		t.Fatalf("lookup returned %+v, err=%v; want a terminal requirement", session, err)
	}
}

func TestPRResumeStartsEphemeralOMPWithSelectedProfileAndReadsPrivateResult(t *testing.T) {
	setPRResumeTerminal(t, true)
	adapter := preparePRLookup(t, "inherited", "cat > \"$root/received-input\"\nprintf 'lookup output\\n'\nprintf 'lookup diagnostic\\n' >&2\n"+
		"printf '%s\\n' "+shellQuote(testPRSessionJSON)+" > \"$OMPI_PR_RESUME_RESULT\"\n")
	root := filepath.Dir(filepath.Dir(adapter))
	t.Chdir(root)
	t.Setenv(ompConfigFilesEnv, "model.yml")
	t.Setenv("PI_AUTO_QA", "true")
	scope, err := protocol.GetScope("", "")
	if err != nil {
		t.Fatal(err)
	}
	capturePRLookupTerminal(t, root, "my choice")

	session, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if err != nil || session.SessionID != testPRSessionID || session.Title != testPRSessionTitle {
		t.Fatalf("lookup returned %+v, err=%v; want ID %q and title %q", session, err, testPRSessionID, testPRSessionTitle)
	}
	assertPRLookupFile(t, root, "profile-dir", scope.AgentDir+"\n")
	assertPRLookupFile(t, root, "target-url", testPRResumeURL+"\n")
	assertPRLookupFile(t, root, "auto-qa", "false\n")
	assertPRLookupFile(t, root, "received-input", "my choice")
	assertPRLookupFile(t, root, "stdout", "lookup output\n")
	assertPRLookupFile(t, root, "stderr", "lookup diagnostic\n")
	argv, err := os.ReadFile(filepath.Join(root, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(argv), "\n"), "\n")
	for _, arg := range []string{
		"--profile=inherited",
		"--config=" + filepath.Join(root, "model.yml"),
		"--no-session",
		"--no-extensions",
		"--extension=" + filepath.Join(root, "linux", "pr-resume-prompt.js"),
		"--tools=search_pr_sessions,inspect_pr_session,resume_found_session",
	} {
		if !strings.Contains("\n"+string(argv), "\n"+arg+"\n") {
			t.Errorf("interactive lookup argv missing %q: %q", arg, argv)
		}
	}
	if !strings.Contains(lines[len(lines)-1], testPRResumeURL) {
		t.Errorf("interactive startup message did not name target %q", testPRResumeURL)
	}
	lookupDirectory, err := os.ReadFile(filepath.Join(root, "lookup-cwd"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(strings.TrimSuffix(string(lookupDirectory), "\n")); !os.IsNotExist(err) {
		t.Errorf("temporary lookup directory was not removed: %v", err)
	}
}

func TestPRResumeCancelsWhenInteractiveOMPClosesWithoutResult(t *testing.T) {
	setPRResumeTerminal(t, true)
	adapter := preparePRLookup(t, "", "")

	session, err := FindPullRequestSession(testPRResumeURL, "", adapter)

	if err != nil || session != (PRSession{}) {
		t.Fatalf("lookup returned %+v, err=%v; want clean cancellation without a conversation", session, err)
	}
}

func TestPRResumeRejectsInvalidOrUncommittedInteractiveHandoffs(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		lookup    string
		wantError string
	}{
		{
			name:      "UUID prefix",
			lookup:    `printf '%s\n' '{"sessionId":"019abcde","title":null}' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "exact saved session ID",
		},
		{
			name:      "bare UUID",
			lookup:    `printf '%s\n' '` + testPRSessionID + `' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "session ID and title",
		},
		{
			name:      "two results",
			lookup:    `printf '%s\n%s\n' '` + testPRSessionJSON + `' '` + testPRSessionJSON + `' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "session ID and title",
		},
		{
			name:      "non-string title",
			lookup:    `printf '%s\n' '{"sessionId":"` + testPRSessionID + `","title":23}' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "saved title or null",
		},
		{
			name:      "oversize result",
			lookup:    `printf '%s\n' '{"sessionId":"` + testPRSessionID + `","title":"` + strings.Repeat("a", maxPRResultBytes) + `"}' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "exceeds its size limit",
		},
		{
			name:      "not private",
			lookup:    `umask 022; printf '%s\n' '` + testPRSessionJSON + `' > "$OMPI_PR_RESUME_RESULT"`,
			wantError: "private regular file",
		},
		{
			name:      "symlink",
			lookup:    `ln -s /dev/null "$OMPI_PR_RESUME_RESULT"`,
			wantError: "open PR lookup result",
		},
		{
			name:      "valid result before failed exit",
			lookup:    `printf '%s\n' '` + testPRSessionJSON + `' > "$OMPI_PR_RESUME_RESULT"; exit 17`,
			wantError: "exited with status 17",
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			setPRResumeTerminal(t, true)
			adapter := preparePRLookup(t, "", scenario.lookup+"\n")

			session, err := FindPullRequestSession(testPRResumeURL, "", adapter)

			if session != (PRSession{}) || err == nil || !strings.Contains(err.Error(), scenario.wantError) {
				t.Fatalf("lookup returned %+v, err=%v; want no conversation and %q", session, err, scenario.wantError)
			}
		})
	}
}

func preparePRLookup(t *testing.T, inheritedProfile, lookup string) string {
	t.Helper()
	root := t.TempDir()
	systemPath := os.Getenv("PATH")
	t.Setenv("PATH", root)
	t.Setenv("TMPDIR", root)
	t.Setenv("PI_CONFIG_DIR", filepath.Join(root, "config"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("OMP_PROFILE", inheritedProfile)
	t.Setenv("PI_PROFILE", "")
	omp := filepath.Join(root, "omp-test")
	t.Setenv(ompExecutableEnv, omp)

	fake := "#!/bin/sh\nPATH=" + shellQuote(systemPath) + "\n" +
		"root=" + shellQuote(root) + "\n" +
		`printf '%s\n' "$@" > "$root/argv"
printf '%s\n' "$OMPI_PR_RESUME_PROFILE_DIR" > "$root/profile-dir"
printf '%s\n' "$OMPI_PR_RESUME_URL" > "$root/target-url"
printf '%s\n' "$PI_AUTO_QA" > "$root/auto-qa"
pwd > "$root/lookup-cwd"
test "$(stat -c %a .)" = 700 || exit 91
test "${OMPI_PR_RESUME_RESULT%/*}" = "$PWD" || exit 92
test ! -e "$OMPI_PR_RESUME_RESULT" || exit 93
umask 077
` + lookup
	if err := os.WriteFile(omp, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	extension := filepath.Join(root, "linux", "pr-resume-prompt.js")
	if err := os.Mkdir(filepath.Dir(extension), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extension, nil, 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "omp", "index.js")
}

func assertPRLookupFile(t *testing.T, directory, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, err=%v; want %q", name, got, err, want)
	}
}

func setPRResumeTerminal(t *testing.T, isTerminal bool) {
	t.Helper()
	originalInput, originalOutput := stdinIsTerminal, stdoutIsTerminal
	stdinIsTerminal, stdoutIsTerminal = func() bool { return isTerminal }, func() bool { return isTerminal }
	t.Cleanup(func() { stdinIsTerminal, stdoutIsTerminal = originalInput, originalOutput })
}

func capturePRLookupTerminal(t *testing.T, directory, input string) {
	t.Helper()
	stdinPath := filepath.Join(directory, "stdin")
	if err := os.WriteFile(stdinPath, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	stdin, err := os.Open(stdinPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close() })
	stdout, err := os.Create(filepath.Join(directory, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdout.Close() })
	stderr, err := os.Create(filepath.Join(directory, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stderr.Close() })
	originalIn, originalOut, originalErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr
	t.Cleanup(func() { os.Stdin, os.Stdout, os.Stderr = originalIn, originalOut, originalErr })
}
