// Package users is the hub's users and their sign-in sessions (ADR-0048):
// how a password is kept and checked, the one-time password a new or reset
// user starts with, the per-username throttle, and the sessions the control
// room's cookie names. The store keeps the rows; this package keeps the
// rules, so the API and the CLI cannot each arrive at their own.
package users

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/enes-alatas/rulo/internal/store"
)

// The password rules (ADR-0048): a length, and no composition rules.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 128
)

// AdminName is the owner the hub's first start creates.
const AdminName = "admin"

// OperatorName is who the operator token acts as wherever the hub names
// who did something: a message's author, a change's actor. It has no
// user, so no user may take the name and pass for the token.
const OperatorName = "operator"

// PBKDF2-SHA256 as decided: 600,000 iterations over a random 16-byte salt,
// for a 32-byte key.
const (
	hashIterations = 600_000
	saltBytes      = 16
	keyBytes       = 32
	hashScheme     = "pbkdf2-sha256"
)

// Sessions end after this long unused, or this long after sign-in, and
// their use is written at most once per touchEvery.
const (
	SessionIdle     = 14 * 24 * time.Hour
	SessionAbsolute = 30 * 24 * time.Hour
	touchEvery      = time.Minute
)

// The throttle: this many failed sign-ins in a row lock the name for
// firstLock, each further failure doubles it, up to maxLock. A name with
// no failure for throttleMemory starts over.
const (
	failuresBeforeLock = 5
	firstLock          = 30 * time.Second
	maxLock            = 15 * time.Minute
	throttleMemory     = 24 * time.Hour
)

// oneTimeAlphabet leaves out the characters a person misreads: 0 and o, 1,
// l and i.
const (
	oneTimeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	oneTimeLength   = 20
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

var (
	ErrBadName           = errors.New("a user name is 2 to 32 lowercase letters, digits, - or _, starting with a letter or digit")
	ErrReservedName      = fmt.Errorf("the name %q stands for the operator token", OperatorName)
	ErrBadRole           = errors.New("a role is owner, admin or member")
	ErrPasswordTooShort  = fmt.Errorf("a password is at least %d characters", MinPasswordLength)
	ErrPasswordTooLong   = fmt.Errorf("a password is at most %d characters", MaxPasswordLength)
	ErrPasswordReused    = errors.New("the new password is the one-time password it replaces")
	ErrBadCredentials    = errors.New("wrong username or password")
	ErrLastOwner         = errors.New("the last owner cannot be removed or made anything but an owner")
	ErrSessionNotFound   = errors.New("no such session")
	errMalformedPassword = errors.New("stored password hash is malformed")
)

// ThrottledError refuses a sign-in to a locked name, and says how long the
// lock still holds.
type ThrottledError struct{ RetryAfter time.Duration }

func (err ThrottledError) Error() string {
	return fmt.Sprintf("too many failed sign-ins; try again in %s", err.RetryAfter.Round(time.Second))
}

// Users applies the rules to the store's rows.
type Users struct {
	Store store.Store
	// Now is the clock; nil is the wall clock.
	Now func() time.Time

	// The sign-in attempts in flight, by name. They are counted here, not
	// in the store, so a hub signs people in through one Users.
	mu       sync.Mutex
	inFlight map[string]int
}

func (users *Users) now() time.Time {
	if users.Now != nil {
		return users.Now()
	}
	return time.Now()
}

// ValidPassword checks a password against the length rules.
func ValidPassword(password string) error {
	switch length := len([]rune(password)); {
	case length < MinPasswordLength:
		return ErrPasswordTooShort
	case length > MaxPasswordLength:
		return ErrPasswordTooLong
	}
	return nil
}

// ValidRole reports whether role is one of the three.
func ValidRole(role string) bool {
	return role == store.RoleOwner || role == store.RoleAdmin || role == store.RoleMember
}

// maxHashing is how many password hashes the hub works at once. Each
// takes a core for a good fraction of a second, and sign-in needs no
// credential, so without a cap a flood of sign-ins takes every core.
// One past it waits its turn, or leaves the queue unhashed once its
// request is gone, so a flood of dropped sign-ins leaves no backlog.
const maxHashing = 4

var hashing = make(chan struct{}, maxHashing)

// deriveKey is PBKDF2-SHA256, one of maxHashing at a time. It gives up
// its wait with ctx.
func deriveKey(ctx context.Context, password string, salt []byte, iterations, length int) ([]byte, error) {
	select {
	case hashing <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-hashing }()
	return pbkdf2.Key(sha256.New, password, salt, iterations, length)
}

// HashPassword keeps password as a self-describing PBKDF2 hash.
func HashPassword(ctx context.Context, password string) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := deriveKey(ctx, password, salt, hashIterations, keyBytes)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{hashScheme, strconv.Itoa(hashIterations),
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)}, "$"), nil
}

