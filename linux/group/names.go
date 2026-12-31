package group

import (
	"net/netip"
	"os"
	"os/user"
	"regexp"
	"strings"
)

// Names travel only with admitted discovery results, never in the roster.
func (n *node) accountName(sender string) string {
	account, err := user.Current()
	if err != nil {
		return ""
	}
	name := account.Username
	if sender != n.self.Key && !netip.MustParseAddrPort(n.self.Address).Addr().IsLoopback() {
		host, err := os.Hostname()
		if err != nil {
			return ""
		}
		name += "@" + host
	}
	if n.scope.Profile != "default" {
		name += ":" + n.scope.Profile
	}
	return name
}

var memberLabel = regexp.MustCompile(`^[a-zA-Z0-9_.$-]+(@[a-zA-Z0-9_.-]+)?(:[a-zA-Z0-9_.-]+)?$`)

func nameMembers(members []memberSnapshot) {
	counts := make(map[string]int, len(members))
	for i := range members {
		member := &members[i]
		if len(member.name) > 192 || !memberLabel.MatchString(member.name) {
			// Offline and older peers cannot supply an account name.
			phrase := words(member.transport.peer.Key)
			first, rest, _ := strings.Cut(phrase, "-")
			second, _, _ := strings.Cut(rest, "-")
			member.name = first + "-" + second
		}
		counts[member.name]++
	}
	for i := range members {
		member := &members[i]
		if counts[member.name] > 1 {
			key := member.transport.peer.Key
			for length := 4; ; length++ {
				label := member.name + " · " + key[:length]
				if counts[label] == 0 {
					member.name = label
					counts[label]++
					break
				}
			}
		}
	}
}
