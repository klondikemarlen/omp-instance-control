package group

import (
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

type exchangeDialog struct {
	reviews []string
	decline bool
}

func (*exchangeDialog) Info(string) error    { return nil }
func (*exchangeDialog) Waiting(string) error { return nil }
func (ui *exchangeDialog) Confirm(text string) error {
	ui.reviews = append(ui.reviews, text)
	if ui.decline {
		return errors.New("declined")
	}
	return nil
}

func newMember(t *testing.T) *node {
	t.Helper()
	scope := isolatedGroupScope(t)
	t.Setenv("OMPI_CONTROL_ADDRESS", "127.0.0.1")
	return startTestControlService(t, scope)
}

func membership(t *testing.T, n *node) state {
	t.Helper()
	s, err := n.load()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func pairStreams(t *testing.T, a, b *node, expected Peer, left, right *exchangeDialog) (error, error) {
	t.Helper()
	host, guest := net.Pipe()
	deadline := time.Now().Add(5 * time.Second)
	if err := host.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := guest.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	before := membership(t, a)
	result := make(chan error, 1)
	go func() {
		result <- a.joinStream(host, true, expected, before, "bob@host", left)
		host.Close()
	}()
	err := b.joinStream(guest, false, a.self, membership(t, b), "alice@host", right)
	guest.Close()
	return <-result, err
}

func confirmJoin(t *testing.T, a, b *node) {
	t.Helper()
	hostErr, guestErr := pairStreams(t, a, b, b.self, &exchangeDialog{}, &exchangeDialog{})
	if hostErr != nil || guestErr != nil {
		t.Fatalf("join failed: %v / %v", hostErr, guestErr)
	}
}

func TestJoinDirectsAnEnrolledMemberToItsAdministrator(t *testing.T) {
	home, member := newMember(t), newMember(t)
	confirmJoin(t, home, member)
	before := membership(t, home).Roster

	err := Join(member.scope, "other@localhost", &exchangeDialog{})

	want := "this profile already belongs to a group; check ompi control list before pairing again. Only the administrator (" + words(home.self.Key) + ") can add profiles"
	if err == nil || err.Error() != want {
		t.Fatalf("member join: got %v, want %q", err, want)
	}
	if !sameRoster(membership(t, home).Roster, before) {
		t.Fatal("refused join changed the group")
	}
}

func TestJoinDoesNotDirectMembersToADepartedAdministrator(t *testing.T) {
	home, member := newMember(t), newMember(t)
	confirmJoin(t, home, member)
	if err := Withdraw(home.scope, "", &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}

	for _, profile := range []*node{home, member} {
		err := Join(profile.scope, "other@localhost", &exchangeDialog{})

		want := "the administrator (" + words(home.self.Key) + ") left this group; no member can add profiles"
		if err == nil || err.Error() != want {
			t.Fatalf("join after administrator withdrawal: got %v, want %q", err, want)
		}
	}
}

func TestJoinRejectsSubstitutedPeerBeforeReview(t *testing.T) {
	a, b, outsider := newMember(t), newMember(t), newMember(t)
	left, right := &exchangeDialog{}, &exchangeDialog{}
	hostErr, guestErr := pairStreams(t, a, b, outsider.self, left, right)
	if hostErr == nil || guestErr == nil || len(left.reviews)+len(right.reviews) != 0 {
		t.Fatalf("substituted peer reached approval: %v / %v", hostErr, guestErr)
	}
	if _, err := outsider.call(a.self, request{Action: "roster"}); err == nil {
		t.Fatal("unpaired profile read the roster")
	}
}

func TestJoinRequiresBothDecisions(t *testing.T) {
	for _, side := range []string{"host", "guest"} {
		t.Run(side, func(t *testing.T) {
			a, b := newMember(t), newMember(t)
			left := &exchangeDialog{decline: side == "host"}
			right := &exchangeDialog{decline: side == "guest"}
			hostErr, guestErr := pairStreams(t, a, b, b.self, left, right)
			if hostErr == nil || guestErr == nil || membership(t, a).Pending != nil || membership(t, b).Pending != nil {
				t.Fatalf("cancelled join advanced: %v / %v", hostErr, guestErr)
			}
			if _, err := b.call(a.self, request{Action: "roster"}); err == nil {
				t.Fatal("one-sided approval disclosed live membership")
			}
		})
	}
}

func TestPopulatedGroupsRequireBothReviewsAndRecoverThroughFormerHome(t *testing.T) {
	a, b, c, d := newMember(t), newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, c)
	confirmJoin(t, b, d)
	left, right := &exchangeDialog{}, &exchangeDialog{}
	hostErr, guestErr := pairStreams(t, a, b, b.self, left, right)
	if hostErr != nil || guestErr != nil {
		t.Fatalf("merge failed: %v / %v", hostErr, guestErr)
	}
	if len(left.reviews) != 1 || len(right.reviews) != 1 || strings.SplitN(left.reviews[0], "\n", 2)[1] != strings.SplitN(right.reviews[0], "\n", 2)[1] {
		t.Fatal("administrators did not review the same change")
	}
	for _, n := range []*node{a, b, c, d} {
		if !strings.Contains(right.reviews[0], n.self.Key) {
			t.Fatal("missing member in final review")
		}
		s, err := n.current()
		if err != nil || s.Home != a.self || !slices.Equal(s.Roster.Members, []Peer{a.self, c.self, b.self, d.self}) {
			t.Fatalf("returning member did not reach merged roster: %v", err)
		}
	}
}

func TestPreparedMergeResolvesLostAcknowledgementAndFencesDelayedCommit(t *testing.T) {
	for _, outcome := range []string{"committed", "expired", "changed roster", "decision before commit", "old invitation"} {
		t.Run(outcome, func(t *testing.T) {
			a, b, c := newMember(t), newMember(t), newMember(t)
			confirmJoin(t, a, c)
			left, right := membership(t, a), membership(t, b)
			p := exchange{Stage: "approved", Local: left.Roster, Remote: right.Roster,
				Offer: joinEndpoint{Version: 2, Peer: a.self, ID: nonce(), Expires: time.Now().Add(time.Minute).Unix()},
				Reply: joinEndpoint{Peer: b.self, ID: nonce()}}
			if err := a.recordApproval(left, &p); err != nil {
				t.Fatal(err)
			}
			p.Local, p.Remote, p.Stage = right.Roster, left.Roster, "prepared"
			if err := b.recordApproval(right, &p); err != nil {
				t.Fatal(err)
			}
			commit := request{Action: "commit", Attempt: p.Reply.ID, Roster: p.Local}
			switch outcome {
			case "expired", "old invitation":
				if err := a.update(func(s *state) error {
					if outcome == "expired" {
						s.Pending.Offer.Expires = time.Now().Add(-time.Second).Unix()
					} else {
						s.Pending.Offer.Version = 1
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			case "changed roster":
				if err := Withdraw(a.scope, words(c.self.Key), &exchangeDialog{}); err != nil {
					t.Fatal(err)
				}
			}
			if outcome != "decision before commit" {
				result, err := b.call(a.self, commit)
				if err != nil || (result.Status == "committed") != (outcome == "committed") {
					t.Fatalf("wrong commit outcome: %q %v", result.Status, err)
				}
			}
			revision := membership(t, a).Roster.Revision
			err := b.resolvePrepared(membership(t, b))
			if (err == nil) != (outcome == "committed") || membership(t, b).frozen() {
				t.Fatalf("incorrect recovery: %v", err)
			}
			result, err := b.call(a.self, commit)
			if err != nil || (result.Status == "committed") != (outcome == "committed") || membership(t, a).Roster.Revision != revision {
				t.Fatalf("delayed commit changed decision: %q %v", result.Status, err)
			}
		})
	}
}

func TestRevocationBlocksAnAlreadyAuthenticatedConnection(t *testing.T) {
	home, member := newMember(t), newMember(t)
	confirmJoin(t, home, member)
	config, err := member.tlsConfig(home.self.Key)
	if err != nil {
		t.Fatal(err)
	}
	connection, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", home.self.Address, config)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}

	if err := Withdraw(home.scope, words(member.self.Key), &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	if err := writeRPC(connection, request{Action: "roster"}); err != nil {
		t.Fatal(err)
	}
	var result channelReply
	if err := readRPC(connection, &result); err != nil {
		t.Fatal(err)
	}
	if result.Reply.Status != "revoked" || len(result.Reply.Roster.Members) != 0 {
		t.Fatal("connection established before revocation retained access")
	}
}

func TestOfflineRevocationAndLeaveInvalidatePriorAdmission(t *testing.T) {
	a, b := newMember(t), newMember(t)
	confirmJoin(t, a, b)
	old := membership(t, a).Roster
	if err := Stop(b.scope); err != nil {
		t.Fatal(err)
	}
	if err := Withdraw(a.scope, words(b.self.Key), &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.call(a.self, request{Action: "live", Revision: old.Revision, Live: Live{Action: "list"}}); err == nil {
		t.Fatal("revoked key used stale membership")
	}
	if s, err := b.current(); err != nil || s.linked(b.self) {
		t.Fatalf("revoked member did not return to local control: %v", err)
	}
	if err := Start(b.scope); err != nil {
		t.Fatal(err)
	}
	confirmJoin(t, a, b)
	if err := Stop(a.scope); err != nil {
		t.Fatal(err)
	}
	if err := Withdraw(b.scope, "", &exchangeDialog{}); err == nil {
		t.Fatal("claimed withdrawal without home")
	}
	if _, handled, err := Control(b.scope, Live{Action: "restart", Target: "all"}, nil); !handled || err == nil {
		t.Fatal("restarted local subset without authority")
	}
	if err := Start(a.scope); err != nil {
		t.Fatal(err)
	}
	if err := Withdraw(b.scope, "", &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	if membership(t, a).Roster.contains(b.self.Key) || membership(t, b).linked(b.self) {
		t.Fatal("leave did not detach the profile")
	}
}
