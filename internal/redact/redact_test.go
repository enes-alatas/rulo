package redact

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"
)

// fakeSource hands out whatever the test last set, and counts the reads so a
// test can tell a cached snapshot from a fresh one.
type fakeSource struct {
	secrets []Secret
	err     error
	reads   int
}

func (fake *fakeSource) Secrets(context.Context) ([]Secret, error) {
	fake.reads++
	return fake.secrets, fake.err
}

func loaded(t *testing.T, secrets ...Secret) (*Redactor, *fakeSource) {
	t.Helper()
	src := &fakeSource{secrets: secrets}
	redactor := New(src, 0)
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	return redactor, src
}

func TestTextReplacesKnownValuesOnly(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "GH_TOKEN", Value: "ghp_abcdefghij"})

	if got := redactor.Text("pushed with ghp_abcdefghij, done"); got != "pushed with <redacted:GH_TOKEN>, done" {
		t.Errorf("Text = %q", got)
	}
	if got := redactor.Text("nothing secret here"); got != "nothing secret here" {
		t.Errorf("unrelated text rewritten: %q", got)
	}
}

// A redactor with no secrets loaded yet must not be mistaken for one that has
// checked: it redacts nothing, which is why wiring loads before it writes.
func TestUnloadedRedactorLeavesTextAlone(t *testing.T) {
	redactor := New(&fakeSource{secrets: []Secret{{Name: "T", Value: "sekrit-value"}}}, 0)
	if got := redactor.Text("sekrit-value"); got != "sekrit-value" {
		t.Errorf("Text = %q, want the input unchanged before the first load", got)
	}
}

// A value that contains another must be replaced whole. Replacing the
// shorter one first would leave "<redacted:short>xyz" — the outer secret
// still legible around a placeholder, which reads as redacted and is not.
func TestLongestValueWinsWhenOneContainsAnother(t *testing.T) {
	redactor, _ := loaded(t,
		Secret{Name: "short", Value: "abcdefgh"},
		Secret{Name: "long", Value: "abcdefghijklmnop"},
	)
	if got := redactor.Text("token abcdefghijklmnop end"); got != "token <redacted:long> end" {
		t.Errorf("Text = %q", got)
	}
}

func TestValuesShorterThanMinLengthAreIgnored(t *testing.T) {
	short := strings.Repeat("a", MinLength-1)
	redactor, _ := loaded(t, Secret{Name: "tiny", Value: short})
	if got := redactor.Text("a caravan of " + short + "s"); strings.Contains(got, "<redacted") {
		t.Errorf("Text = %q, want a value under MinLength left alone", got)
	}
}

func TestRefreshPicksUpASecretAddedLater(t *testing.T) {
	redactor, src := loaded(t)
	src.secrets = []Secret{{Name: "NEW", Value: "brand-new-value"}}

	if got := redactor.Text("brand-new-value"); got != "brand-new-value" {
		t.Fatalf("Text = %q, want the pre-refresh snapshot", got)
	}
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := redactor.Text("brand-new-value"); got != "<redacted:NEW>" {
		t.Errorf("Text = %q after refresh", got)
	}
}

// The ttl is the backstop for a write that never called Refresh: the next
// reader reloads once the snapshot is older than it.
func TestSnapshotReloadsOnceTheTTLPasses(t *testing.T) {
	src := &fakeSource{}
	now := time.Now()
	redactor := New(src, time.Minute)
	redactor.now = func() time.Time { return now }
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	src.secrets = []Secret{{Name: "LATE", Value: "arrived-late-value"}}
	if got := redactor.Text("arrived-late-value"); got != "arrived-late-value" {
		t.Fatalf("reloaded before the ttl passed: %q", got)
	}

	now = now.Add(time.Minute)
	if got := redactor.Text("arrived-late-value"); got != "<redacted:LATE>" {
		t.Errorf("Text = %q, want a reload once the ttl passed", got)
	}
	reads := src.reads
	if got := redactor.Text("arrived-late-value"); got != "<redacted:LATE>" || src.reads != reads {
		t.Errorf("reloaded again inside the ttl: %d reads", src.reads)
	}
}

