package group

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/klondikemarlen/omp-instance-control/linux"
	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const identityFilename = "identity.json"

var sharedPrivateNetwork = netip.MustParsePrefix("100.64.0.0/10")

type storedIdentity struct {
	Version int
	Scope   string
	Address string
	Seed    []byte
}

func identityDirectory(scope protocol.Scope, create bool) (string, error) {
	if !lowerHex(scope.ID, 16) || !filepath.IsAbs(scope.AgentDir) || filepath.Clean(scope.AgentDir) != scope.AgentDir || scope.AgentDir == "/" {
		return "", errors.New("invalid control group scope")
	}
	base := filepath.Join(scope.AgentDir, "ompi-control")
	directory := filepath.Join(base, scope.ID)

	if !create {
		// An unpaired profile may use paths that are unsuitable for group secrets.
		if _, err := os.Lstat(base); err != nil {
			return "", err
		}
		return directory, inspectIdentityDirectory(base, directory)
	}
	for _, path := range [...]string{base, directory} {
		if err := linux.EnsurePrivateDirectory(path); err != nil {
			return "", err
		}
	}
	return directory, nil
}

// Completion must validate existing directories without the creating behavior of EnsurePrivateDirectory.
func inspectIdentityDirectory(base, directory string) error {
	path := "/"
	for component := range strings.SplitSeq(strings.TrimPrefix(directory, "/"), "/") {
		path = filepath.Join(path, component)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() {
			return fmt.Errorf("unsafe control group directory: %s", path)
		}
		owned := stat.Uid == uint32(os.Getuid())
		if path == base || path == directory {
			if !owned || info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("unsafe private control group directory: %s", path)
			}
		} else {
			stickyTemp := path == "/tmp" && stat.Uid == 0 && info.Mode()&os.ModeSticky != 0
			if (!owned && stat.Uid != 0) || (info.Mode().Perm()&0o022 != 0 && !stickyTemp) {
				return fmt.Errorf("unsafe control group directory ancestor: %s", path)
			}
		}
	}
	return nil
}

// readNode loads the local identity without initializing or starting anything.
func readNode(scope protocol.Scope) (*node, error) {
	directory, err := identityDirectory(scope, false)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	current, err := readIdentity(scope, directory)
	if err != nil || current == nil {
		return current, err
	}
	if err := current.requireGroupState(); err != nil {
		return nil, err
	}
	return current, nil
}

func (n *node) requireGroupState() error {
	if _, err := os.Lstat(filepath.Join(n.dir, "state.json")); err != nil {
		return fmt.Errorf("control group identity has no accessible group state: %w", err)
	}
	return nil
}

