package loop

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/enes-alatas/rulo/internal/claude"
	"github.com/enes-alatas/rulo/internal/store"
)

// modelListEvery is how often a Claude login's model list is read when
// the reads are on (ADR-0076).
const modelListEvery = 24 * time.Hour

// modelListRetry is how often, at most, the hub tries a login whose list
// is due: the hourly look, which also retries a read that failed.
const modelListRetry = time.Hour

// Bounds on what a list may put in front of the room. The list is
// Anthropic's and untrusted, so it is checked before it is kept.
const (
	maxListedModels     = 200
	maxListedWindow     = 100_000_000
	maxListedNameLength = 100
)

// listedID is the shape a listed model's id must have to be kept: what
// the CLI's --model takes from Anthropic's own ids, with no whitespace,
// no leading dash and nothing to read as markup.
var listedID = regexp.MustCompile(`^[a-z0-9][a-z0-9._:@-]{0,199}$`)

// ReadModelList reads the models the account behind a login's token can
// run. claude.ListModels does it against Anthropic's API.
type ReadModelList func(ctx context.Context, token string) ([]claude.APIModel, error)

// ModelLists keeps the model list of each Claude login the hub holds:
// read from Anthropic's documented list with the login's own token, once
// a day and when the operator asks, so a new model is offered without a
// release (ADR-0076). Only a token the hub keeps is used; the host CLI's
// own login, which bare loops run on, is never read.
type ModelLists struct {
	settings store.SettingsStore
	logins   store.ClaudeLoginStore
	token    func(ctx context.Context, login string) (string, error)
	read     ReadModelList
	log      *slog.Logger
	// changed runs after a read is kept, so the control room's dropdowns
	// learn it.
	changed func(ctx context.Context)

	mu      sync.Mutex // one read at a time, so a newer record is never overwritten by an older
	lastTry map[string]time.Time
}

// NewModelLists returns the keeper that reads each login's list with read,
// the token of each from st.
func NewModelLists(st store.Store, read ReadModelList, log *slog.Logger) *ModelLists {
	return &ModelLists{
		settings: st.Settings(),
		logins:   st.ClaudeLogins(),
		token:    func(ctx context.Context, login string) (string, error) { return ClaudeTokenFor(ctx, st, login) },
		read:     read,
		log:      log,
		changed:  func(context.Context) {},
		lastTry:  map[string]time.Time{},
	}
}

// ErrModelListsOff is a read asked for while the operator has the model
// lists turned off.
var ErrModelListsOff = errors.New("model lists are turned off")

// On reports whether the model lists are on: read, offered and used for
// context windows. They are unless the operator has turned them off.
func (lists *ModelLists) On(ctx context.Context) (bool, error) {
	raw, err := lists.settings.Get(ctx, store.SettingModelListReadDaily)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return raw != "off", nil
}

// SetOn turns the model lists on or off. Off, the hub makes no read and
// offers no listed model, and a loop's context window comes from the
// release's table alone; the lists already read are kept for when they
// are turned on again.
func (lists *ModelLists) SetOn(ctx context.Context, on bool) error {
	value := "on"
	if !on {
		value = "off"
	}
	if err := lists.settings.Set(ctx, store.SettingModelListReadDaily, value); err != nil {
		return err
	}
	lists.learnWindows(ctx)
	lists.changed(ctx)
	return nil
}

// Read reads the login named login's list now, "" or "default" for the
// default, and keeps it: a failed read keeps the last good list and says
// why it failed. It returns the record kept. ErrNotFound for a login
// other than the default the hub doesn't hold, and ErrModelListsOff while
// the lists are off.
func (lists *ModelLists) Read(ctx context.Context, login string) (store.ModelListRecord, error) {
	if isDefaultLogin(login) {
		login = store.DefaultClaudeLogin
	} else if _, err := lists.logins.Get(ctx, login); err != nil {
		return store.ModelListRecord{}, err
	}
	on, err := lists.On(ctx)
	if err != nil {
		return store.ModelListRecord{}, err
	}
	if !on {
		return store.ModelListRecord{}, ErrModelListsOff
	}
	lists.mu.Lock()
	defer lists.mu.Unlock()
	return lists.readLocked(ctx, login, time.Now())
}

