package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/linux/group"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const restartUsage = "ompi control restart ID|all [now] [--profile NAME] [--json]"
const restartHelp = "Usage: " + restartUsage + `
  ` + launchIDHelp + `
  'all' requests restarts for reachable sessions and reports incomplete coverage.
  If membership cannot be checked before submission, 'all' targets only the
  selected profile's local sessions. Check list before retrying an unknown result.
  Without now, OMP settles active and queued work without sending a message,
  then replaces the native ompi wrapper and OMP. Explicit exit suppresses relaunch.
  With now, the same wrapper interrupts and reloads OMP and its plugins,
  then continues the unfinished request. Unsaved work may be lost.
`

// Keep the emergency observation deadline in sync with omp/restart.js.
const emergencyObservationTimeout = 30 * time.Second
const emergencyObservationTimeoutMessage = "Emergency restart observation timed out without confirming every replacement."

type restartSelection struct {
	all         bool
	instanceID  string
	isEmergency bool
}

func runRestart(transport cli.Transport, scope protocol.Scope, selection restartSelection, jsonOutput bool, coverage []cli.Row) (int, error) {
	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	// Snapshot the caller's identity before the selected child can start exiting.
	localRegistrations := localRestartRegistrations(scope)

	var renderer *restartRenderer
	if !jsonOutput {
		renderer = newRestartRenderer(os.Stdout)
		defer renderer.close()
		fmt.Fprintln(os.Stdout, "Requesting restart...")
	}

	requestRestart := cli.RestartInstances
	if selection.isEmergency {
		requestRestart = cli.RestartNowInstances
	}
	rows, err := requestRestart(transport, selection.all, selection.instanceID)
	if err != nil {
		if renderer != nil {
			renderer.showOutcome(nil, "Restart request failed: "+safeTerminalText(err.Error()))
		}
		return 1, err
	}

	rows = append(rows, coverage...)
	if renderer != nil {
		renderer.progress(rows)
	}

	selfStatus := selectedOwnRestartStatus(rows, localRegistrations, scope.ID)
	if selfStatus != "" {
		message := "Restart accepted, not complete. Observe relaunch from another terminal."
		if selfStatus == "unknown" {
			message = "The restart acknowledgement is unknown; this terminal cannot observe its own relaunch."
		}
		if renderer != nil {
			renderer.showOutcome(rows, message)
		} else {
			fmt.Fprintln(os.Stderr, message)
		}
	} else {
		if selection.isEmergency {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, emergencyObservationTimeout)
			defer cancel()
		}
		var progress func([]cli.Row)
		if renderer != nil {
			renderer.startAnimation()
			progress = renderer.progress
		}
		rows, err = cli.WaitForRestarts(ctx, transport, rows, progress)
		if errors.Is(err, context.DeadlineExceeded) {
			for index := range rows {
				if rows[index].Status == "waiting" || rows[index].Status == "restarting" {
					rows[index].Status = "unknown"
					rows[index].Error = "Emergency restart observation timed out before confirming this replacement."
				}
			}
		}
		if renderer != nil {
			switch {
			case errors.Is(err, context.Canceled):
				renderer.showOutcome(rows, "Observation stopped; accepted requests can still restart.")
			case errors.Is(err, context.DeadlineExceeded):
				renderer.showOutcome(rows, emergencyObservationTimeoutMessage)
			case err != nil:
				renderer.showOutcome(rows, "Observation failed: "+safeTerminalText(err.Error()))
			default:
				renderer.showOutcome(rows, "Restart observation complete.")
			}
		}
	}

	if jsonOutput && printRows(rows, true) != 0 && err == nil {
		return 1, nil
	}

	if errors.Is(err, context.Canceled) {
		if renderer != nil {
			renderer.close()
		}
		fmt.Fprintln(os.Stderr, "Restart observation stopped; accepted requests can still restart.")
		return 130, nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if renderer == nil {
			fmt.Fprintln(os.Stderr, emergencyObservationTimeoutMessage)
		}
		return 1, nil
	}
	if err != nil {
		return 1, err
	}
	return restartExitCode(rows, selfStatus == ""), nil
}

