package linux

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

type prSessionCandidate struct {
	SessionID   string `json:"sessionId"`
	SessionFile string `json:"sessionFile"`
	CWD         string `json:"cwd"`
	Evidence    string `json:"evidence"`
	UpdatedAt   string `json:"updatedAt"`
}

var prSessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

// LaunchPullRequest resolves a saved conversation, checks known owners, then
// hands its path to OMP's native resume behavior.
func LaunchPullRequest(url, profile, extensionPath, nativeVersion string) (int, error) {
	if !stdinIsTerminal() || !stdoutIsTerminal() {
		return 1, errors.New("PR resume requires an interactive terminal")
	}
	requestCWD, err := os.Getwd()
	if err != nil {
		return 1, err
	}
	scope, err := protocol.GetScope(profile, requestCWD)
	if err != nil {
		return 1, err
	}
	if _, err := fmt.Fprintf(os.Stdout, "Searching saved PR conversations in profile %s…\n", scope.Profile); err != nil {
		return 1, err
	}
	candidates, err := findPRSessions(scope, url, extensionPath)
	if err != nil {
		return 1, err
	}
	target, err := choosePRSession(candidates, os.Stdin, os.Stdout)
	if err != nil {
		return 1, err
	}
	if err := requirePRSessionDirectory(target.CWD); err != nil {
		return 1, err
	}
	if err := requireNoPRResumeOwner(scope, target); err != nil {
		return 1, err
	}

	location, err := prepareResumeLocation(scope, requestCWD, target.CWD)
	if err != nil {
		return 1, err
	}
	if err := requireFreePRSessionLease(location, target.SessionID); err != nil {
		return 1, err
	}
	sessionID, found, err := readLegacySessionID(target.SessionFile)
	if err != nil {
		return 1, err
	}
	if !found || sessionID != target.SessionID {
		return 1, errors.New("the selected PR conversation changed on disk")
	}
	if err := requirePRSessionDirectory(target.CWD); err != nil {
		return 1, err
	}
	args := []string{"-r", target.SessionFile}
	return launchManaged(args, extensionPath, nativeVersion, "", nil, nil, location, false)
}

func prepareResumeLocation(scope protocol.Scope, requestCWD, targetCWD string) (*launchLocation, error) {
	home, configDir, err := scopeConfigEnvironment(scope.ConfigRoot)
	if err != nil {
		return nil, err
	}
	configFiles, err := resolveConfigOverlayPaths(os.Getenv(ompConfigFilesEnv), requestCWD)
	if err != nil {
		return nil, err
	}
	executable := upstreamOMPExecutable()
	if strings.ContainsRune(executable, filepath.Separator) {
		executable = absolutePath(requestCWD, executable)
	}
	executable, err = exec.LookPath(executable)
	if err != nil {
		return nil, fmt.Errorf("locate upstream OMP: %w", err)
	}
	updates := map[string]string{
		"HOME":            home,
		"OMP_PROFILE":     scope.Profile,
		"PI_PROFILE":      scope.Profile,
		"PI_CONFIG_DIR":   configDir,
		"PWD":             targetCWD,
		ompConfigFilesEnv: configFiles,
		ompExecutableEnv:  executable,
	}
	if scope.Profile == "default" {
		updates["PI_CODING_AGENT_DIR"] = scope.AgentDir
	}
	return &launchLocation{
		cwd: targetCWD, scope: scope, executable: executable,
		env: replaceEnvironment(os.Environ(), updates),
	}, nil
}

func requireFreePRSessionLease(location *launchLocation, sessionID string) error {
	command := exec.Command(location.executable, "session", "lease", "--json", "--", sessionID)
	command.Dir = location.cwd
	command.Env = location.env
	output, err := command.Output()
	if err != nil {
		return prResumeCommandError("check OMP session lease", err)
	}
	var leases struct {
		Held    []string `json:"held"`
		Unknown []string `json:"unknown"`
	}
	if err := json.Unmarshal(output, &leases); err != nil || leases.Held == nil || leases.Unknown == nil || len(leases.Unknown) != 0 {
		return errors.New("could not verify the selected PR conversation's OMP ownership lease")
	}
	if len(leases.Held) != 0 {
		return errors.New("the selected PR conversation has an active OMP owner; use its existing terminal")
	}
	return nil
}