func (lists *ModelLists) readLocked(ctx context.Context, login string, now time.Time) (store.ModelListRecord, error) {
	lists.lastTry[login] = now
	kept, held, err := lists.records(ctx)
	if err != nil {
		return store.ModelListRecord{}, err
	}
	record := kept[login]
	token, err := lists.token(ctx, login)
	switch {
	case err != nil:
		return store.ModelListRecord{}, err
	case token == "":
		record.Error = store.ModelListSignedOut
	default:
		listed, err := lists.read(ctx, token)
		switch {
		case errors.Is(err, claude.ErrModelsRefused):
			lists.log.Warn("model list: the API refused the login's token", "login", login, "err", err)
			record.Error = store.ModelListRefused
		case err != nil:
			lists.log.Warn("model list: not read", "login", login, "err", err)
			record.Error = store.ModelListUnreachable
		default:
			record = store.ModelListRecord{ReadAt: now.UnixMilli(), Models: checkedModels(listed, now)}
		}
	}
	if record.Models == nil {
		record.Models = []store.ListedModel{}
	}
	kept[login] = record
	if err := lists.keep(ctx, kept, held); err != nil {
		return store.ModelListRecord{}, err
	}
	lists.learnWindows(ctx)
	lists.changed(ctx)
	return record, nil
}

// checkedModels is what of a list the hub keeps: each model with an id of
// listedID's shape, not retired by now, once, with its name made plain
// and its window kept only when it is a plausible size. At most
// maxListedModels, in the list's order.
func checkedModels(listed []claude.APIModel, now time.Time) []store.ListedModel {
	kept := []store.ListedModel{}
	seen := map[string]bool{}
	for _, model := range listed {
		if len(kept) == maxListedModels {
			break
		}
		if !listedID.MatchString(model.ID) || seen[model.ID] || model.Retired(now) {
			continue
		}
		seen[model.ID] = true
		window := model.MaxInputTokens
		if window <= 0 || window > maxListedWindow {
			window = 0
		}
		kept = append(kept, store.ListedModel{ID: model.ID, DisplayName: plainName(model.DisplayName, model.ID), ContextWindow: window})
	}
	return kept
}

// plainName is a listed model's name as the room may show it: one line,
// no control or format characters, at most maxListedNameLength runes, and the id
// when nothing is left.
func plainName(name, id string) string {
	// a format character, such as a right-to-left override or a
	// zero-width joiner, could make the name read unlike what it holds
	name = strings.Map(func(char rune) rune {
		if unicode.Is(unicode.Cf, char) {
			return -1
		}
		return char
	}, name)
	name = strings.Join(strings.FieldsFunc(name, func(char rune) bool { return unicode.IsSpace(char) || unicode.IsControl(char) }), " ")
	if runes := []rune(name); len(runes) > maxListedNameLength {
		name = string(runes[:maxListedNameLength])
	}
	if name == "" {
		return id
	}
	return name
}

