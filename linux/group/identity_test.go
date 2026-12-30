package group

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentityKeepsPendingOfferWhenDestinationAlreadyExists(t *testing.T) {
	n := newMember(t)
	path := filepath.Join(t.TempDir(), "first.ompi")
	ui := &exchangeDialog{input: path}
	if err := Identity(n.scope, ui, nil); err != nil {
		t.Fatal(err)
	}
	original, err := readCard(path)
	if err != nil {
		t.Fatal(err)
	}

	err = Identity(n.scope, ui, nil)

	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected refusal to overwrite the first card, got %v", err)
	}
	pending := membership(t, n).Pending
	if pending == nil || pending.Offer.ID != original.ID {
		t.Fatal("refused export invalidated the first card")
	}
}

func TestReadingUninitializedControlIdentityDoesNotCreateDirectories(t *testing.T) {
	scope := isolatedGroupScope(t)
	current, err := readNode(scope)
	if err != nil || current != nil {
		t.Fatalf("read uninitialized identity: %v %v", current, err)
	}
	current, err = openNode(scope, false)
	if err != nil || current != nil {
		t.Fatalf("open uninitialized identity: %v %v", current, err)
	}
	if _, err := os.Lstat(scope.AgentDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read-only identity discovery touched the agent directory: %v", err)
	}
}

func TestUnpairedControlProfileCanUseASymlinkedAgentDirectory(t *testing.T) {
	scope := isolatedGroupScope(t)
	if err := os.Symlink(t.TempDir(), scope.AgentDir); err != nil {
		t.Fatal(err)
	}

	if current, err := openNode(scope, false); err != nil || current != nil {
		t.Fatalf("unpaired profile did not remain local: %v %v", current, err)
	}
}

func TestControlIdentityDoesNotReplaceAMissingKeyForExistingState(t *testing.T) {
	scope := isolatedGroupScope(t)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "state.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	if current, err := openNode(scope, true); err == nil || current != nil {
		t.Fatalf("opened an enrollment after its key was lost: %v %v", current, err)
	}
	if _, err := os.Lstat(filepath.Join(directory, identityFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generated a replacement identity for existing state: %v", err)
	}
}

func TestControlIdentityDoesNotReinitializeMissingMembershipState(t *testing.T) {
	scope := isolatedGroupScope(t)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	current, err := newIdentity(scope, directory, "127.0.0.1:1234")
	if err != nil {
		t.Fatal(err)
	}
	if err := current.saveIdentity(); err != nil {
		t.Fatal(err)
	}

	if _, err := readNode(scope); err == nil {
		t.Fatal("read an identity with missing membership state")
	}
	if _, err := openNode(scope, true); err == nil {
		t.Fatal("started an identity with missing membership state")
	}
	if _, err := os.Lstat(filepath.Join(directory, "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generated replacement state for an existing identity: %v", err)
	}
}

func TestControlIdentityRejectsUntrustedScopeDirectories(t *testing.T) {
	for _, unsafeDirectory := range []string{"symlinked base", "shared scope"} {
		t.Run(unsafeDirectory, func(t *testing.T) {
			scope := isolatedGroupScope(t)
			base := filepath.Join(scope.AgentDir, "ompi-control")
			if unsafeDirectory == "symlinked base" {
				if err := os.MkdirAll(scope.AgentDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), base); err != nil {
					t.Fatal(err)
				}
			} else {
				directory, err := identityDirectory(scope, true)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(directory, 0o750); err != nil {
					t.Fatal(err)
				}
			}

			if _, err := readNode(scope); err == nil {
				t.Fatal("read an identity through an unsafe directory")
			}
			if _, err := openNode(scope, true); err == nil {
				t.Fatal("opened an identity through an unsafe directory")
			}
		})
	}
}

func TestControlIdentityFileIsPrivateAndBoundToItsScope(t *testing.T) {
	scope := isolatedGroupScope(t)
	directory, err := identityDirectory(scope, true)
	if err != nil {
		t.Fatal(err)
	}
	current, err := newIdentity(scope, directory, "127.0.0.1:1234")
	if err != nil {
		t.Fatal(err)
	}
	if err := current.saveIdentity(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, identityFilename)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity file permissions: %o", info.Mode().Perm())
	}

	anotherScope := scope
	anotherScope.ID = strings.Repeat("a", 16)
	if _, err := readIdentity(anotherScope, directory); err == nil {
		t.Fatal("read an identity copied from a different scope")
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := readIdentity(scope, directory); err == nil {
		t.Fatal("read an identity file readable by another user")
	}
}

func TestControlPeerRequiresCanonicalPrivateRoute(t *testing.T) {
	key := strings.Repeat("e1", 32)
	for _, example := range []struct {
		route string
		valid bool
	}{
		{"127.0.0.1:38747", true},
		{"192.168.0.10:38747", true},
		{"100.64.0.10:38747", true},
		{"[::1]:38747", true},
		{"[fd00::10]:38747", true},
		{"localhost:38747", false},
		{"0.0.0.0:38747", false},
		{"[::]:38747", false},
		{"8.8.8.8:38747", false},
		{"100.128.0.10:38747", false},
		{"[::ffff:127.0.0.1]:38747", false},
		{"[fd00:0::10]:38747", false},
		{"127.0.0.1:0", false},
	} {
		t.Run(example.route, func(t *testing.T) {
			if valid := validPeer(Peer{Key: key, Address: example.route}); valid != example.valid {
				t.Fatalf("route validity was %t, want %t", valid, example.valid)
			}
		})
	}
}

func TestControlKeyFingerprintHasStableWordForm(t *testing.T) {
	phrase := words(strings.Repeat("00", 32))
	if phrase != "harbor-harp-kite-palm-willow" || !wordForm(phrase) {
		t.Fatalf("invalid or changed fingerprint: %q", phrase)
	}
	if wordForm("./"+phrase) || wordForm(phrase+"-extra") || wordForm("harbor--kite-palm-willow") {
		t.Fatal("a path or malformed word fingerprint was accepted as a fingerprint")
	}
}