func findPRSessions(scope protocol.Scope, url, extensionPath string) ([]prSessionCandidate, error) {
	if err := requireLaunchAdapter(extensionPath); err != nil {
		return nil, err
	}
	script := filepath.Join(filepath.Dir(extensionPath), "..", "linux", "find-pr-sessions.js")
	output, err := exec.Command("node", script, scope.AgentDir, scope.ID, url).Output()
	if err != nil {
		return nil, prResumeCommandError("PR conversation lookup failed", err)
	}
	var candidates []prSessionCandidate
	if err := json.Unmarshal(output, &candidates); err != nil || candidates == nil {
		return nil, errors.New("PR conversation lookup did not return a candidate list")
	}

	sessionsRoot := filepath.Join(scope.AgentDir, "sessions")
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if !prSessionIDPattern.MatchString(candidate.SessionID) ||
			!filepath.IsAbs(candidate.CWD) || filepath.Clean(candidate.CWD) != candidate.CWD ||
			!filepath.IsAbs(candidate.SessionFile) || filepath.Clean(candidate.SessionFile) != candidate.SessionFile ||
			filepath.Dir(filepath.Dir(candidate.SessionFile)) != sessionsRoot {
			return nil, errors.New("PR conversation lookup returned an invalid session identity")
		}
		switch candidate.Evidence {
		case "Created this pull request", "Session reported pushing changes to this pull request":
		default:
			return nil, errors.New("PR conversation lookup returned unknown evidence")
		}
		if _, err := time.Parse(time.RFC3339Nano, candidate.UpdatedAt); err != nil {
			return nil, errors.New("PR conversation lookup returned an invalid timestamp")
		}
		if seen[candidate.SessionID] {
			return nil, errors.New("PR conversation lookup returned an ambiguous session identity")
		}
		seen[candidate.SessionID] = true
	}
	return candidates, nil
}

func prResumeCommandError(operation string, err error) error {
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		diagnostic := strings.TrimSpace(string(exitError.Stderr))
		if diagnostic != "" {
			const maxDiagnostic = 512
			if len(diagnostic) > maxDiagnostic {
				diagnostic = diagnostic[:maxDiagnostic] + "…"
			}
			return fmt.Errorf("%s: %w: %q", operation, err, diagnostic)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func choosePRSession(candidates []prSessionCandidate, input io.Reader, output io.Writer) (prSessionCandidate, error) {
	if len(candidates) == 0 {
		return prSessionCandidate{}, errors.New("no saved conversation matched this pull request in the selected profile")
	}
	for index, candidate := range candidates {
		if _, err := fmt.Fprintf(output, "  %d. %s — %s\n     %s in %q\n", index+1, candidate.Evidence, candidate.UpdatedAt, candidate.SessionID, candidate.CWD); err != nil {
			return prSessionCandidate{}, err
		}
	}
	if _, err := fmt.Fprintln(output, "Native OMP resume may follow a continuation or fork instead of reopening the selected session."); err != nil {
		return prSessionCandidate{}, err
	}
	prompt := "Resume which conversation? Enter its number, or press Enter to cancel: "
	if len(candidates) == 1 {
		prompt = "Resume the selected conversation? [y/N] "
	}
	if _, err := fmt.Fprint(output, prompt); err != nil {
		return prSessionCandidate{}, err
	}
	line, err := bufio.NewReaderSize(input, 128).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return prSessionCandidate{}, fmt.Errorf("read PR resume choice: %w", err)
	}
	if err == nil {
		choice := strings.TrimSpace(string(line))
		if len(candidates) == 1 && strings.EqualFold(choice, "y") {
			return candidates[0], nil
		}
		if len(candidates) > 1 {
			number, err := strconv.Atoi(choice)
			if err == nil && number >= 1 && number <= len(candidates) {
				return candidates[number-1], nil
			}
		}
	}
	return prSessionCandidate{}, errors.New("PR resume cancelled; no conversation was opened")
}

func requirePRSessionDirectory(cwd string) error {
	canonical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return fmt.Errorf("resolve recorded PR conversation directory: %w", err)
	}
	if canonical != cwd {
		return fmt.Errorf("recorded PR conversation directory %q no longer resolves to itself", cwd)
	}
	if err := ensureWorkingDirectory(cwd); err != nil {
		return fmt.Errorf("open recorded PR conversation directory: %w", err)
	}
	return nil
}

// Managed registration covers the gap when a restarting OMP releases its lease.
func requireNoPRResumeOwner(scope protocol.Scope, target prSessionCandidate) error {
	transport, err := NewTransport(scope)
	if err != nil {
		return fmt.Errorf("check PR conversation ownership: %w", err)
	}
	records, err := transport.ReadRecords()
	if err != nil {
		return fmt.Errorf("check PR conversation ownership: %w", err)
	}
	for _, record := range records {
		if record.SessionID != target.SessionID && (record.SessionFile == nil || *record.SessionFile != target.SessionFile) {
			continue
		}
		if record.State == "restart-requested" || requireAbsentProcess(record.PID) != nil {
			return errors.New("the selected PR conversation has an active, restarting, or unverified ompi owner; use its existing terminal")
		}
	}
	return nil
}
