package route

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/enes-alatas/rulo/internal/attach"
	"github.com/enes-alatas/rulo/internal/redact"
	"github.com/enes-alatas/rulo/internal/runtime"
	"github.com/enes-alatas/rulo/internal/store"
)

// memAttachments is an attachment table in memory.
type memAttachments struct {
	store.AttachmentStore
	rows []*store.Attachment
}

func (table *memAttachments) Insert(_ context.Context, attachment *store.Attachment) error {
	attachment.ID = int64(len(table.rows) + 1)
	table.rows = append(table.rows, attachment)
	return nil
}

func (table *memAttachments) Expire(_ context.Context, cutoff, removedAt int64) ([]*store.Attachment, error) {
	var out []*store.Attachment
	for _, row := range table.rows {
		if row.RemovedAt == 0 && row.Path != "" && row.CreatedAt < cutoff {
			row.RemovedAt = removedAt
			out = append(out, row)
		}
	}
	return out, nil
}

func (table *memAttachments) ExpireUnsent(_ context.Context, cutoff, removedAt int64) ([]*store.Attachment, error) {
	var out []*store.Attachment
	for _, row := range table.rows {
		if row.MessageID == 0 && row.RemovedAt == 0 && row.Path != "" && row.CreatedAt < cutoff {
			row.RemovedAt = removedAt
			out = append(out, row)
		}
	}
	return out, nil
}

type attachmentsOnly struct {
	store.Store
	table *memAttachments
}

func (fake attachmentsOnly) Attachments() store.AttachmentStore { return fake.table }

func testRouter(t *testing.T) (*Router, *memAttachments, *attach.Files) {
	t.Helper()
	table := &memAttachments{}
	router := New(attachmentsOnly{table: table}, nil, nil, nil)
	files, err := attach.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	router.SetFiles(files, nil)
	return router, table, files
}

func fetching(body string) func(context.Context) (io.ReadCloser, error) {
	return func(context.Context) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
}

func TestEveryAttachmentIsRecordedKeptOrNot(t *testing.T) {
	router, _, files := testRouter(t)
	rows := router.keepAttachments(context.Background(), 7, []InboundAttachment{
		{Name: "notes.txt", Fetch: fetching("hello")},
		{Name: "huge.png", Size: attach.MaxSize + 1, Fetch: func(context.Context) (io.ReadCloser, error) {
			t.Error("an attachment declared over the limit was fetched")
			return nil, errors.New("unreachable")
		}},
		{Name: "gone.pdf", Fetch: func(context.Context) (io.ReadCloser, error) { return nil, errors.New("404") }},
		{Name: "locked.png", Fetch: func(context.Context) (io.ReadCloser, error) {
			return nil, fmt.Errorf("sign-in page: %w", ErrNoFileAccess)
		}},
	})
	if len(rows) != 4 {
		t.Fatalf("recorded %d, want all 4", len(rows))
	}
	if rows[0].Path == "" || rows[0].MessageID != 7 || rows[0].CreatedAt == 0 {
		t.Errorf("kept file row: %+v", rows[0])
	}
	if body, err := os.ReadFile(files.Path(rows[0].Path)); err != nil || string(body) != "hello" {
		t.Errorf("kept file reads %q, %v", body, err)
	}
	if rows[1].NotKept != store.NotKeptTooLarge || rows[1].Kind != store.AttachmentImage {
		t.Errorf("over-limit row: %+v", rows[1])
	}
	if rows[2].NotKept != store.NotKeptFailed || rows[2].Path != "" {
		t.Errorf("failed-fetch row: %+v", rows[2])
	}
	// an app that may not read files says so, since only the operator can fix it (#480)
	if rows[3].NotKept != store.NotKeptMissingScope || rows[3].Path != "" {
		t.Errorf("no-file-access row: %+v", rows[3])
	}
}