func readIdentity(scope protocol.Scope, directory string) (*node, error) {
	// Enrollment writes the identity first. Observe state first so a concurrent
	// enrollment cannot look like saved state with its identity missing.
	_, stateErr := os.Lstat(filepath.Join(directory, "state.json"))
	var identity storedIdentity
	err := linux.ReadPrivateJSON(filepath.Join(directory, identityFilename), &identity)
	if errors.Is(err, os.ErrNotExist) {
		if errors.Is(stateErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, errors.New("control group identity is missing for existing group state")
	}
	if err != nil {
		return nil, errors.New("cannot read private control group identity")
	}
	if identity.Version != 1 || identity.Scope != scope.ID || len(identity.Seed) != ed25519.SeedSize {
		return nil, errors.New("invalid control group identity")
	}

	key := ed25519.NewKeyFromSeed(identity.Seed)
	self := Peer{Key: hex.EncodeToString(key.Public().(ed25519.PublicKey)), Address: identity.Address}
	if !validPeer(self) {
		return nil, errors.New("invalid control group identity route")
	}
	return &node{scope: scope, dir: directory, key: key, self: self}, nil
}

func newIdentity(scope protocol.Scope, directory, address string) (*node, error) {
	publicKey, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &node{
		scope: scope,
		dir:   directory,
		self:  Peer{Key: hex.EncodeToString(publicKey), Address: address},
		key:   key,
	}, nil
}

func (n *node) saveIdentity() error {
	identity := storedIdentity{Version: 1, Scope: n.scope.ID, Address: n.self.Address, Seed: n.key.Seed()}
	if err := linux.WritePrivateJSON(filepath.Join(n.dir, identityFilename), identity); err != nil {
		return fmt.Errorf("persist control group identity: %w", err)
	}

	directory, err := os.Open(n.dir)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func validPeer(peer Peer) bool {
	if !lowerHex(peer.Key, ed25519.PublicKeySize*2) {
		return false
	}
	route, err := netip.ParseAddrPort(peer.Address)
	return err == nil && route.Port() != 0 && route.String() == peer.Address && privateAddress(route.Addr())
}

func privateAddress(address netip.Addr) bool {
	return address.Zone() == "" && !address.Is4In6() &&
		(address.IsLoopback() || address.IsPrivate() || sharedPrivateNetwork.Contains(address))
}

func lowerHex(value string, length int) bool {
	if len(value) != length {
		return false
	}
	for _, digit := range value {
		if (digit < '0' || digit > '9') && (digit < 'a' || digit > 'f') {
			return false
		}
	}
	return true
}

var fingerprintWords = [256]string{
	"acorn", "agate", "alder", "amber", "anchor", "apple", "apricot", "arrow",
	"aspen", "badger", "bamboo", "barn", "basin", "beacon", "beaver", "birch",
	"bison", "blade", "blossom", "boat", "boulder", "branch", "breeze", "brook",
	"brumby", "bucket", "butter", "cabin", "cactus", "candle", "canoe", "canyon",
	"carrot", "castle", "cedar", "chalk", "cherry", "chestnut", "chisel", "cider",
	"clay", "cliff", "clover", "coal", "coast", "cobalt", "cocoa", "coconut",
	"comet", "copper", "coral", "coyote", "creek", "cricket", "crown", "crystal",
	"cypress", "dahlia", "daisy", "dawn", "delta", "desert", "dill", "dove",
	"dragon", "dune", "eagle", "earth", "elm", "ember", "emerald", "falcon",
	"feather", "fennel", "fern", "field", "finch", "fjord", "flame", "flint",
	"flock", "fog", "forest", "fossil", "fox", "frost", "garden", "garlic",
	"garnet", "gecko", "ginger", "glacier", "glass", "globe", "goat", "gold",
	"goose", "granite", "grape", "grass", "gravel", "grove", "harbor", "hare",
	"harp", "hawk", "hazel", "heather", "heron", "hickory", "honey", "horse",
	"hound", "iceberg", "iris", "island", "ivy", "jade", "jasmine", "jelly",
	"juniper", "kettle", "kite", "kiwi", "koala", "lagoon", "lake", "lantern",
	"larch", "laurel", "lavender", "leaf", "lemon", "leopard", "linen", "lion",
	"lizard", "lobster", "lotus", "lynx", "mackerel", "magpie", "mango", "maple",
	"marble", "marsh", "marten", "meadow", "melon", "mint", "mink", "moon",
	"moss", "moth", "nectar", "nettle", "night", "nutmeg", "oasis", "oat",
	"ocean", "ochre", "olive", "onyx", "opal", "orange", "orchid", "osprey",
	"otter", "oven", "owl", "oyster", "paddle", "palm", "pansy", "peach",
	"pearl", "pecan", "pepper", "pine", "plum", "pond", "poplar", "poppy",
	"prairie", "puffin", "quail", "quartz", "rabbit", "radish", "rain", "raven",
	"reed", "reef", "ridge", "river", "robin", "rocket", "rose", "ruby",
	"rush", "saffron", "sage", "salmon", "salt", "sand", "satin", "seal",
	"shadow", "shale", "shore", "silk", "silver", "skiff", "slate", "snow",
	"sparrow", "spruce", "squash", "star", "stem", "stone", "storm", "straw",
	"summit", "swan", "swift", "tamarind", "thistle", "thyme", "tide", "tiger",
	"timber", "toad", "topaz", "trail", "trout", "tulip", "turtle", "valley",
	"velvet", "vine", "violet", "viper", "walnut", "water", "whale", "wheat",
	"willow", "wind", "wolf", "wren", "yarrow", "yew", "zebra", "zinc",
}

func words(key string) string {
	if !lowerHex(key, ed25519.PublicKeySize*2) {
		return ""
	}
	var publicKey [ed25519.PublicKeySize]byte
	_, _ = hex.Decode(publicKey[:], []byte(key))
	digest := sha256.Sum256(publicKey[:])
	var phrase [5]string
	for index := range phrase {
		phrase[index] = fingerprintWords[digest[index]]
	}
	return strings.Join(phrase[:], "-")
}

func wordForm(value string) bool {
	for index := range 5 {
		word, rest, hasMore := strings.Cut(value, "-")
		if word == "" || hasMore != (index < 4) {
			return false
		}
		for _, letter := range word {
			if letter < 'a' || letter > 'z' {
				return false
			}
		}
		value = rest
	}
	return true
}
