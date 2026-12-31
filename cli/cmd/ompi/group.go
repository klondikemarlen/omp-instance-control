package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/klondikemarlen/omp-instance-control/cli"
	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/linux/group"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const identityHelp = `Usage: ompi control identity

Show the active profile's fingerprint, public key and private route.
`

const groupHelp = `Usage:
  ompi control identity
  ompi control join [--profile NAME] USER@HOST
  ompi control leave [--profile NAME]
  ompi control revoke [--profile NAME] WORDS

Run join on both sides, each naming the other side's USER@HOST. The first side
waits up to 15 minutes. Only the two operators confirm the same combined roster.
An authenticated reciprocal join of already-connected profiles succeeds unchanged.
Remote joins require strict noninteractive SSH in both directions.

All members can pair, merge groups and control participating terminals.
Leave withdraws your profile. Revoke withdraws any other member by its
fingerprint (see list), even if it is offline. Confirm each withdrawal;
returning requires fresh pairing. To merge groups or leave, all member
services must be reachable, including yours. Only revoke can proceed
without the member being removed.
`

type groupDialog struct {
	plugin bool
	reader *bufio.Reader
}

func (ui groupDialog) prompt(kind, text string) error {
	if ui.plugin {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": kind, "text": text})
	}
	_, err := fmt.Fprintln(os.Stderr, text)
	return err
}

func (ui groupDialog) Info(text string) error { return ui.prompt("info", text) }

func (ui groupDialog) Waiting(text string) error { return ui.prompt("waiting", text) }

var cancelled = errors.New("cancelled; no membership change")

func (ui groupDialog) Confirm(text string) error {
	if !ui.plugin {
		text += " [y/N]"
	}
	if err := ui.prompt("confirm", text); err != nil {
		return err
	}
	line, err := ui.reader.ReadString('\n')
	if err != nil {
		return cancelled
	}
	answer := strings.TrimSpace(line)
	if ui.plugin && answer == "true" || !ui.plugin && (strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes")) {
		return nil
	}
	return cancelled
}

func runGroupCommand(args []string) (int, error) {
	action := args[0]
	if action == "_group-introduce" {
		if len(args) != 1 {
			return 2, usageError(action + " takes no arguments")
		}
		return 0, group.Introduce()
	}
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	var profile string
	if action == "identity" {
		flags.SetOutput(io.Discard)
	} else {
		flags.StringVar(&profile, "profile", "", "OMP profile")
	}
	var plugin, members, help bool
	switch action {
	case "_group-complete":
		flags.BoolVar(&members, "members", false, "member fingerprints")
	case "identity", "join", "leave", "revoke":
		flags.BoolVar(&plugin, "ui", false, "OMP dialog")
		flags.BoolVar(&help, "help", false, "show help")
		flags.BoolVar(&help, "h", false, "show help")
	}
	options, positionals := splitControlArguments(args[1:])
	if err := flags.Parse(options); err != nil {
		return 2, usageError(err.Error())
	}
	if help {
		if action == "identity" {
			fmt.Print(identityHelp)
		} else {
			fmt.Print(groupHelp)
		}
		return 0, nil
	}
	operand := ""
	if action == "join" || action == "revoke" {
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			if action == "join" {
				return 2, usageError("join requires one USER@HOST; see ompi control help join")
			}
			return 2, usageError("revoke requires one fingerprint; see ompi control help revoke")
		}
		operand = positionals[0]
	} else if len(positionals) != 0 {
		return 2, usageError(action + " takes no operands")
	}
	scope, err := protocol.GetScope(profile, "")
	if err != nil {
		return 1, err
	}
	switch action {
	case "_group-serve":
		return 0, group.Serve(scope)
	case "_group-start":
		return 0, group.Start(scope)
	case "_group-stop":
		return 0, group.Stop(scope)
	case "_group-complete":
		kind := "all"
		if members {
			kind = "members"
		}
		out, err := group.SuggestionsFor(scope, kind)
		if kind == "all" {
			return 0, json.NewEncoder(os.Stdout).Encode(out)
		}
		if err != nil {
			return 1, err
		}
		for _, value := range out.Members {
			fmt.Println(value)
		}
		return 0, nil
	}
	ui := groupDialog{plugin: plugin, reader: bufio.NewReader(os.Stdin)}
	if action == "identity" {
		return 0, group.Identity(scope, ui)
	}
	if !plugin && (!linux.IsTerminal(os.Stdin) || !linux.IsTerminal(os.Stderr)) {
		return 1, errors.New("membership changes require an interactive terminal or OMP dialog")
	}
	if action == "join" {
		return 0, group.Join(scope, operand, ui)
	}
	return 0, group.Withdraw(scope, operand, ui)
}

func groupRows(scope protocol.Scope, live group.Live, jsonOutput bool) ([]cli.Row, bool, error) {
	var own map[string]int
	var renderer *restartRenderer
	if live.Action == "restart" {
		own = localRestartRegistrations(scope)
		if !jsonOutput {
			renderer = newRestartRenderer(os.Stdout)
			defer renderer.close()
		}
	}
	rows, handled, err := group.Control(scope, live, func(rows []cli.Row) bool {
		if selectedOwnRestartStatus(rows, own, scope.ID) != "" {
			return false
		}
		if renderer != nil {
			renderer.progress(rows)
			renderer.startAnimation()
		}
		return true
	})
	if handled && renderer != nil && err == nil {
		renderer.showOutcome(rows, "Check group results with ompi control list.")
	}
	return rows, handled, err
}

func printGroupList(rows []cli.Row) int {
	for i := 0; i < len(rows); {
		row := rows[i]
		if row.Batch != "" {
			fmt.Println(safeTerminalText(row.Batch))
		}
		if row.Member == "" && row.Status == "batch" {
			i++
			continue
		}
		if row.Member != "" {
			heading := row.Member
			if row.MemberName != "" {
				heading = row.MemberName + "  " + row.Member
			}
			fmt.Println(safeTerminalText(heading))
		}
		if row.Record == nil && row.Data == nil {
			if row.Status == "unreachable" && row.Member != "" && row.Member != "group" {
				fmt.Println("  unreachable (launch count unknown)")
			} else {
				fmt.Println("  " + safeTerminalText(strings.TrimSpace(row.Status+" "+row.Error)))
			}
			i++
			continue
		}
		end := i + 1
		for end < len(rows) && rows[end].Member == row.Member && rows[end].Record != nil {
			end++
		}
		fmt.Println(cli.FormatRows(rows[i:end]))
		i = end
	}
	return restartExitCode(rows, false)
}