// A store that cannot answer must not turn redaction off. Losing the
// snapshot would leak every secret in it until the store came back.
func TestAFailedReloadKeepsTheLastGoodSnapshot(t *testing.T) {
	redactor, src := loaded(t, Secret{Name: "KEEP", Value: "keep-me-hidden"})
	src.err = errors.New("database is locked")

	if err := redactor.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh returned nil on a failing source")
	}
	if got := redactor.Text("keep-me-hidden"); got != "<redacted:KEEP>" {
		t.Errorf("Text = %q, want the previous snapshot to survive a failed reload", got)
	}
}

func TestRedactedReportsAHit(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "T", Value: "value-of-a-token"})
	if !redactor.Redacted("carrying value-of-a-token along") {
		t.Error("Redacted = false on text holding a secret")
	}
	if redactor.Redacted("carrying nothing along") {
		t.Error("Redacted = true on clean text")
	}
}

// A secret's usual encodings are the same credential, and redacted as the
// value is (#30): base64 in either alphabet, at any alignment inside a
// longer encoded text, hex in either case, and percent-encoding.
func TestTextReplacesEncodedForms(t *testing.T) {
	const value = "fixture/token+value?0000"
	redactor, _ := loaded(t, Secret{Name: "API_KEY", Value: value})
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + value))
	for name, text := range map[string]string{
		"base64":            base64.StdEncoding.EncodeToString([]byte(value)),
		"base64 unpadded":   base64.RawStdEncoding.EncodeToString([]byte(value)),
		"base64url":         base64.URLEncoding.EncodeToString([]byte(value)),
		"base64 offset one": base64.StdEncoding.EncodeToString([]byte("a" + value)),
		"base64 offset two": base64.StdEncoding.EncodeToString([]byte("ab" + value)),
		"basic auth header": "Authorization: Basic " + basic,
		"hex":               hex.EncodeToString([]byte(value)),
		"hex upper":         strings.ToUpper(hex.EncodeToString([]byte(value))),
		"query escaped":     "https://example.com/?k=" + url.QueryEscape(value),
		"path escaped":      "https://example.com/" + url.PathEscape(value),
	} {
		if !redactor.Redacted(text) {
			t.Errorf("%s: %q was not redacted", name, text)
		}
	}
	// what remains around the match is the encoding of the neighbours, not
	// of the value: nothing of it decodes back
	if got := redactor.Text(basic); !strings.Contains(got, "<redacted:API_KEY>") {
		t.Errorf("Basic header = %q, want the placeholder inside it", got)
	}
}

// The forms are of the value's bytes alone, so ordinary text, and the
// encodings of other text, pass through untouched.
func TestEncodedFormsLeaveOtherTextAlone(t *testing.T) {
	redactor, _ := loaded(t, Secret{Name: "API_KEY", Value: "fixture-token-0000"})
	for _, text := range []string{
		"nothing secret here",
		base64.StdEncoding.EncodeToString([]byte("an ordinary sentence, encoded")),
		hex.EncodeToString([]byte("an ordinary sentence, encoded")),
	} {
		if redactor.Redacted(text) {
			t.Errorf("%q was redacted", text)
		}
	}
}

// fixtureManagementToken is management-token shaped and says it is a fixture, so the
// secret scanner lets it be (scripts/secret-rules.awk).
const fixtureManagementToken = "rulo_manage_" + "fixtureFIXTUREfixtureFIXTUREfixtureFIXTURE0"

// fixtureLegacyManagementToken is one minted before the rename to Rulo.
const fixtureLegacyManagementToken = "spool_manage_" + "fixtureFIXTUREfixtureFIXTUREfixtureFIXTURE0"

