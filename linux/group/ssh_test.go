package group

import (
	"os"
	"strconv"
	"testing"
)

func TestRemoteJoinRefusesDuplicatePendingAccountPair(t *testing.T) {
	uid := uint32(os.Geteuid())
	login := "test-join-" + strconv.Itoa(os.Getpid())
	first, err := reserveRemoteJoin(uid, login)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	if duplicate, err := reserveRemoteJoin(uid, login); err == nil {
		duplicate.Close()
		t.Fatal("duplicate rendezvous displaced a pending pair")
	}
	other, err := reserveRemoteJoin(uid, login+"-other")
	if err != nil {
		t.Fatalf("another account pair was blocked: %v", err)
	}
	defer other.Close()

	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := reserveRemoteJoin(uid, login)
	if err != nil {
		t.Fatalf("completed rendezvous did not release the account pair: %v", err)
	}
	defer reopened.Close()
}
