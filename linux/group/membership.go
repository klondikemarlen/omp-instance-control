package group

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

// Dialog presents decisions in the account running the command.
type Dialog interface {
	Info(string) error
	Waiting(string) error
	Confirm(string) error
}

func describe(p Peer) string {
	return fmt.Sprintf("%s\nKey: %s\nPrivate route: %s", words(p.Key), p.Key, p.Address)
}

func members(g Roster) string {
	var b strings.Builder
	for _, p := range g.Members {
		fmt.Fprintf(&b, "\n%s  %s", words(p.Key), p.Key)
	}
	return b.String()
}

func Identity(scope protocol.Scope, ui Dialog) error {
	n, err := openNode(scope, true)
	if err != nil {
		return err
	}
	return ui.Info("Profile: " + scope.Profile + "\nFingerprint: " + describe(n.self))
}

func Withdraw(scope protocol.Scope, target string, ui Dialog) error {
	n, err := openNode(scope, false)
	if err != nil {
		return err
	}
	if n == nil {
		return errors.New("this profile is not paired")
	}
	s, err := n.current()
	if err != nil {
		return err
	}
	if !s.linked(n.self) {
		return errors.New("this profile is not paired")
	}
	departing := n.self
	label := "Leave this group permanently?"
	if target != "" {
		if s.Home != n.self {
			return errors.New("only the group administrator can revoke another member")
		}
		var matches []Peer
		for _, p := range s.Roster.Members {
			if words(p.Key) == target {
				matches = append(matches, p)
			}
		}
		if len(matches) != 1 || matches[0] == n.self {
			return errors.New("expected the unambiguous words of another member; use leave for yourself")
		}
		departing = matches[0]
		label = "Revoke this member permanently?"
	}
	if !s.Roster.contains(departing.Key) {
		return denied
	}
	remaining := s.Roster
	remaining.Members = slices.DeleteFunc(slices.Clone(remaining.Members), func(p Peer) bool { return p == departing })
	if err := ui.Confirm("Departing: " + describe(departing) + "\nRemaining:" + members(remaining) + "\nHome and administrator: " + words(s.Home.Key) + "\nLocal sessions stay open. Rejoining requires fresh pairing. " + label); err != nil {
		return err
	}
	result, err := n.callRemote(s.Home, request{Action: "withdraw", Target: departing, Revision: s.Roster.Revision})
	if err != nil {
		return fmt.Errorf("withdrawal not confirmed; check list before retrying: %w", err)
	}
	if departing == n.self && s.Home != n.self {
		if err := n.detach(s.Home); err != nil {
			return err
		}
	}
	return ui.Info(result.Status)
}
