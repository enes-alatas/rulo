package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// modelsEndpoint is Anthropic's documented model list. A claude.ai login's
// own token reads it (#2002). It is the one call the hub makes with a
// login's token to learn its models, and the CLI's undocumented account
// response is never read for them (ADR-0076).
const modelsEndpoint = "/v1/models"

// Bounds on the list: a page of models, how many pages are read, the most
// bytes one page may run to, and how long one page may take. An account
// lists a few dozen models.
const (
	modelsPage     = 1000
	modelsPages    = 4
	modelsMaxBytes = 1 << 20
	modelsTimeout  = 15 * time.Second
)

// ErrModelsRefused is a model list the API refused to the token: 401 or
// 403, a login signed out or without the scope.
var ErrModelsRefused = errors.New("the API refused the login's token")

// APIModel is one model as Anthropic's list gives it, as much of it as the
// hub reads. Every field is untrusted until the hub checks it.
type APIModel struct {
	ID             string `json:"id"`
	DisplayName    string `json:"display_name"`
	MaxInputTokens int    `json:"max_input_tokens"`
	// Lifecycle is "active" or "deprecated"; RetiresAt, an RFC 3339 time
	// or "", is when a deprecated model stops answering.
	Lifecycle string `json:"lifecycle"`
	RetiresAt string `json:"retires_at"`
}

// Retired reports whether the model has stopped answering by now: a
// deprecated model whose retirement time has passed.
func (model APIModel) Retired(now time.Time) bool {
	if model.Lifecycle != "deprecated" || model.RetiresAt == "" {
		return false
	}
	retires, err := time.Parse(time.RFC3339, model.RetiresAt)
	return err == nil && !now.Before(retires)
}

// modelsAnswer is one page of the list.
type modelsAnswer struct {
	Data    []APIModel `json:"data"`
	HasMore bool       `json:"has_more"`
	LastID  string     `json:"last_id"`
}

// ListModels reads the models the account behind token can run, from the
// API at base, in the order the API lists them. It is ErrModelsRefused
// for a token the API refuses; any other failure is an error naming the
// endpoint and the status, never the answer's text, which is the API's
// and not the hub's to repeat.
func ListModels(ctx context.Context, base, token string) ([]APIModel, error) {
	var listed []APIModel
	afterID := ""
	for range modelsPages {
		page, err := modelsPageOf(ctx, base, token, afterID)
		if err != nil {
			return nil, err
		}
		listed = append(listed, page.Data...)
		if !page.HasMore || len(page.Data) == 0 || page.LastID == "" {
			break
		}
		afterID = page.LastID
	}
	return listed, nil
}

func modelsPageOf(ctx context.Context, base, token, afterID string) (modelsAnswer, error) {
	var page modelsAnswer
	query := url.Values{"limit": {fmt.Sprint(modelsPage)}}
	if afterID != "" {
		query.Set("after_id", afterID)
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+modelsEndpoint+"?"+query.Encode(), nil)
	if err != nil {
		return page, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	resp, err := modelsClient.Do(req)
	if err != nil {
		// a *url.Error's text carries the request's URL, whose after_id
		// came from the API's last answer: only the cause is kept
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return page, fmt.Errorf("listing models: %s couldn't be reached: %w", modelsEndpoint, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, modelsMaxBytes+1))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return page, fmt.Errorf("listing models: %s answered %d: %w", modelsEndpoint, resp.StatusCode, ErrModelsRefused)
	case resp.StatusCode != http.StatusOK:
		return page, fmt.Errorf("listing models: %s answered %d", modelsEndpoint, resp.StatusCode)
	case err != nil:
		return page, fmt.Errorf("listing models: reading the answer: %w", err)
	case len(raw) > modelsMaxBytes:
		return page, fmt.Errorf("listing models: the answer ran over %d bytes", modelsMaxBytes)
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return page, fmt.Errorf("listing models: an answer it can't read: %w", err)
	}
	return page, nil
}

// modelsClient follows no redirect: the call carries the login's token,
// and the API has no reason to send it elsewhere.
var modelsClient = &http.Client{
	Timeout:       modelsTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