var restartRegistrationName = regexp.MustCompile(`^registration-([a-f0-9]{32})\.json$`)

// A controller inside OMP inherits these even when its own working directory
// and profile arguments do not identify the launch's active conversation.
func localRestartRegistrations(scope protocol.Scope) map[string]int {
	directory := os.Getenv("OMP_INSTANCE_CONTROL_LAUNCH_DIR")
	token := os.Getenv("OMP_INSTANCE_CONTROL_LAUNCH_TOKEN")
	if !filepath.IsAbs(directory) || token == "" {
		return nil
	}
	if _, err := os.Lstat(directory); err != nil || linux.EnsurePrivateDirectory(directory) != nil {
		return nil
	}

	var launch struct {
		Version int            `json:"version"`
		Token   string         `json:"token"`
		Scope   protocol.Scope `json:"scope"`
	}
	if err := linux.ReadPrivateJSON(filepath.Join(directory, "launch.json"), &launch); err != nil ||
		launch.Version != protocol.Version || launch.Token != token || launch.Scope.ID != scope.ID {
		return nil
	}

	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	var registrations map[string]int
	for _, entry := range entries {
		matches := restartRegistrationName.FindStringSubmatch(entry.Name())
		if matches == nil {
			continue
		}
		var registration struct {
			Version    int    `json:"version"`
			Token      string `json:"token"`
			Scope      string `json:"scope"`
			InstanceID string `json:"instanceId"`
			PID        int    `json:"pid"`
		}
		if err := linux.ReadPrivateJSON(filepath.Join(directory, entry.Name()), &registration); err != nil ||
			registration.Version != protocol.Version || registration.Token != token ||
			registration.Scope != scope.ID || registration.InstanceID != matches[1] || registration.PID <= 0 {
			continue
		}
		if registrations == nil {
			registrations = make(map[string]int)
		}
		registrations[registration.InstanceID] = registration.PID
	}
	return registrations
}

func selectedOwnRestartStatus(rows []cli.Row, localRegistrations map[string]int, scopeID string) string {
	for _, row := range rows {
		if row.Status != "accepted" && row.Status != "unknown" {
			continue
		}
		if row.Record != nil && row.Record.Scope == scopeID && row.Record.LauncherManaged &&
			row.Record.PID > 0 && localRegistrations[row.Record.InstanceID] == row.Record.PID {
			return row.Status
		}
	}
	return ""
}

// Used only by Bash completion; a status request to a stalled child would
// make selecting that child slow exactly when restart now is needed.
func completeRestartTargets(args []string) (int, error) {
	flags := flag.NewFlagSet("ompi control _restart-targets", flag.ContinueOnError)
	running := flags.Bool("running", false, "only running instances")
	profile := flags.String("profile", "", "OMP profile")
	if err := flags.Parse(args); err != nil {
		return 0, usageError(err.Error())
	}
	if flags.NArg() != 0 {
		return 0, usageError("unexpected completion argument")
	}
	scope, err := protocol.GetScope(*profile, "")
	if err != nil {
		return 1, err
	}
	kind := "targets"
	if *running {
		kind = "running"
	}
	suggestions, err := group.SuggestionsFor(scope, kind)
	if err != nil {
		return 1, err
	}
	if suggestions.Linked {
		for _, id := range suggestions.Targets {
			fmt.Println(id)
		}
		return 0, nil
	}
	transport, err := linux.NewTransport(scope)
	if err != nil {
		return 1, err
	}
	if *running {
		rows, err := cli.ListInstances(transport)
		if err != nil {
			return 1, err
		}
		for _, row := range rows {
			if row.Status == "online" && row.Record != nil {
				fmt.Println(row.Record.InstanceID)
			}
		}
		return 0, nil
	}
	records, err := transport.ReadRecords()
	if err != nil {
		return 1, err
	}
	for _, record := range records {
		fmt.Fprintln(os.Stdout, record.InstanceID)
	}
	return 0, nil
}