// A management token is kept only as its hash, so no source names its value:
// the redactor masks it by its shape, loaded or not (ADR-0067), under the
// old prefix as under the new one (ADR-0074).
func TestManagementTokensAreMaskedByTheirShape(t *testing.T) {
	unloaded := New(&fakeSource{}, 0)
	loadedRedactor, _ := loaded(t, Secret{Name: "GH_TOKEN", Value: "ghp_abcdefghij"})
	for name, redactor := range map[string]*Redactor{"unloaded": unloaded, "loaded": loadedRedactor} {
		for _, token := range []string{fixtureManagementToken, fixtureLegacyManagementToken} {
			got := redactor.Text("export AGENT_TOKEN=" + token + " and ghp_abcdefghij")
			want := "export AGENT_TOKEN=<redacted:management_token> and ghp_abcdefghij"
			if name == "loaded" {
				want = "export AGENT_TOKEN=<redacted:management_token> and <redacted:GH_TOKEN>"
			}
			if got != want {
				t.Errorf("%s: Text = %q, want %q", name, got, want)
			}
		}
	}
	// the prefix alone, or a value too short to be one, is not a token
	for _, text := range []string{"rulo_manage_ is the prefix", "rulo_manage_short", "spool_manage_ was the prefix", "spool_manage_short"} {
		if got := unloaded.Text(text); got != text {
			t.Errorf("Text(%q) = %q, want it untouched", text, got)
		}
	}
}

// A value a management tool call carried and the hub refused is held for a
// while: masked with the source's secrets, in the same encoded forms, by
// every Text until it expires, and kept across a reload (ADR-0067).
func TestHoldMasksAValueTheSourceDoesNotNameUntilItExpires(t *testing.T) {
	src := &fakeSource{secrets: []Secret{{Name: "GH_TOKEN", Value: "ghp_abcdefghij"}}}
	now := time.Now()
	redactor := New(src, 0)
	redactor.now = func() time.Time { return now }
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("7100:carriedvalue"))
	redactor.Hold([]Secret{{Name: "tg_bot_token", Value: "7100:carriedvalue"}}, now.Add(time.Minute))

	got := redactor.Text("ghp_abcdefghij and 7100:carriedvalue and " + encoded)
	if strings.Contains(got, "ghp_abcdefghij") || strings.Contains(got, "carriedvalue") || strings.Contains(got, encoded) {
		t.Errorf("Text = %q, want the source's and the held values masked, base64 included", got)
	}
	if !strings.Contains(got, "<redacted:tg_bot_token>") {
		t.Errorf("Text = %q, want the held value under its name", got)
	}
	reads := src.reads
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := redactor.Text("7100:carriedvalue"); got != "<redacted:tg_bot_token>" {
		t.Errorf("after a reload Text = %q, want the held value still masked", got)
	}

	now = now.Add(time.Minute)
	if got := redactor.Text("7100:carriedvalue"); got != "7100:carriedvalue" {
		t.Errorf("Text = %q once the hold expired, want it untouched", got)
	}
	if got := redactor.Text("ghp_abcdefghij"); got != "<redacted:GH_TOKEN>" {
		t.Errorf("Text = %q after the expiry, want the source's secret still masked", got)
	}
	if src.reads != reads+1 {
		t.Errorf("the expiry queried the source: %d reads, want %d", src.reads, reads+1)
	}
}

// A hold before the first load is kept when the source loads.
func TestHoldBeforeTheFirstLoadSurvivesIt(t *testing.T) {
	src := &fakeSource{secrets: []Secret{{Name: "GH_TOKEN", Value: "ghp_abcdefghij"}}}
	redactor := New(src, 0)
	redactor.Hold([]Secret{{Name: "tg_bot_token", Value: "7100:carriedvalue"}}, time.Now().Add(time.Hour))
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if got := redactor.Text("ghp_abcdefghij 7100:carriedvalue"); got != "<redacted:GH_TOKEN> <redacted:tg_bot_token>" {
		t.Errorf("Text = %q, want both masked", got)
	}
}
