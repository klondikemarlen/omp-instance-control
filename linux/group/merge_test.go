package group

import (
	"crypto/tls"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type exchangeDialog struct {
	input   string
	reviews []string
	decline bool
}

func (*exchangeDialog) Info(string) error                     { return nil }
func (ui *exchangeDialog) Input(string, bool) (string, error) { return ui.input, nil }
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

func requestJoin(t *testing.T, a, b *node) *exchange {
	t.Helper()
	offer, err := a.begin(membership(t, a), card{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := b.begin(membership(t, b), offer.Offer)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func confirmJoin(t *testing.T, a, b *node) *exchangeDialog {
	t.Helper()
	p := requestJoin(t, a, b)
	ui := &exchangeDialog{input: p.Code}
	if err := a.confirm(membership(t, a), p.Reply, ui); err != nil {
		t.Fatal(err)
	}
	return ui
}

func TestExchangeRejectsSubstitutionWrongCodesAndReplay(t *testing.T) {
	a, b, outsider := newMember(t), newMember(t), newMember(t)
	p := requestJoin(t, a, b)
	changed := p.Offer
	changed.Peer = outsider.self
	if changed.valid() {
		t.Fatal("substituted public key accepted")
	}
	expired := a.sign(card{Expires: time.Now().Add(-time.Second).Unix()})
	if _, err := b.begin(membership(t, b), expired); err == nil {
		t.Fatal("accepted expired card")
	}
	if _, err := outsider.call(b.self, request{Action: "review", Attempt: p.Reply.ID, Code: p.Code}); err == nil {
		t.Fatal("unapproved profile obtained a review using copied exchange data")
	}
	if _, err := b.call(a.self, request{Action: "roster"}); err == nil {
		t.Fatal("one-sided approval disclosed the roster")
	}
	for _, code := range []string{"0000000", p.Code} {
		if err := a.confirm(membership(t, a), p.Reply, &exchangeDialog{input: code}); err == nil {
			t.Fatal("incorrect or consumed code granted access")
		}
	}
	if membership(t, a).Roster.contains(b.self.Key) {
		t.Fatal("failed exchange enrolled a member")
	}
	p = requestJoin(t, a, b)
	if err := a.confirm(membership(t, a), p.Reply, &exchangeDialog{input: p.Code}); err != nil {
		t.Fatal(err)
	}
	if err := a.confirm(membership(t, a), p.Reply, &exchangeDialog{input: p.Code}); err == nil {
		t.Fatal("replayed reply accepted")
	}
	if _, err := outsider.call(a.self, request{Action: "roster"}); err == nil {
		t.Fatal("unpaired profile read the joined roster")
	}
}

func TestCardLookupUsesLiteralPathAndExpectedFingerprint(t *testing.T) {
	a, b := newMember(t), newMember(t)
	p, err := a.begin(membership(t, a), card{})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "an offer $(false)")
	ui := &exchangeDialog{input: path, decline: true}
	if err := saveCard(ui, p.Offer); err != nil {
		t.Fatal(err)
	}
	if err := Join(b.scope, words(b.self.Key), ui); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("expected mismatch, got %v", err)
	}
	if err := Join(b.scope, words(a.self.Key), ui); err == nil || len(ui.reviews) != 1 || !strings.Contains(ui.reviews[0], a.self.Key) {
		t.Fatalf("missing key check on local card: %v", err)
	}
	if membership(t, b).Pending != nil {
		t.Fatal("cancelled join saved a request")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Join(b.scope, path, ui); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestPopulatedGroupsRequireBothReviewsAndRecoverThroughFormerHome(t *testing.T) {
	a, b, c, d := newMember(t), newMember(t), newMember(t), newMember(t)
	confirmJoin(t, a, c)
	confirmJoin(t, b, d)
	left := confirmJoin(t, a, b)
	if membership(t, a).Roster.contains(b.self.Key) {
		t.Fatal("only A approved the union")
	}
	right := &exchangeDialog{}
	if err := Join(b.scope, words(a.self.Key), right); err != nil {
		t.Fatal(err)
	}
	if len(left.reviews) != 2 || len(right.reviews) != 1 || left.reviews[1] != right.reviews[0] {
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
	for _, outcome := range []string{"committed", "replaced offer", "changed roster", "cancelled"} {
		t.Run(outcome, func(t *testing.T) {
			a, b, c := newMember(t), newMember(t), newMember(t)
			confirmJoin(t, a, c)
			confirmJoin(t, a, b)
			p := membership(t, b).Pending
			if outcome == "cancelled" {
				if err := resume(b.scope, &exchangeDialog{decline: true}, p); err == nil {
					t.Fatal("declined review succeeded")
				}
				if membership(t, a).Roster.contains(b.self.Key) || membership(t, b).Home != b.self {
					t.Fatal("cancelled merge changed membership")
				}
				return
			}
			if err := b.update(func(s *state) error { s.Pending.Stage = "prepared"; return nil }); err != nil {
				t.Fatal(err)
			}
			commit := request{Action: "commit", Attempt: p.Reply.ID, Roster: p.Local}
			switch outcome {
			case "committed":
				// The coordinator commits, but the participant never sees this reply.
				if _, err := b.call(a.self, commit); err != nil {
					t.Fatal(err)
				}
			case "replaced offer":
				if _, err := a.begin(membership(t, a), card{}); err != nil {
					t.Fatal(err)
				}
			case "changed roster":
				if err := Withdraw(a.scope, words(c.self.Key), &exchangeDialog{}); err != nil {
					t.Fatal(err)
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
