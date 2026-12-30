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
The group administrator can export a public card to a new file at the prompt
or redirect stdout to a new path:
  ompi control identity > my-card.ompi
A new offer replaces the pending exchange. Transfer the card privately.
`

const groupHelp = `Usage:
  ompi control identity > my-card.ompi
  ompi control join [--profile NAME] WORDS|PATH
  ompi control leave [--profile NAME]
  ompi control revoke [--profile NAME] WORDS

Transfer a public card privately, check the key on both sides and return the
reply card. Enter the separate code on the first profile. Use ./ to force a
filename. Joining gives every member live control, including restart all.
Leave withdraws your profile permanently. Revoke withdraws another member as
administrator. Use list for member names. Both departures require fresh pairing.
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

var cancelled = errors.New("cancelled; no membership change")

func (ui groupDialog) Input(text string, secret bool) (string, error) {
	kind := "input"
	if secret {
		kind = "secret"
	}
	if err := ui.prompt(kind, text); err != nil {
		return "", err
	}
	if secret && !ui.plugin {
		restore, err := linux.HideTerminalInput(os.Stdin)
		if err != nil {
			return "", err
		}
		defer restore()
	}
	line, err := ui.reader.ReadString('\n')
	if err != nil {
		return "", cancelled
	}
	value := strings.TrimSuffix(line, "\n")
	if ui.plugin && json.Unmarshal([]byte(line), &value) != nil {
		return "", cancelled
	}
	if strings.TrimSpace(value) == "" || ui.plugin && strings.TrimSpace(line) == "null" {
		return "", cancelled
	}
	return value, nil
}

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
	flags := flag.NewFlagSet(action, flag.ContinueOnError)
	var profile string
	if action == "identity" {
		flags.SetOutput(io.Discard)
	} else {
		flags.StringVar(&profile, "profile", "", "OMP profile")
	}
	var plugin, pending, members, help bool
	switch action {
	case "_group-complete":
		flags.BoolVar(&pending, "pending", false, "pending fingerprints")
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
			return 2, usageError(action + " requires one identity; see ompi control help " + action)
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
		if pending {
			kind = "pending"
		} else if members {
			kind = "members"
		}
		out, err := group.SuggestionsFor(scope, kind)
		if kind == "all" {
			// Keep local pending words available even while the home is down.
			return 0, json.NewEncoder(os.Stdout).Encode(out)
		}
		if err != nil {
			return 1, err
		}
		values := out.Pending
		if members {
			values = out.Members
		}
		for _, value := range values {
			fmt.Println(value)
		}
		return 0, nil
	}
	ui := groupDialog{plugin: plugin, reader: bufio.NewReader(os.Stdin)}
	if action == "identity" {
		var output io.Writer
		if !plugin && !linux.IsTerminal(os.Stdout) {
			output = os.Stdout
		}
		err := group.Identity(scope, ui, output)
		if errors.Is(err, cancelled) {
			return 0, nil
		}
		return 0, err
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
			fmt.Println(safeTerminalText(row.Member))
		}
		if row.Record == nil && row.Data == nil {
			fmt.Println("  " + safeTerminalText(strings.TrimSpace(row.Status+" "+row.Error)))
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