// Run reads every login's list when it is due, now and at each hourly
// look, until ctx ends: a login whose last good read is a day old, or
// that has never been read, tried at most once an hour so a failing read
// is retried without hammering the API.
func (lists *ModelLists) Run(ctx context.Context) {
	lists.learnWindows(ctx)
	ticker := time.NewTicker(modelListRetry)
	defer ticker.Stop()
	for {
		lists.readDue(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// readDue reads each login whose list is due at now.
func (lists *ModelLists) readDue(ctx context.Context, now time.Time) {
	on, err := lists.On(ctx)
	if err != nil || !on {
		return
	}
	lists.mu.Lock()
	defer lists.mu.Unlock()
	kept, held, err := lists.records(ctx)
	if err != nil {
		lists.log.Error("model list: read the kept lists", "err", err)
		return
	}
	for _, login := range held {
		if now.Sub(time.UnixMilli(kept[login.name].ReadAt)) < modelListEvery || now.Sub(lists.lastTry[login.name]) < modelListRetry {
			continue
		}
		if _, err := lists.readLocked(ctx, login.name, now); err != nil {
			lists.log.Error("model list: keep the read", "login", login.name, "err", err)
		}
	}
}

// heldLogin is a login the hub keeps a list for, with what tells it from
// an earlier login of its name: when it was added, and the account its
// sign-in is of, "" for none.
type heldLogin struct {
	name      string
	createdAt int64
	account   string
}

// heldLogins is every login the hub keeps a list for: the default first,
// whether or not a login of that name is held, since a stored setup-token
// stands in for it, and the rest by name.
func (lists *ModelLists) heldLogins(ctx context.Context) ([]heldLogin, error) {
	all, err := lists.logins.List(ctx)
	if err != nil {
		return nil, err
	}
	held := []heldLogin{{name: store.DefaultClaudeLogin}}
	for _, login := range all {
		entry := heldLogin{name: login.Name, createdAt: login.CreatedAt, account: login.Account.AccountUUID}
		if login.Name == store.DefaultClaudeLogin {
			held[0] = entry
		} else {
			held = append(held, entry)
		}
	}
	return held, nil
}

// readFor reports whether record was read for login, and not for an
// earlier login of its name or another account signed in to it since.
// A login signed out since its read still has its list.
func readFor(record store.ModelListRecord, login heldLogin) bool {
	return record.LoginCreatedAt == login.createdAt &&
		(record.AccountUUID == "" || login.account == "" || record.AccountUUID == login.account)
}

// LoginModelList is one login's list as the control room reads it.
// Checked is which login was read, always LoginCheckedStored: the host
// CLI's own login is never read (ADR-0076).
type LoginModelList struct {
	Name    string            `json:"name"`
	ReadAt  int64             `json:"read_at"`
	Error   string            `json:"error"`
	Checked string            `json:"checked"`
	Models  []ListedModelView `json:"models"`
}

// ListedModelView is a listed model with whether the release's price
// table has it: a model it lacks has its cost shown as unknown.
type ListedModelView struct {
	store.ListedModel
	Priced bool `json:"priced"`
}

// View is every login's list, the default first and the rest by name,
// and whether the lists are on. Off, no list is offered.
func (lists *ModelLists) View(ctx context.Context) (on bool, view []LoginModelList, err error) {
	view = []LoginModelList{}
	if on, err = lists.On(ctx); err != nil || !on {
		return on, view, err
	}
	kept, held, err := lists.records(ctx)
	if err != nil {
		return on, nil, err
	}
	for _, login := range held {
		record := kept[login.name]
		entry := LoginModelList{Name: login.name, ReadAt: record.ReadAt, Error: record.Error,
			Checked: store.LoginCheckedStored, Models: []ListedModelView{}}
		for _, model := range record.Models {
			entry.Models = append(entry.Models, ListedModelView{ListedModel: model, Priced: claude.Priced(model.ID)})
		}
		view = append(view, entry)
	}
	return on, view, nil
}

// records reads the kept list of every login the hub holds, by name, and
// those logins. A list read for an earlier login of a name, or for
// another account than the one signed in to it now, isn't the login's:
// it reads as never read, so a removed login's list never shows under a
// new one, and its windows are not used (ADR-0076).
func (lists *ModelLists) records(ctx context.Context) (map[string]store.ModelListRecord, []heldLogin, error) {
	held, err := lists.heldLogins(ctx)
	if err != nil {
		return nil, nil, err
	}
	stored := map[string]store.ModelListRecord{}
	raw, err := lists.settings.Get(ctx, store.SettingModelLists)
	switch {
	case errors.Is(err, store.ErrNotFound) || (err == nil && raw == ""):
	case err != nil:
		return nil, nil, err
	default:
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			return nil, nil, err
		}
	}
	kept := map[string]store.ModelListRecord{}
	for _, login := range held {
		if record, ok := stored[login.name]; ok && readFor(record, login) {
			kept[login.name] = record
		}
	}
	return kept, held, nil
}

// keep stores kept, the lists of the logins in held, each marked as
// read for its login.
func (lists *ModelLists) keep(ctx context.Context, kept map[string]store.ModelListRecord, held []heldLogin) error {
	marked := map[string]store.ModelListRecord{}
	for _, login := range held {
		record, ok := kept[login.name]
		if !ok {
			continue
		}
		record.LoginCreatedAt = login.createdAt
		if login.account != "" {
			record.AccountUUID = login.account
		}
		marked[login.name] = record
	}
	raw, err := json.Marshal(marked)
	if err != nil {
		return err
	}
	return lists.settings.Set(ctx, store.SettingModelLists, string(raw))
}

// learnWindows hands ContextLimit the windows of every kept list while
// the lists are on, and none while they are off.
func (lists *ModelLists) learnWindows(ctx context.Context) {
	windows := map[string]int{}
	if on, err := lists.On(ctx); err == nil && on {
		kept, _, err := lists.records(ctx)
		if err != nil {
			lists.log.Error("model list: read the kept lists", "err", err)
		}
		for _, record := range kept {
			for _, model := range record.Models {
				if model.ContextWindow > 0 {
					windows[model.ID] = max(windows[model.ID], model.ContextWindow)
				}
			}
		}
	}
	listedWindows.set(windows)
}
