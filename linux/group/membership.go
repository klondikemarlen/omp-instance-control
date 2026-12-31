package group

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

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
	p := &change{ID: nonce(), Coordinator: n.self, Left: s.Roster, Departing: departing}
	remaining, err := p.result()
	if err != nil {
		return err
	}
	if err := ui.Confirm("Departing: " + describe(departing) + "\nRemaining:" + members(remaining) + "\nLocal sessions stay open. Rejoining requires fresh pairing. " + label); err != nil {
		return err
	}
	p.Expires = time.Now().Add(joinWait).Unix()
	if err := n.coordinate(p, nil); err != nil {
		return err
	}
	return ui.Info("Access withdrawn. Already accepted work may finish. Fresh pairing is required to rejoin.")
}

// A removed peer can be offline during withdrawal. Its old revision no longer
// works anywhere else. Only an exact notice for that revision detaches it.
func (n *node) current() (state, error) {
	s, err := n.load()
	if errors.Is(err, errMigrationNeeded) {
		if err := n.migrate(); err != nil {
			return state{}, err
		}
		s, err = n.load()
	}
	if err != nil {
		return state{}, err
	}
	if s.Pending != nil {
		if err := n.settle(s.Pending.Coordinator.Key, s.Pending.ID); err != nil {
			return state{}, err
		}
		s, err = n.load()
		if err != nil || s.frozen() {
			return state{}, denied
		}
	}
	if !s.linked(n.self) || !n.removed(s.Roster) {
		return s, nil
	}
	if err := n.update(func(local *state) error {
		if local.frozen() || !sameRoster(local.Roster, s.Roster) {
			return denied
		}
		local.Roster = n.standalone().Roster
		return nil
	}); err != nil {
		return state{}, err
	}
	return n.load()
}

func (n *node) removed(roster Roster) bool {
	var queries sync.WaitGroup
	var removed atomic.Bool
	deadline := time.Now().Add(probeTimeout)
	for _, peer := range roster.Members {
		if peer == n.self {
			continue
		}
		queries.Go(func() {
			connection, err := n.connect(peer, deadline, false)
			if err != nil {
				return
			}
			defer connection.Close()
			result, err := exchangeRPC(connection, request{Action: "removed", Revision: roster.Revision})
			if err == nil && result.Status == "removed" {
				removed.Store(true)
			}
		})
	}
	queries.Wait()
	return removed.Load()
}
