package httpapi

import (
	"strings"
	"testing"
	"time"
)

// A code lives a minute, is spent by its first exchange, and marks a grant
// reused when it comes back, even while the first exchange is minting
// (ADR-0067).
func TestASignInCodeLivesAMinuteAndIsSpentOnce(t *testing.T) {
	var codes oauthCodes
	start := time.Unix(1_000_000, 0)
	late, _ := codes.issue(&oauthGrant{clientID: "late"}, start)
	issued := start.Add(oauthCodeTTL / 2)
	code, ok := codes.issue(&oauthGrant{clientID: "agent"}, issued)
	if !ok {
		t.Fatal("the code wasn't issued")
	}
	if _, _, found := codes.take(late, start.Add(oauthCodeTTL)); found {
		t.Error("a code taken at its minute's end was found")
	}
	grant, spentBefore, found := codes.take(code, issued.Add(time.Second))
	if !found || spentBefore || grant.clientID != "agent" {
		t.Fatalf("the first take: found=%v spentBefore=%v grant=%+v", found, spentBefore, grant)
	}
	if _, spentBefore, found := codes.take(code, issued.Add(2*time.Second)); !found || !spentBefore {
		t.Fatalf("the second take: found=%v spentBefore=%v, want a spent code", found, spentBefore)
	}
	if reused := codes.minted(code, "manage_1"); !reused {
		t.Error("an exchange that minted after its code came back wasn't told to revoke")
	}
	if grant, _, _ := codes.take(code, issued.Add(3*time.Second)); grant.mintedID != "manage_1" {
		t.Errorf("a third take carries minted %q, want manage_1 for it to revoke", grant.mintedID)
	}
}

// The codes held at once are capped, and an expired one makes room.
func TestSignInCodesAreCapped(t *testing.T) {
	var codes oauthCodes
	start := time.Unix(1_000_000, 0)
	for range oauthCodeCap {
		if _, ok := codes.issue(&oauthGrant{}, start); !ok {
			t.Fatal("a code under the cap wasn't issued")
		}
	}
	if _, ok := codes.issue(&oauthGrant{}, start); ok {
		t.Fatal("a code over the cap was issued")
	}
	if _, ok := codes.issue(&oauthGrant{}, start.Add(oauthCodeTTL)); !ok {
		t.Fatal("expired codes didn't make room")
	}
}

// A client_id opens only under the key that signed it, whole.
func TestAClientIDOpensOnlyUnderItsKey(t *testing.T) {
	key, other := []byte(strings.Repeat("k", 32)), []byte(strings.Repeat("o", 32))
	clientID, err := signClient(key, oauthClient{Name: "agent", RedirectURIs: []string{"https://a.example.test/cb"}, Issuer: "https://hub.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	if client, ok := openClient(key, clientID); !ok || client.Issuer != "https://hub.example.test" {
		t.Fatalf("its own key: %+v %v", client, ok)
	}
	if _, ok := openClient(other, clientID); ok {
		t.Error("another key opened it")
	}
	payload, signature, _ := strings.Cut(clientID, ".")
	if _, ok := openClient(key, payload+"A."+signature); ok {
		t.Error("a changed payload opened")
	}
}