func TestExpiryRemovesTheFileAndKeepsTheRow(t *testing.T) {
	router, table, files := testRouter(t)
	rows := router.keepAttachments(context.Background(), 1, []InboundAttachment{{Name: "a.txt", Fetch: fetching("a")}})
	rows[0].CreatedAt = 1 // kept long ago

	expired, err := router.ExpireAttachments(context.Background())
	if err != nil || expired != 1 {
		t.Fatalf("expired %d, %v; want 1", expired, err)
	}
	if _, err := os.Stat(files.Path(rows[0].Path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the expired file is still there: %v", err)
	}
	if len(table.rows) != 1 || table.rows[0].RemovedAt == 0 {
		t.Errorf("the row should stay, marked removed: %+v", table.rows)
	}
}

func TestAFileNameIsRedactedBeforeAnythingIsDerivedFromIt(t *testing.T) {
	router, _, _ := testRouter(t)
	router.redactName = func(name string) string { return strings.ReplaceAll(name, "tok:en", "<redacted:T>") }
	rows := router.keepAttachments(context.Background(), 1, []InboundAttachment{
		{Name: "a-tok:en.txt", Fetch: fetching("a")},
		{Name: "b-tok:en.bin", Size: attach.MaxSize + 1},
	})
	for _, row := range rows {
		for field, value := range map[string]string{"name": row.Name, "path": row.Path} {
			if strings.Contains(value, "tok") {
				t.Errorf("%s %q carries the secret", field, value)
			}
		}
	}
	if !strings.HasSuffix(rows[0].Path, "-a-_redacted_T_.txt") {
		t.Errorf("kept as %q", rows[0].Path)
	}
}

// workstation is a loop's files, or the error reading one gives.
type workstation map[string]any

func (files workstation) GetFile(_ context.Context, _ *store.Loop, path string, limit int64) ([]byte, error) {
	switch value := files[path].(type) {
	case string:
		if int64(len(value)) > limit {
			return nil, runtime.ErrFileTooLarge
		}
		return []byte(value), nil
	case error:
		return nil, value
	}
	return nil, runtime.ErrNoSuchFile
}

func TestASentFileIsRefusedForEachReasonTheLoopCanCorrect(t *testing.T) {
	router, _, files := testRouter(t)
	router.redactName = func(text string) string { return strings.ReplaceAll(text, "hunter2hunter2", "<redacted:PW>") }
	router.SetWorkstations(workstation{
		"shot.png":   "png bytes",
		"creds.txt":  "password=hunter2hunter2",
		"../x":       runtime.ErrNotOwned,
		"dir":        runtime.ErrNotAFile,
		"huge.bin":   runtime.ErrFileTooLarge,
		"cloud.txt":  runtime.ErrUnsupported,
		"broken.txt": errors.New("docker exec: container is not running"),
	})
	bare := &store.Loop{ID: "l1", WorkspacePath: "/w"}
	send := func(from *store.Loop, destination, path string) (*store.Attachment, *SendError, error) {
		return router.keepSent(context.Background(), SendRequest{From: from, Destination: destination, Attach: path})
	}

	for path, code := range map[string]string{
		"../x":      ErrAttachmentNotOwned,
		"nope.txt":  ErrAttachmentNotFound,
		"dir":       ErrAttachmentNotFound,
		"huge.bin":  ErrAttachmentTooLarge,
		"cloud.txt": ErrAttachmentUnavailable,
		"creds.txt": ErrSecretInAttachment,
	} {
		kept, serr, err := send(bare, store.ConversationOwnerDM, path)
		if err != nil || serr == nil || serr.Code != code || kept != nil {
			t.Errorf("%s: kept %v, refusal %v, err %v; want %s", path, kept, serr, err, code)
		}
	}
	if _, serr, err := send(bare, store.ConversationOwnerDM, "broken.txt"); serr != nil || err == nil {
		t.Errorf("a workstation that cannot be read is the hub's fault, not the loop's: %v, %v", serr, err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(files.Path("x"))); len(entries) != 0 {
		t.Errorf("a refused file was kept: %v", entries)
	}

	kept, serr, err := send(bare, store.ConversationOwnerDM, "shot.png")
	if err != nil || serr != nil || kept == nil || kept.Name != "shot.png" {
		t.Fatalf("kept %+v, %v, %v", kept, serr, err)
	}
	if body, err := os.ReadFile(files.Path(kept.Path)); err != nil || string(body) != "png bytes" {
		t.Errorf("the kept copy reads %q, %v", body, err)
	}
}

// An upload the operator never sends goes after UploadWait, and one a
// message took stays for the whole retention.
func TestAnUnsentUploadExpiresAndASentOneStays(t *testing.T) {
	router, table, files := testRouter(t)
	unsent, err := router.KeepUpload(context.Background(), strings.NewReader("draft"), "draft.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	sent, err := router.KeepUpload(context.Background(), strings.NewReader("final"), "final.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	sent.MessageID = 3 // a message claimed it
	unsent.CreatedAt -= UploadWait.Milliseconds() + 1
	sent.CreatedAt -= UploadWait.Milliseconds() + 1

	if expired, err := router.ExpireAttachments(context.Background()); err != nil || expired != 1 {
		t.Fatalf("expired %d, %v; want the unsent upload", expired, err)
	}
	if _, err := os.Stat(files.Path(unsent.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the unsent upload's file is still there: %v", err)
	}
	if _, err := os.Stat(files.Path(sent.Path)); err != nil || len(table.rows) != 2 || sent.RemovedAt != 0 {
		t.Errorf("the sent upload went too: %v, %+v", err, sent)
	}
}

// A known secret a line break splits is still found: base64 wrapped at 76
// columns, as base64 writes it, or a hex dump spaced by byte. The real
// redactor matches the encodings; this checks what the router gives it
// (#912).
func TestASentFileWithASecretSplitAcrossLinesIsRefused(t *testing.T) {
	router, _, _ := testRouter(t)
	// synthetic, long enough that its base64 crosses a 76-column break
	secret := "sk-ant-oat01-" + strings.Repeat("fixture", 13)
	redactor := redact.New(redact.Fixed{{Name: "claude_token", Value: secret}}, time.Hour)
	if err := redactor.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	router.redactName = redactor.Text
	encoded := base64.StdEncoding.EncodeToString([]byte("CLAUDE_CODE_OAUTH_TOKEN=" + secret + "\n"))
	var wrapped strings.Builder
	for len(encoded) > 76 {
		wrapped.WriteString(encoded[:76] + "\n")
		encoded = encoded[76:]
	}
	wrapped.WriteString(encoded + "\n")
	var spaced strings.Builder
	for _, b := range []byte(secret) {
		fmt.Fprintf(&spaced, "%02x ", b)
	}
	router.SetWorkstations(workstation{
		"env.b64":   wrapped.String(),
		"dump.hex":  spaced.String(),
		"notes.txt": "a line\nand another, with no secret in either\n",
	})
	bare := &store.Loop{ID: "l1", WorkspacePath: "/w"}
	for _, path := range []string{"env.b64", "dump.hex"} {
		kept, serr, err := router.keepSent(context.Background(), SendRequest{From: bare, Destination: store.ConversationOwnerDM, Attach: path})
		if err != nil || serr == nil || serr.Code != ErrSecretInAttachment || kept != nil {
			t.Errorf("%s: kept %v, refusal %v, err %v; want it refused for its secret", path, kept, serr, err)
		}
	}
	if kept, serr, err := router.keepSent(context.Background(), SendRequest{From: bare, Destination: store.ConversationOwnerDM, Attach: "notes.txt"}); err != nil || serr != nil || kept == nil {
		t.Errorf("a file with no secret across its lines: kept %v, refusal %v, err %v", kept, serr, err)
	}
}
