package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jmespath/go-jmespath"
	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/linux/group"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

var version = "dev"

const controlHelp = `Usage:
  ompi control [help [COMMAND] | version]
  ` + listUsage + `
  ompi control identity
  ompi control join [--profile NAME] USER@HOST
  ompi control leave [--profile NAME]
  ompi control revoke [--profile NAME] WORDS
  ` + restartUsage + `
  ` + resumeUsage + `
  ompi control send [--profile NAME] [--json] ID MESSAGE
  ompi control steer [--profile NAME] [--json] ID MESSAGE
  ompi control cleanup [--profile NAME] [--json]
  ompi control restore ...
  ompi control recover FILE
  ompi control usage [--json]

` + launchIDHelp + `
Without now, OMP settles active and queued work without sending a message,
then replaces the native ompi wrapper and OMP. With now, the same wrapper
interrupts and reloads OMP and its plugins, then continues the unfinished
request. Unsaved work may be lost.

Send and steer options precede ID; quote MESSAGE as one literal shell argument.
Send queues a follow-up; steer directs the active turn. A submitted
acknowledgement means handed to the host API, not processed or completed.

After pairing, live controls including restart all span the private group.
Use 'ompi control help join' for reciprocal pairing and the trust boundary.
`

const launchIDHelp = "Use a full launch ID when discovery is incomplete; otherwise a unique lowercase hexadecimal prefix is enough."

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		os.Exit(1)
	}
	os.Exit(code)
}

var errUsage = errors.New("usage")

func run(args []string) (int, error) {
	if len(args) > 0 && args[0] == "control" {
		return runControl(args[1:])
	}
	executable, err := os.Executable()
	if err != nil {
		return 1, err
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return 1, err
	}
	code, err := linux.Launch(args, resolveExtension(executable), version)
	if err != nil {
		return 1, err
	}
	if code == 0 && len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, "\nInstance control: ompi control list|restart ID|all|cleanup\nPrivate group: ompi control identity|join|leave|revoke\nMessages: ompi control send|steer ID MESSAGE\nResume: "+resumeUsage+"\nSaved sessions: ompi control restore")
	}
	return code, nil
}

func runControl(args []string) (int, error) {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Print(controlHelp)
		return 0, nil
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Printf("ompi %s\n", version)
		return 0, nil
	}
	if len(args) == 0 {
		fmt.Print(controlHelp)
		return 0, nil
	}
	if args[0] == "help" {
		if len(args) > 2 {
			return 0, usageError("use 'ompi control help [COMMAND]'")
		}
		if len(args) == 1 {
			fmt.Print(controlHelp)
			return 0, nil
		}
		switch args[1] {
		case "identity":
			fmt.Print(identityHelp)
		case "join", "leave", "revoke":
			fmt.Print(groupHelp)
		case "list":
			fmt.Print(listHelp)
		case "restart":
			fmt.Print(restartHelp)
		case "resume":
			fmt.Print(resumeHelp)
		case "send", "steer":
			fmt.Printf("Usage: ompi control %s [--profile NAME] [--json] ID MESSAGE\n  %s\n  Options precede ID. Quote MESSAGE as one literal shell argument. Idle delivery starts a turn.\n", args[1], launchIDHelp)
			if args[1] == "send" {
				fmt.Println("  Queues a follow-up. Submitted means handed to the host API, not processed or completed.")
			} else {
				fmt.Println("  Steers the active turn. Submitted means handed to the host API, not processed or completed.")
			}
		case "cleanup":
			fmt.Println("Usage: ompi control cleanup [--profile NAME] [--json]")
		case "restore":
			fmt.Print(restoreHelp)
		case "recover":
			fmt.Print(recoverHelp)
		case "usage":
			fmt.Println(usageHelp)
		case "version":
			fmt.Println("Usage: ompi control version")
		default:
			return 0, usageError("unknown control command " + args[1])
		}
		return 0, nil
	}
	if args[0] == "version" {
		if len(args) != 1 {
			return 0, usageError("'version' does not accept arguments")
		}
		fmt.Printf("ompi %s\n", version)
		return 0, nil
	}
	if args[0] == "resume" {
		return runResume(args[1:])
	}
	if args[0] == "restore" {
		return runRestore(args[1:])
	}
	if args[0] == "recover" {
		return runRecover(args[1:])
	}
	if args[0] == "usage" {
		return runUsage(os.Stdout, args[1:])
	}
	switch args[0] {
	case "identity", "join", "leave", "revoke", "_group-serve", "_group-start", "_group-stop", "_group-complete", "_group-introduce":
		return runGroupCommand(args)
	}
	if args[0] == "_restart-targets" {
		return completeRestartTargets(args[1:])
	}
	return runControlAction(args)
}

func splitControlArguments(args []string, valueOptions ...string) ([]string, []string) {
	options := make([]string, 0, len(args))
	positionals := make([]string, 0, 1)
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--profile" || slices.Contains(valueOptions, argument) {
			options = append(options, argument)
			if index+1 < len(args) {
				index++
				options = append(options, args[index])
			}
			continue
		}
		if argument == "--" {
			positionals = append(positionals, args[index+1:]...)
			break
		}
		if strings.HasPrefix(argument, "-") {
			options = append(options, argument)
			continue
		}
		positionals = append(positionals, argument)
	}
	return options, positionals
}

