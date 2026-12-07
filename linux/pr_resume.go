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
	"unicode"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

type prSessionCandidate struct {
	SessionID string    `json:"sessionId"`
	CWD       string    `json:"cwd"`
	Evidence  string    `json:"evidence"`
	Summary   string    `json:"summary"`
	UpdatedAt time.Time `json:"updatedAt"`
}

var prSessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$`)

// FindPullRequestSession looks up a PR conversation in the selected profile.
// It returns the session ID for ordinary native OMP resume.
func FindPullRequestSession(url, profile, extensionPath string) (string, error) {
	scope, err := protocol.GetScope(profile, "")
	if err != nil {
		return "", err
	}
	if stdoutIsTerminal() {
		target := strings.TrimPrefix(url, "https://github.com/")
		number := filepath.Base(target)
		repository := strings.TrimSuffix(target, "/pull/"+number)
		profileLabel := ""
		if scope.Profile != "default" {
			profileLabel = " in profile " + scope.Profile
		}
		fmt.Fprintf(os.Stderr, "Looking for saved conversations about %s#%s%s…\n", repository, number, profileLabel)
	}
	candidates, err := findPRSessions(scope, url, extensionPath)
	if err != nil {
		return "", err
	}
	switch len(candidates) {
	case 0:
		return "", errors.New("no saved conversation matched this pull request in the selected profile")
	case 1:
		return candidates[0].SessionID, nil
	default:
		if !stdinIsTerminal() || !stdoutIsTerminal() {
			return "", errors.New("multiple saved conversations matched this pull request; use an interactive terminal to choose one")
		}
		return choosePRSession(candidates, os.Stdin, os.Stdout)
	}
}

func findPRSessions(scope protocol.Scope, url, extensionPath string) ([]prSessionCandidate, error) {
	script := filepath.Join(filepath.Dir(extensionPath), "..", "linux", "find-pr-sessions.js")
	output, err := exec.Command("node", script, scope.AgentDir, scope.ID, url, scope.Profile).Output()
	if err != nil {
		return nil, prResumeCommandError("PR conversation lookup failed", err)
	}
	var candidates []prSessionCandidate
	if err := json.Unmarshal(output, &candidates); err != nil || candidates == nil {
		return nil, errors.New("PR conversation lookup did not return a candidate list")
	}

	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if !prSessionIDPattern.MatchString(candidate.SessionID) {
			return nil, errors.New("PR conversation lookup returned an invalid session identity")
		}
		switch candidate.Evidence {
		case "Created this pull request", "Reviewed this pull request", "Worked on this pull request":
		default:
			return nil, errors.New("PR conversation lookup returned unknown evidence")
		}
		if strings.TrimSpace(candidate.Summary) == "" {
			return nil, errors.New("PR conversation lookup returned an empty work summary")
		}
		if candidate.UpdatedAt.IsZero() {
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

func choosePRSession(candidates []prSessionCandidate, input io.Reader, output io.Writer) (string, error) {
	for index, candidate := range candidates {
		summary := plainPRLabel(candidate.Summary)
		updated := candidate.UpdatedAt.UTC().Format("Jan 2, 2006 15:04 UTC")
		if _, err := fmt.Fprintf(output, "  %d. %s\n     %s · Updated %s\n     %s in %q\n",
			index+1, summary, candidate.Evidence, updated, candidate.SessionID, candidate.CWD); err != nil {
			return "", err
		}
	}
	if _, err := fmt.Fprint(output, "Resume which conversation? Enter its number, or press Enter to cancel: "); err != nil {
		return "", err
	}
	line, err := bufio.NewReaderSize(input, 128).ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read PR resume choice: %w", err)
	}
	if err == nil {
		number, err := strconv.Atoi(strings.TrimSpace(string(line)))
		if err == nil && number >= 1 && number <= len(candidates) {
			return candidates[number-1].SessionID, nil
		}
	}
	return "", errors.New("PR resume cancelled; no conversation was opened")
}

func plainPRLabel(text string) string {
	return strings.Map(func(character rune) rune {
		if !unicode.IsPrint(character) {
			return ' '
		}
		return character
	}, text)
}
