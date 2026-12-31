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
	notices []string
	reviews []string
	decline bool
}

func (ui *exchangeDialog) Info(text string) error {
	ui.notices = append(ui.notices, text)
	return nil
}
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

func TestAuthenticatedRepeatJoinPreservesMembershipWithoutReview(t *testing.T) {
	a, b := newMember(t), newMember(t)
	confirmJoin(t, a, b)
	before := membership(t, a).Roster
	left, right := &exchangeDialog{}, &exchangeDialog{}

	hostErr, guestErr := pairStreams(t, b, a, a.self, left, right)

	if hostErr != nil || guestErr != nil {
		t.Fatalf("repeat join failed: %v / %v", hostErr, guestErr)
	}
	for _, ui := range []*exchangeDialog{left, right} {
		if len(ui.reviews) != 0 || !slices.Equal(ui.notices, []string{"Already connected. Use list to view the group."}) {
			t.Fatalf("unexpected repeat join interaction: %+v", ui)
		}
	}
	if !sameRoster(before, membership(t, a).Roster) || !sameRoster(before, membership(t, b).Roster) {
		t.Fatal("repeat join changed membership")
	}
}

func TestMemberRevokesOfflineFounderAndPairsAnotherProfile(t *testing.T) {
	a, b, c, d := newMember(t), newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, b)
	confirmJoin(t, b, c)
	if err := Stop(a.scope); err != nil {
		t.Fatal(err)
	}
	choices, err := SuggestionsFor(c.scope, "members")
	if err != nil || !slices.Equal(choices.Members, []string{words(a.self.Key), words(b.self.Key)}) {
		t.Fatalf("revoke candidates: %+v, %v", choices, err)
	}
	if err := Withdraw(c.scope, words(a.self.Key), &exchangeDialog{}); err != nil {
		t.Fatal(err)
	}
	confirmJoin(t, b, d)

	for _, member := range []*node{b, c, d} {
		if !slices.Equal(membership(t, member).Roster.Members, []Peer{b.self, c.self, d.self}) {
			t.Fatal("survivors disagreed after revocation and joining")
		}
	}
	if s, err := a.current(); err != nil || s.linked(a.self) {
		t.Fatalf("former founder did not detach: %v", err)
	}
}

func TestOfflineSurvivorPreventsJoinAndRevocation(t *testing.T) {
	a, b, c, d := newMember(t), newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, b)
	confirmJoin(t, c, a)
	before := membership(t, a).Roster
	if err := Stop(b.scope); err != nil {
		t.Fatal(err)
	}

	left, right := pairStreams(t, d, c, c.self, &exchangeDialog{}, &exchangeDialog{})
	if left == nil || right == nil {
		t.Fatalf("incomplete join reported success: %v / %v", left, right)
	}
	if err := Withdraw(c.scope, words(a.self.Key), &exchangeDialog{}); err == nil {
		t.Fatal("revoked without the other survivor")
	}
	for _, member := range []*node{a, b, c} {
		current := membership(t, member)
		if current.frozen() || !sameRoster(current.Roster, before) {
			t.Fatal("failed change left a partial group")
		}
	}
	if membership(t, d).linked(d.self) {
		t.Fatal("joining profile did not remain local")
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

func TestPopulatedGroupsRequireBothReviewsAndAgreeOnTheUnion(t *testing.T) {
	a, b, c, d := newMember(t), newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, c)
	confirmJoin(t, b, d)
	left, right := &exchangeDialog{}, &exchangeDialog{}
	hostErr, guestErr := pairStreams(t, a, b, b.self, left, right)
	if hostErr != nil || guestErr != nil {
		t.Fatalf("merge failed: %v / %v", hostErr, guestErr)
	}
	if len(left.reviews) != 1 || len(right.reviews) != 1 || strings.SplitN(left.reviews[0], "\n", 2)[1] != strings.SplitN(right.reviews[0], "\n", 2)[1] {
		t.Fatal("operators did not review the same change")
	}
	for _, n := range []*node{a, b, c, d} {
		if !strings.Contains(right.reviews[0], n.self.Key) {
			t.Fatal("missing member in final review")
		}
		s, err := n.current()
		if err != nil || !slices.Equal(s.Roster.Members, []Peer{a.self, c.self, b.self, d.self}) {
			t.Fatalf("returning member did not reach merged roster: %v", err)
		}
	}
}