// CheckPassword reports whether password is the one encoded was made from.
func CheckPassword(ctx context.Context, encoded, password string) bool {
	ok, err := checkPassword(ctx, encoded, password)
	return err == nil && ok
}

func checkPassword(ctx context.Context, encoded, password string) (bool, error) {
	fields := strings.Split(encoded, "$")
	if len(fields) != 4 || fields[0] != hashScheme {
		return false, errMalformedPassword
	}
	iterations, err := strconv.Atoi(fields[1])
	if err != nil || iterations < 1 {
		return false, errMalformedPassword
	}
	salt, err := base64.RawStdEncoding.DecodeString(fields[2])
	if err != nil {
		return false, errMalformedPassword
	}
	want, err := base64.RawStdEncoding.DecodeString(fields[3])
	if err != nil {
		return false, errMalformedPassword
	}
	got, err := deriveKey(ctx, password, salt, iterations, len(want))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// decoyHash is checked against when a sign-in names no user, so an unknown
// name costs the same hashing as a wrong password and its timing does not
// say which names exist. Made on first use rather than at start, since it
// costs a full hashing.
var decoyHash = sync.OnceValue(func() string {
	hash, _ := HashPassword(context.Background(), "decoy password, never anyone's")
	return hash
})

// NewOneTimePassword draws a password a person can read off a terminal.
func NewOneTimePassword() (string, error) { return readableRandom(oneTimeLength) }

// readableRandom draws length characters of the one-time alphabet from
// crypto/rand: what a person can read off a screen and type again.
func readableRandom(length int) (string, error) {
	out := make([]byte, length)
	random := make([]byte, length)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	for i := range out {
		// 256 is not a multiple of the alphabet's size, so redraw the bytes
		// above the largest multiple: a plain modulo would favour the start
		// of the alphabet.
		for int(random[i]) >= 256-256%len(oneTimeAlphabet) {
			if _, err := rand.Read(random[i : i+1]); err != nil {
				return "", err
			}
		}
		out[i] = oneTimeAlphabet[int(random[i])%len(oneTimeAlphabet)]
	}
	return string(out), nil
}

// lockFor is how long failures failed sign-ins in a row lock a name.
func lockFor(failures int) time.Duration {
	if failures < failuresBeforeLock {
		return 0
	}
	lock := firstLock
	for range failures - failuresBeforeLock {
		lock *= 2
		if lock >= maxLock {
			return maxLock
		}
	}
	return lock
}

// Bootstrap creates owner admin when the hub has no users, and returns its
// one-time password; "" when there were users already.
func (users *Users) Bootstrap(ctx context.Context) (string, error) {
	existing, err := users.Store.Users().List(ctx)
	if err != nil || len(existing) > 0 {
		return "", err
	}
	return users.Add(ctx, AdminName, store.RoleOwner)
}

// Add creates a user who must change the one-time password it returns at
// first sign-in.
func (users *Users) Add(ctx context.Context, name, role string) (string, error) {
	if !nameRe.MatchString(name) {
		return "", ErrBadName
	}
	if name == OperatorName {
		return "", ErrReservedName
	}
	if !ValidRole(role) {
		return "", ErrBadRole
	}
	password, hash, err := oneTimeCredential(ctx)
	if err != nil {
		return "", err
	}
	user := &store.User{ID: newID(), Name: name, Role: role, PasswordHash: hash,
		MustChangePassword: true, CreatedAt: users.now().UnixMilli()}
	if err := users.Store.Users().Create(ctx, user); err != nil {
		return "", err
	}
	return password, nil
}

// Reset gives a user a new one-time password, which must be changed at
// their next sign-in, and ends every session they hold.
func (users *Users) Reset(ctx context.Context, name string) (string, error) {
	user, err := users.Store.Users().GetByName(ctx, name)
	if err != nil {
		return "", err
	}
	password, hash, err := oneTimeCredential(ctx)
	if err != nil {
		return "", err
	}
	if err := users.Store.Users().SetPassword(ctx, user.ID, hash, true); err != nil {
		return "", err
	}
	if err := users.Store.SignInThrottles().Clear(ctx, name); err != nil {
		return "", err
	}
	return password, users.Store.UserSessions().DeleteForUser(ctx, user.ID, "")
}

// Remove deletes a user and their sessions. The last owner stays, since a
// hub with no owner has nobody who may add one back.
func (users *Users) Remove(ctx context.Context, name string) error {
	user, err := users.Store.Users().GetByName(ctx, name)
	if err != nil {
		return err
	}
	return lastOwnerAsOurs(users.Store.Users().Delete(ctx, user.ID))
}

// SetRole changes a user's role. The last owner stays an owner, as they
// stay a user. A session reads its user's role on every request, so the
// change holds from the user's next one, and no session needs ending.
func (users *Users) SetRole(ctx context.Context, name, role string) error {
	if !ValidRole(role) {
		return ErrBadRole
	}
	user, err := users.Store.Users().GetByName(ctx, name)
	if err != nil {
		return err
	}
	return lastOwnerAsOurs(users.Store.Users().SetRole(ctx, user.ID, role))
}

// lastOwnerAsOurs words the store's refusal as this package's rule.
func lastOwnerAsOurs(err error) error {
	if errors.Is(err, store.ErrLastOwner) {
		return ErrLastOwner
	}
	return err
}

// Confirm checks that user, already signed in, knows their password, before
// a change that asks for it again. It counts as a sign-in does: a wrong one
// against the user's name, so a session is no way round the throttle, and
// a right one clears it.
func (users *Users) Confirm(ctx context.Context, user *store.User, password string) error {
	now := users.now()
	release, err := users.reserve(ctx, user.Name, now)
	if err != nil {
		return err
	}
	defer release()
	if !CheckPassword(ctx, user.PasswordHash, password) {
		return users.fail(ctx, user.Name, now)
	}
	return users.Store.SignInThrottles().Clear(ctx, user.Name)
}

func oneTimeCredential(ctx context.Context) (password, hash string, err error) {
	if password, err = NewOneTimePassword(); err != nil {
		return "", "", err
	}
	hash, err = HashPassword(ctx, password)
	return password, hash, err
}

// SignIn checks a username and password. The throttle is kept by the name
// tried, so an unknown name locks as a real one does. A locked name is
// refused with a ThrottledError, and an unknown name and a wrong password
// are both ErrBadCredentials; each answer comes after the same hashing
// work, so neither it nor its timing shows which names exist.
func (users *Users) SignIn(ctx context.Context, name, password string) (*store.User, error) {
	now := users.now()
	release, err := users.reserve(ctx, name, now)
	if err != nil {
		CheckPassword(ctx, decoyHash(), password)
		return nil, err
	}
	defer release()
	user, err := users.Store.Users().GetByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		CheckPassword(ctx, decoyHash(), password)
		return nil, users.fail(ctx, name, now)
	}
	if err != nil {
		return nil, err
	}
	ok, err := checkPassword(ctx, user.PasswordHash, password)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, users.fail(ctx, name, now)
	}
	if err := users.Store.SignInThrottles().Clear(ctx, name); err != nil {
		return nil, err
	}
	return user, nil
}

