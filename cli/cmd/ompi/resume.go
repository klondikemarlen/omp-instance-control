package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const resumeUsage = "ompi control resume SESSION_ID|PR_URL [--profile NAME]"

const resumeHelp = `Usage: ` + resumeUsage + `

Pass a session ID or ID prefix directly to native OMP resume.
A GitHub pull request URL must be https://github.com/OWNER/REPO/pull/N.
For a PR URL, headless OMP uses the selected profile's configured model to
assess excerpts from saved conversations. If several match, choose or cancel.
Both inputs launch OMP in the current directory. OMP handles ownership,
continuations, and forks as usual.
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
		return 0, usageError("expected a session ID or a GitHub pull request URL (https://github.com/OWNER/REPO/pull/N)")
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
		sessionID, err = linux.FindPullRequestSession(url, *profile, extensionPath)
		if err != nil {
			return 1, err
		}
	}

	var nativeArgs []string
	if *profile != "" {
		nativeArgs = []string{"--profile", *profile, "-r", sessionID}
	} else {
		nativeArgs = []string{"-r", sessionID}
	}
	return linux.Launch(nativeArgs, extensionPath, version)
}