func TestPreparedMergeRecoversOnlyTheRecordedDecision(t *testing.T) {
	for _, commit := range []bool{true, false} {
		name := "aborted"
		if commit {
			name = "committed"
		}
		t.Run(name, func(t *testing.T) {
			a, b := newMember(t), newMember(t)
			p := &change{ID: nonce(), Coordinator: a.self, Partner: b.self,
				Left: membership(t, a).Roster, Right: membership(t, b).Roster, Expires: time.Now().Add(time.Minute).Unix()}
			if err := a.prepare(a.self.Key, p); err != nil {
				t.Fatal(err)
			}
			if err := b.prepare(b.self.Key, p); err != nil {
				t.Fatal(err)
			}
			if _, err := b.current(); err == nil || !membership(t, b).frozen() {
				t.Fatal("participant guessed an unresolved decision")
			}
			if err := a.decide(p, commit); err != nil {
				t.Fatal(err)
			}
			recovered, err := b.current()
			if err != nil || recovered.frozen() || recovered.linked(b.self) != commit {
				t.Fatalf("lost acknowledgement: %+v, %v", recovered, err)
			}
			if err := a.decide(p, !commit); err == nil {
				t.Fatal("replaced a durable decision")
			}
			if err := b.prepare(b.self.Key, p); err == nil {
				t.Fatal("replayed a settled transaction")
			}
			if sameRoster(membership(t, a).Roster, recovered.Roster) != commit {
				t.Fatal("recovery did not preserve the recorded outcome")
			}
		})
	}
}

func TestCommittedMergeReportsEveryUnconfirmedProfile(t *testing.T) {
	// Arrange
	a, b, c := newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, b)
	proposal := &change{
		ID: nonce(), Coordinator: a.self, Partner: c.self,
		Left: membership(t, a).Roster, Right: membership(t, c).Roster,
		Expires: time.Now().Add(time.Minute).Unix(),
	}

	// Act
	err := a.coordinate(proposal, func() error {
		if err := c.prepare(c.self.Key, proposal); err != nil {
			return err
		}
		if err := Stop(b.scope); err != nil {
			return err
		}
		return Stop(c.scope)
	})

	// Assert
	if err == nil || !strings.Contains(err.Error(), words(b.self.Key)) || !strings.Contains(err.Error(), words(c.self.Key)) {
		t.Fatalf("expected both missing confirmations, got %v", err)
	}
	committed := membership(t, a).Roster
	if committed.Revision != proposal.ID || !slices.Equal(committed.Members, []Peer{a.self, b.self, c.self}) {
		t.Fatal("missing confirmations rolled back the merge")
	}
	for _, peer := range []*node{b, c} {
		recovered, err := peer.current()
		if err != nil || recovered.frozen() || !sameRoster(recovered.Roster, committed) {
			t.Fatalf("profile did not recover the committed roster: %v", err)
		}
	}
}

func TestExpiredChangeCannotCommitOrDisplaceCompetingMembership(t *testing.T) {
	a, b := newMember(t), newMember(t)
	p := &change{ID: nonce(), Coordinator: a.self, Partner: b.self,
		Left: membership(t, a).Roster, Right: membership(t, b).Roster, Expires: time.Now().Add(time.Minute).Unix()}
	if err := a.prepare(a.self.Key, p); err != nil {
		t.Fatal(err)
	}
	competing := *p
	competing.ID = nonce()
	if err := a.prepare(a.self.Key, &competing); err == nil {
		t.Fatal("competing change displaced prepared membership")
	}
	if err := a.update(func(s *state) error {
		s.Pending.Expires = time.Now().Add(-time.Second).Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := a.decide(p, true); err == nil {
		t.Fatal("delayed approval committed an expired change")
	}
	current, err := a.current()
	if err != nil || current.frozen() || !sameRoster(current.Roster, p.Left) {
		t.Fatalf("expiration did not restore original membership: %v", err)
	}
}

func TestRevocationBlocksAnAlreadyAuthenticatedConnection(t *testing.T) {
	home, member := newMember(t), newMember(t)
	confirmJoin(t, home, member)
	revision := membership(t, member).Roster.Revision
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
	if err := writeRPC(connection, request{Action: "records", Revision: revision, Member: member.self.Key, Ticket: nonce()}); err != nil {
		t.Fatal(err)
	}
	var result channelReply
	if err := readRPC(connection, &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != denied.Error() || result.Reply.Records != nil {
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
		t.Fatal("claimed withdrawal without a surviving peer")
	}
	rows, handled, err := Control(b.scope, Live{Action: "restart", Target: "all"}, nil)
	if err != nil || !handled || len(rows) != 1 || rows[0].Status != "unreachable" || rows[0].Member != words(a.self.Key) {
		t.Fatalf("restart omitted unreachable peer: %+v, %v", rows, err)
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
