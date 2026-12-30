package group

import (
	"errors"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

type Suggestions struct {
	Pending []string `json:"pending"`
	Members []string `json:"members"`
	Targets []string `json:"targets"`
	Linked  bool     `json:"linked"`
}

// SuggestionsFor reads only existing identities. Never start a service or
// follow an unconfirmed card, redirect or pending decision during completion.
func SuggestionsFor(scope protocol.Scope, kind string) (Suggestions, error) {
	out := Suggestions{Pending: []string{}, Members: []string{}, Targets: []string{}}
	n, err := readNode(scope)
	if err != nil || n == nil {
		return out, err
	}
	s, err := n.load()
	if err != nil {
		return out, err
	}
	if p := s.Pending; p.active() || s.frozen() {
		if p.Offer.Peer != n.self {
			out.Pending = append(out.Pending, words(p.Offer.Peer.Key))
		}
	}
	out.Linked = s.linked(n.self)
	if kind == "pending" || !out.Linked || s.frozen() {
		return out, nil
	}
	if s.Home == n.self {
		for _, p := range s.Roster.Members {
			if p != n.self {
				out.Members = append(out.Members, words(p.Key))
			}
		}
	}
	if kind == "members" {
		return out, nil
	}
	if s.Home != n.self {
		result, err := n.callRemote(s.Home, request{Action: "roster"})
		if err != nil || !result.Roster.contains(n.self.Key) {
			return out, unavailable
		}
		s.Roster = result.Roster
	}
	if !s.Roster.contains(n.self.Key) {
		out.Linked = false
		return out, nil
	}
	action := "targets"
	if kind == "running" {
		action = "list"
	}
	result, err := n.callRemote(s.Home, request{Action: "live", Revision: s.Roster.Revision, Live: Live{Action: action}})
	if err != nil {
		return out, err
	}
	for _, row := range result.Rows {
		if kind == "running" && row.Status != "online" {
			continue
		}
		id := row.InstanceID
		if id == "" && row.Record != nil {
			id = row.Record.InstanceID
		}
		if id == "" {
			continue
		}
		if len(id) != 32 {
			return out, errors.New("invalid group target")
		}
		out.Targets = append(out.Targets, id)
	}
	return out, nil
}