// inFlightRetry is what a sign-in refused for the attempts already in
// flight is told: they finish within a password hash, and then the lock,
// if they earned one, answers.
const inFlightRetry = time.Second

// reserve admits one attempt at name, or refuses it with a ThrottledError.
// An attempt is counted from here, before its password is hashed, so
// attempts arriving together can't all pass the check before any of them
// fails: while the failures counted plus the attempts in flight have
// reached the lock, a name takes one attempt at a time, which locks it
// again if it fails. The returned release ends the attempt; call it after
// the attempt's failure, if any, is recorded.
func (users *Users) reserve(ctx context.Context, name string, now time.Time) (release func(), err error) {
	users.mu.Lock()
	defer users.mu.Unlock()
	failures := 0
	throttle, err := users.Store.SignInThrottles().Get(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		if left := time.UnixMilli(throttle.LockedUntil).Sub(now); left > 0 {
			return nil, ThrottledError{RetryAfter: left}
		}
		failures = throttle.Failures
	}
	inFlight := users.inFlight[name]
	if inFlight > 0 && failures+inFlight >= failuresBeforeLock {
		return nil, ThrottledError{RetryAfter: inFlightRetry}
	}
	if users.inFlight == nil {
		users.inFlight = map[string]int{}
	}
	users.inFlight[name]++
	return func() {
		users.mu.Lock()
		defer users.mu.Unlock()
		if users.inFlight[name]--; users.inFlight[name] == 0 {
			delete(users.inFlight, name)
		}
	}, nil
}