func splitLeadingSendOptions(args []string) ([]string, []string) {
	index := 0
	for index < len(args) {
		argument := args[index]
		switch argument {
		case "--profile":
			if index+1 >= len(args) {
				return args[:index+1], nil
			}
			index += 2
		case "--json", "--help", "-h", "--version":
			index++
		default:
			if strings.HasPrefix(argument, "-") {
				index++
				continue
			}
			return args[:index], args[index:]
		}
	}
	return args, nil
}

func runControlAction(args []string) (int, error) {
	action := args[0]
	if action != "list" && action != "restart" && action != "send" && action != "steer" && action != "cleanup" {
		return 0, usageError("use 'ompi control help' for available commands")
	}

	var optionArgs, positionals []string
	if action == "send" || action == "steer" {
		optionArgs, positionals = splitLeadingSendOptions(args[1:])
	} else if action == "list" {
		optionArgs, positionals = splitControlArguments(args[1:], "--query", "-query")
	} else {
		optionArgs, positionals = splitControlArguments(args[1:])
	}
	flags := flag.NewFlagSet("ompi control "+action, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	profile := flags.String("profile", "", "OMP profile")
	jsonOutput := flags.Bool("json", false, "JSON output")
	// A plugin using group control must not silently invoke an older, local-only helper.
	var groupAware bool
	if action != "cleanup" {
		flags.BoolVar(&groupAware, "group-aware", false, "require the selected profile's control identity")
	}
	var listQuery *jmespath.JMESPath
	if action == "list" {
		flags.Func("query", "JMESPath expression; output is JSON", func(expression string) error {
			if strings.TrimSpace(expression) == "" {
				return errors.New("expected a non-empty JMESPath expression")
			}

			var err error
			listQuery, err = jmespath.Compile(expression)
			return err
		})
	}
	help := flags.Bool("help", false, "show command help")
	flags.BoolVar(help, "h", false, "show command help")
	showVersion := flags.Bool("version", false, "show wrapper version")
	if err := flags.Parse(optionArgs); err != nil {
		return 0, usageError(err.Error())
	}
	if *help && *showVersion {
		return 0, usageError("choose either --help or --version")
	}
	if *help {
		switch action {
		case "list":
			fmt.Print(listHelp)
		case "restart":
			fmt.Print(restartHelp)
		case "send", "steer":
			fmt.Printf("Usage: ompi control %s [--profile NAME] [--json] ID MESSAGE\n  %s\n  MESSAGE is literal text.\n", action, launchIDHelp)
			if action == "send" {
				fmt.Println("  Queues a follow-up.")
			} else {
				fmt.Println("  Steers the active turn.")
			}
		case "cleanup":
			fmt.Println("Usage: ompi control cleanup [--profile NAME] [--json]")
		}
		return 0, nil
	}
	if *showVersion {
		fmt.Printf("ompi %s\n", version)
		return 0, nil
	}
	remaining := append(positionals, flags.Args()...)
	instanceID := ""
	var restartTarget restartSelection
	var message string
	var err error
	if action == "restart" {
		restartTarget, err = parseRestartTarget(remaining)
		if err != nil {
			return 0, usageError(err.Error())
		}
	} else if action == "send" || action == "steer" {
		instanceID, message, err = parseSendArguments(remaining, action)
		if err != nil {
			return 0, usageError(err.Error())
		}
	} else if len(remaining) != 0 {
		return 0, usageError("unexpected positional argument")
	}
	scope, err := protocol.GetScope(*profile, "")
	if err != nil {
		return 0, err
	}
	if groupAware {
		directory := filepath.Join(scope.AgentDir, "ompi-control", scope.ID)
		if _, err := os.Stat(filepath.Join(directory, "state.json")); err != nil {
			// An existing identity with missing state still needs the local-only warning.
			_, identityErr := os.Stat(filepath.Join(directory, "identity.json"))
			if !restartTarget.all || identityErr != nil {
				return 1, errors.New("private control identity unavailable for this profile")
			}
		}
	}
	recordCLIUsage(action, scope, *profile)
	transport, err := linux.NewTransport(scope)
	if err != nil {
		return 0, err
	}
	if action == "cleanup" {
		results, err := transport.CleanupRecords()
		if err != nil {
			return 1, err
		}
		return printCleanupResults(results, *jsonOutput), nil
	}
	live := group.Live{Action: action, Target: instanceID, Text: message}
	if action == "restart" {
		live.Target = restartTarget.instanceID
		if restartTarget.all {
			live.Target = "all"
		}
		live.Now = restartTarget.isEmergency
		if live.Now {
			fmt.Fprintln(os.Stderr, "Emergency restart may lose unsaved work.")
		}
	}
	groupResult, handled, err := groupRows(scope, live, *jsonOutput)
	if err != nil {
		return 1, err
	}
	if handled {
		switch action {
		case "list":
			if listQuery != nil {
				return printListQuery(os.Stdout, groupResult, listQuery)
			}
			if !*jsonOutput {
				return printGroupList(groupResult), nil
			}
		case "send", "steer":
			if len(groupResult) == 0 {
				return 1, errors.New("group delivery outcome unknown")
			}
			return printSendRow(groupResult[0], *jsonOutput), nil
		case "restart":
			if !*jsonOutput {
				return restartExitCode(groupResult, false), nil
			}
		}
		return printRows(groupResult, true), nil
	}
	if action == "list" {
		rows, err := cli.ListInstances(transport)
		if err != nil {
			return 0, err
		}
		if listQuery != nil {
			return printListQuery(os.Stdout, rows, listQuery)
		}
		return printRows(rows, *jsonOutput), nil
	}
	if action == "send" || action == "steer" {
		delivery := "followUp"
		if action == "steer" {
			delivery = "steer"
		}
		row, err := cli.SendMessage(transport, instanceID, message, delivery)
		if err != nil {
			return 1, err
		}
		return printSendRow(row, *jsonOutput), nil
	}
	return runRestart(transport, scope, restartTarget, *jsonOutput, groupResult)
}

func parseRestartTarget(positionals []string) (restartSelection, error) {
	if len(positionals) == 0 || len(positionals) > 2 || (len(positionals) == 2 && positionals[1] != "now") {
		return restartSelection{}, errors.New("restart requires ID or all, optionally followed by now")
	}
	isEmergency := len(positionals) == 2
	instanceID := positionals[0]
	if instanceID == "all" {
		return restartSelection{all: true, isEmergency: isEmergency}, nil
	}
	if len(instanceID) == 0 || len(instanceID) > 32 || strings.Trim(instanceID, "0123456789abcdef") != "" {
		return restartSelection{}, errors.New("invalid restart ID: use 1-32 lowercase hexadecimal characters")
	}
	return restartSelection{instanceID: instanceID, isEmergency: isEmergency}, nil
}

func parseSendArguments(positionals []string, action string) (string, string, error) {
	if len(positionals) != 2 {
		return "", "", errors.New(action + " requires exactly one target and one MESSAGE argument")
	}
	instanceID, message := positionals[0], positionals[1]
	if instanceID == "all" || len(instanceID) == 0 || len(instanceID) > 32 ||
		strings.Trim(instanceID, "0123456789abcdef") != "" {
		return "", "", errors.New("invalid " + action + " ID: use 1-32 lowercase hexadecimal characters")
	}
	if strings.TrimSpace(message) == "" {
		return "", "", errors.New("message must not be empty")
	}
	if len(message) > 16*1024 {
		return "", "", errors.New("message exceeds 16 KiB")
	}
	return instanceID, message, nil
}

func printSendRow(row cli.Row, jsonOutput bool) int {
	if jsonOutput {
		encoded, err := json.Marshal(row)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println(string(encoded))
	} else if row.Status == "submitted" && row.Data != nil {
		fmt.Printf("%s  submitted  %s  %s\n", row.InstanceID, row.Data.MessageID, row.Data.Delivery)
	} else {
		fmt.Fprintf(os.Stderr, "%s  %s\n", safeTerminalText(row.InstanceID), safeTerminalText(cli.ErrorSummary(row)))
	}
	if row.Status == "submitted" {
		return 0
	}
	return 1
}

func resolveExtension(executable string) string {
	directory := filepath.Dir(executable)
	if filepath.Base(directory) == "dist" {
		return filepath.Join(filepath.Dir(directory), "omp", "index.js")
	}
	return filepath.Join(filepath.Dir(directory), "share", "omp-instance-control", "omp", "index.js")
}

func printRows(rows []cli.Row, jsonOutput bool) int {
	if jsonOutput {
		if err := json.NewEncoder(os.Stdout).Encode(rows); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	} else if len(rows) == 0 {
		fmt.Println("No participating instances in this scope.")
	} else {
		fmt.Println(cli.FormatRows(rows))
		unreachable, reachable := 0, 0
		for _, row := range rows {
			switch row.Status {
			case "unreachable":
				unreachable++
			case "online", "restarted":
				reachable++
			}
		}
		if unreachable > 0 {
			fmt.Fprintf(os.Stderr, "%d unreachable registration(s), %d reachable; entries may be stale. Run ompi control cleanup for safe cleanup; --json retains full diagnostics.\n", unreachable, reachable)
		}
	}
	return restartExitCode(rows, false)
}

func restartExitCode(rows []cli.Row, waiting bool) int {
	for _, row := range rows {
		if row.Status == "failed" || row.Status == "unreachable" || row.Status == "unknown" || row.Status == "blocked" {
			return 1
		}
		if waiting && row.Status != "restarted" && row.Status != "exited" {
			return 1
		}
	}
	return 0
}

func usageError(message string) error {
	if strings.TrimSpace(message) == "" {
		return errUsage
	}
	return fmt.Errorf("%w: %s", errUsage, message)
}
