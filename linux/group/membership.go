package group

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

// Dialog presents decisions locally. A card never supplies a prompt, a file
// name or an affirmative answer.
type Dialog interface {
	Info(string) error
	Input(string, bool) (string, error)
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

func expandPath(name string) string {
	if strings.HasPrefix(name, "~/") {
		return filepath.Join(os.Getenv("HOME"), name[2:])
	}
	return name
}

func createCardFile(ui Dialog) (*os.File, error) {
	name, err := ui.Input("Save card to a new file (path)", false)
	if err != nil {
		return nil, err
	}
	return os.OpenFile(expandPath(name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
}

func saveCard(ui Dialog, c card) error {
	file, err := createCardFile(ui)
	if err != nil {
		return err
	}
	return writeCard(file, c)
}

func writeCard(file *os.File, c card) error {
	err := json.NewEncoder(file).Encode(c)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

func readCard(name string) (card, error) {
	file, err := os.OpenFile(expandPath(name), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return card{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return card{}, errors.New("expected a small regular connection card file")
	}
	data, err := io.ReadAll(io.LimitReader(file, 8193))
	if err != nil {
		return card{}, err
	}
	var c card
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if len(data) > 8192 || decoder.Decode(&c) != nil || decoder.Decode(new(any)) != io.EOF || !c.valid() {
		return card{}, errors.New("invalid, unsupported or expired connection card")
	}
	return c, nil
}

func Identity(scope protocol.Scope, ui Dialog, output io.Writer) error {
	n, err := openNode(scope, true)
	if err != nil {
		return err
	}
	identity := "Profile: " + scope.Profile + "\nFingerprint: " + describe(n.self)
	s, err := n.current()
	if err != nil {
		if displayErr := ui.Info(identity); displayErr != nil {
			return displayErr
		}
		return err
	}
	if s.Home != n.self || !s.Roster.contains(n.self.Key) {
		if output != nil {
			return errors.New("only the enrolled home administrator can export a merge offer")
		}
		return ui.Info(identity + "\nThe group administrator manages pairing. Home: " + words(s.Home.Key))
	}
	if output != nil {
		if err := ui.Info(identity); err != nil {
			return err
		}
		p, err := n.begin(s, card{})
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(p.Offer)
	}

	if err := ui.Confirm(identity + "\n\nSave a public connection card? A new offer replaces any pending exchange."); err != nil {
		return err
	}
	// Reserve a new destination before superseding the operator's pending offer.
	file, err := createCardFile(ui)
	if err != nil {
		return err
	}
	p, err := n.begin(s, card{})
	if err != nil {
		_ = file.Close()
		return err
	}
	if err := writeCard(file, p.Offer); err != nil {
		return fmt.Errorf("offer replaced but card could not be saved: %w", err)
	}
	return ui.Info("Public connection card saved. Transfer it privately within 15 minutes.")
}

func Join(scope protocol.Scope, operand string, ui Dialog) error {
	name := operand
	var expected string
	if wordForm(operand) {
		expected = operand
		existing, err := readNode(scope)
		if err != nil {
			return err
		}
		if existing != nil {
			s, err := existing.load()
			if err != nil {
				return err
			}
			if s.Pending != nil && (s.Pending.active() || s.frozen()) && s.Pending.Offer.Peer != existing.self && words(s.Pending.Offer.Peer.Key) == expected {
				return resume(scope, ui, s.Pending)
			}
		}
		name, err = ui.Input("No matching pending exchange. Enter the card path for "+expected, false)
		if err != nil {
			return err
		}
	}
	c, err := readCard(name)
	if err != nil {
		return err
	}
	if expected != "" && expected != words(c.Peer.Key) {
		return errors.New("card fingerprint does not match the requested words")
	}
	n, err := openNode(scope, c.Offer == "")
	if err != nil {
		return err
	}
	if n == nil || c.Peer == n.self {
		return denied
	}
	s, err := n.load()
	if err != nil {
		return err
	}
	if c.Offer != "" {
		return n.confirm(s, c, ui)
	}
	if s.Pending != nil && s.Pending.Offer.ID == c.ID && s.Pending.Offer.Peer == c.Peer {
		return resume(scope, ui, s.Pending)
	}
	if s.Home != n.self || s.frozen() || s.Roster.contains(c.Peer.Key) {
		return errors.New("join from a different group's administrator profile")
	}
	if err := ui.Confirm("Check the full key against the source.\nHome and administrator: " + describe(c.Peer) + "\nYour profile: " + describe(n.self) + "\nGrant mutual live control, including restart all? Larger groups require both administrators to review before joining. Request connection?"); err != nil {
		return err
	}
	p, err := n.begin(s, c)
	if err != nil {
		return err
	}
	return showReply(ui, p)
}

func showReply(ui Dialog, p *exchange) error {
	if err := saveCard(ui, p.Reply); err != nil {
		return err
	}
	if err := ui.Info("Reply saved. Carry this one-use code separately: " + p.Code); err != nil {
		return err
	}
	return ui.Info("Your identity: " + describe(p.Reply.Peer) + "\nConfirm on the other side. For larger groups, return here and join " + words(p.Offer.Peer.Key) + " to review.")
}

func (n *node) confirm(s state, c card, ui Dialog) error {
	p := s.Pending
	if s.Home != n.self || !p.active() || p.Offer.ID != c.Offer || p.Offer.Peer != n.self || p.Offer.Expires != c.Expires || !sameRoster(s.Roster, p.Local) || s.Roster.contains(c.Peer.Key) {
		return errors.New("no matching current offer; check the profile and expiry")
	}
	if p.Stage == "approved" && p.Reply.ID == c.ID {
		return n.prepare(ui, p)
	}
	if p.Stage != "offered" {
		return denied
	}
	if err := ui.Info("Check the reply key against the source: " + describe(c.Peer) + "\nContinuing home and administrator: " + describe(n.self)); err != nil {
		return err
	}
	code, err := ui.Input("Enter the one-use code shown on the other profile", true)
	if err != nil {
		return err
	}
	if err := ui.Confirm("Confirm connection and mutual live control, including restart all? Larger groups require further review."); err != nil {
		return err
	}
	result, err := n.call(c.Peer, request{Action: "review", Code: strings.ReplaceAll(code, " ", ""), Attempt: c.ID})
	if err != nil {
		return err
	}
	if result.Status != "review" || !slices.Contains(result.Roster.Members, c.Peer) {
		return errors.New("pairing rejected; check the code and start a new exchange")
	}
	if _, err := union(s.Roster, result.Roster); err != nil {
		return err
	}
	approved := *p
	approved.Stage = "approved"
	approved.Remote = result.Roster
	approved.Reply = c
	if len(s.Roster.Members) > 1 || len(result.Roster.Members) > 1 {
		if err := reviewUnion(ui, approved); err != nil {
			_, _ = n.call(c.Peer, request{Action: "abort", Attempt: c.ID})
			return err
		}
	}
	err = n.update(func(current *state) error {
		if !p.active() || !samePending(current.Pending, p) || !sameRoster(current.Roster, p.Local) {
			return denied
		}
		current.Pending = &approved
		return nil
	})
	if err != nil {
		return err
	}
	return n.prepare(ui, &approved)
}

func reviewUnion(ui Dialog, p exchange) error {
	first, second := p.Local, p.Remote
	if p.Stage == "ready" {
		first, second = second, first
	}
	return ui.Confirm("Home and administrator: " + describe(p.Offer.Peer) + "\nExisting members:" + members(first) + "\nJoining members:" + members(second) + "\nApprove this entire membership for mutual live control?")
}

func (n *node) prepare(ui Dialog, p *exchange) error {
	result, err := n.call(p.Reply.Peer, request{Action: "prepare", Attempt: p.Reply.ID, Roster: p.Local})
	if err != nil {
		return fmt.Errorf("merge outcome unknown; check list before resuming join: %w", err)
	}
	if result.Status == "ready" {
		return ui.Info("Waiting for review. On the other side run join " + words(n.self.Key))
	}
	if result.Status != "committed" {
		return denied
	}
	return ui.Info("Connected. Use list to view the group.")
}

func resume(scope protocol.Scope, ui Dialog, p *exchange) error {
	n, err := openNode(scope, false)
	if err != nil {
		return err
	}
	if n == nil {
		return denied
	}
	switch p.Stage {
	case "requested":
		return showReply(ui, p)
	case "review":
		return ui.Info("Waiting for the other administrator to approve this merge.")
	case "ready":
		if err := reviewUnion(ui, *p); err != nil {
			_, _ = n.call(p.Offer.Peer, request{Action: "abort", Attempt: p.Reply.ID})
			return err
		}
		err = n.update(func(s *state) error {
			if !p.active() || !samePending(s.Pending, p) || !sameRoster(s.Roster, p.Local) {
				return denied
			}
			s.Pending.Stage = "prepared"
			return nil
		})
		if err == nil {
			err = n.finish(p.Reply.ID)
		}
	case "prepared":
		err = n.settle(p, "decision")
	default:
		return denied
	}
	if err != nil {
		return err
	}
	return ui.Info("Connected. Use list to view the group.")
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