// fail counts a failed attempt against name, locks it once the count
// calls for it, and returns ErrBadCredentials. A name no user could have
// is not kept: the name rule is no secret, and a stranger's arbitrary
// strings would otherwise each take a row.
func (users *Users) fail(ctx context.Context, name string, now time.Time) error {
	if !nameRe.MatchString(name) {
		return ErrBadCredentials
	}
	failures, err := users.Store.SignInThrottles().Fail(ctx, name, now.UnixMilli())
	if err != nil {
		return err
	}
	if lock := lockFor(failures); lock > 0 {
		if err := users.Store.SignInThrottles().Lock(ctx, name, now.Add(lock).UnixMilli()); err != nil {
			return err
		}
	}
	return ErrBadCredentials
}

// ChangePassword sets user's password to next. Once no change is due,
// current must be the password it replaces, and a wrong one counts against
// the name as a failed sign-in does, so a session cannot be used to guess
// the password without limit. While one is due, the session asking has
// just proved the one-time password, so current is not asked for again,
// and next may not be that same password. Every session the user holds
// but keepSession ends.
func (users *Users) ChangePassword(ctx context.Context, user *store.User, current, next, keepSession string) error {
	if !user.MustChangePassword {
		if err := users.Confirm(ctx, user, current); err != nil {
			return err
		}
	}
	if err := ValidPassword(next); err != nil {
		return err
	}
	if user.MustChangePassword && CheckPassword(ctx, user.PasswordHash, next) {
		return ErrPasswordReused
	}
	hash, err := HashPassword(ctx, next)
	if err != nil {
		return err
	}
	if err := users.Store.Users().SetPassword(ctx, user.ID, hash, false); err != nil {
		return err
	}
	user.PasswordHash, user.MustChangePassword = hash, false
	if err := users.Store.SignInThrottles().Clear(ctx, user.Name); err != nil {
		return err
	}
	return users.Store.UserSessions().DeleteForUser(ctx, user.ID, sha256Hex(keepSession))
}

// StartSession opens a session for userID and returns the ID the cookie
// carries.
func (users *Users) StartSession(ctx context.Context, userID string) (string, error) {
	return users.startSession(ctx, &store.UserSession{UserID: userID})
}

