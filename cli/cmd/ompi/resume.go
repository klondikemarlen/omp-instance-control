package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const resumeUsage = "ompi control resume SESSION_ID|PR_URL [--profile NAME]"

const resumeHelp = `Usage: ` + resumeUsage + `

Pass a session ID or ID prefix directly to native OMP resume.
A GitHub pull request URL can end with /pull/N or /pull/N/changes.
A unique saved PR title in the selected profile can resume directly. Otherwise,
an interactive OMP lookup searches saved conversations and asks if the choice
is unclear. Close the lookup to cancel without opening a saved conversation.
The chosen conversation opens through native OMP resume in the current
directory. OMP handles ownership, continuations, and forks as usual.
`

var resumeSessionIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$`)

func runResume(args []string) (int, error) {
	optionArgs, positionals := splitControlArguments(args)
	flags := flag.NewFlagSet("ompi control resume", flag.ContinueOnError)
	profile := flags.String("profile", "", "OMP profile")
	help := flags.Bool("help", false, "show command help")
	flags.BoolVar(help, "h", false, "show command help")
	if err := flags.Parse(optionArgs); err != nil {
		return 0, usageError(err.Error())
	}
	if *help {
		fmt.Print(resumeHelp)
		return 0, nil
	}
	if len(positionals) != 1 {
		return 0, usageError("use '" + resumeUsage + "'; exactly one session ID or GitHub pull request URL is required")
	}
	target := positionals[0]
	url, urlError := protocol.NormalizePullRequestURL(target)
	if urlError != nil && !resumeSessionIDPattern.MatchString(target) {
		return 0, usageError("expected a session ID or a GitHub pull request URL (https://github.com/OWNER/REPO/pull/N, optionally ending in /changes)")
	}

	recordCLIUsage("work.resume", protocol.Scope{}, *profile)
	executable, err := os.Executable()
	if err != nil {
		return 1, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return 1, err
	}
	extensionPath := resolveExtension(executable)
	sessionID := target
	if urlError == nil {
		session, err := linux.FindPullRequestSession(url, *profile, extensionPath)
		if err != nil {
			return 1, err
		}
		if session.SessionID == "" {
			fmt.Fprintln(os.Stderr, "PR resume cancelled; no conversation was opened.")
			return 0, nil
		}
		sessionID = session.SessionID
		fmt.Fprintln(os.Stderr, "Resuming "+prResumeLabel(session))
	}

	var nativeArgs []string
	if *profile != "" {
		nativeArgs = []string{"--profile", *profile, "-r", sessionID}
	} else {
		nativeArgs = []string{"-r", sessionID}
	}
	return linux.Launch(nativeArgs, extensionPath, version)
}

func prResumeLabel(session linux.PRSession) string {
	title := strings.TrimSpace(strings.Map(func(character rune) rune {
		if !unicode.IsGraphic(character) {
			return ' '
		}
		return character
	}, session.Title))
	if title == "" {
		return session.SessionID
	}
	return title
}