// StartTokenSession opens a session for the operator token, which belongs
// to no user and ends when the token changes, and returns the ID the
// cookie carries.
func (users *Users) StartTokenSession(ctx context.Context, operatorToken string) (string, error) {
	return users.startSession(ctx, &store.UserSession{TokenHash: sha256Hex(operatorToken)})
}

func (users *Users) startSession(ctx context.Context, session *store.UserSession) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	id := base64.RawURLEncoding.EncodeToString(raw)
	now := users.now().UnixMilli()
	session.IDHash, session.CreatedAt, session.LastSeenAt = sha256Hex(id), now, now
	return id, users.Store.UserSessions().Create(ctx, session)
}

// Session finds the session a cookie names and its user, nil for a token
// session. One unused past the idle limit, or older than the absolute
// limit, or a token session opened with a token other than operatorToken,
// ends here and is ErrSessionNotFound like one that never existed.
func (users *Users) Session(ctx context.Context, id, operatorToken string) (*store.UserSession, *store.User, error) {
	if id == "" {
		return nil, nil, ErrSessionNotFound
	}
	session, err := users.Store.UserSessions().Get(ctx, sha256Hex(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	now := users.now()
	tokenChanged := session.UserID == "" && (session.TokenHash == "" ||
		subtle.ConstantTimeCompare([]byte(session.TokenHash), []byte(sha256Hex(operatorToken))) != 1)
	if tokenChanged || expired(session, now) {
		_ = users.Store.UserSessions().Delete(ctx, session.IDHash)
		return nil, nil, ErrSessionNotFound
	}
	if now.Sub(time.UnixMilli(session.LastSeenAt)) >= touchEvery {
		if err := users.Store.UserSessions().Touch(ctx, session.IDHash, now.UnixMilli()); err != nil {
			return nil, nil, err
		}
	}
	if session.UserID == "" {
		return session, nil, nil
	}
	user, err := users.Store.Users().Get(ctx, session.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrSessionNotFound
	}
	return session, user, err
}

// SessionLive reports whether the session a cookie names is still open:
// not ended, not unused past the idle limit, not older than the absolute
// limit. Unlike Session it writes nothing, so an open stream asking every
// minute keeps no idle session alive (#787).
func (users *Users) SessionLive(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	session, err := users.Store.UserSessions().Get(ctx, sha256Hex(id))
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !expired(session, users.now()), nil
}

// expired reports whether session has gone unused past the idle limit or
// is older than the absolute limit at now.
func expired(session *store.UserSession, now time.Time) bool {
	return now.Sub(time.UnixMilli(session.LastSeenAt)) > SessionIdle ||
		now.Sub(time.UnixMilli(session.CreatedAt)) > SessionAbsolute
}

// EndSession ends the session a cookie names and returns whose it was: ""
// for a token session, or one already gone, which is no error.
func (users *Users) EndSession(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	session, err := users.Store.UserSessions().Get(ctx, sha256Hex(id))
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return session.UserID, users.Store.UserSessions().Delete(ctx, session.IDHash)
}

// sha256Hex is how a session ID, and the token a token session was opened
// with, are kept: "" stays "".
func sha256Hex(secret string) string {
	if secret == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// Sweep forgets what has run out, which nothing else would remove: the
// sessions past either limit whose cookie never came back, and the
// throttle counts of names with no failure for throttleMemory.
func (users *Users) Sweep(ctx context.Context) error {
	now := users.now()
	if _, err := users.Store.UserSessions().DeleteExpired(ctx,
		now.Add(-SessionIdle).UnixMilli(), now.Add(-SessionAbsolute).UnixMilli()); err != nil {
		return err
	}
	_, err := users.Store.SignInThrottles().DeleteBefore(ctx, now.Add(-throttleMemory).UnixMilli())
	return err
}

func newID() string {
	raw := make([]byte, 16)
	_, _ = rand.Read(raw)
	raw[6] = (raw[6] & 0x0f) | 0x40
	raw[8] = (raw[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", raw[0:4], raw[4:6], raw[6:8], raw[8:10], raw[10:16])
}
