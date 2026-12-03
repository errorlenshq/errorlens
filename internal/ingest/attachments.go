package ingest

import (
	"context"
	"mime"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/metrics"
)

const (
	MaxAttachmentSize     = 10 << 20 // one file
	maxAttachmentsPerItem = 20       // files per envelope
)

// attachment is an envelope "attachment" item waiting for its event to be accepted.
type attachment struct {
	name, contentType, kind string
	data                    []byte
}

func headerString(h map[string]any, k string) string {
	s, _ := h[k].(string)
	return s
}

// attachmentFromItem reads an attachment item, or returns nil for one that can't be kept.
func attachmentFromItem(it Item) *attachment {
	if len(it.Payload) == 0 || len(it.Payload) > MaxAttachmentSize {
		return nil
	}
	name := path.Base(strings.ReplaceAll(headerString(it.Header, "filename"), `\`, "/"))
	if name == "." || name == "/" || name == "" || !utf8.ValidString(name) {
		name = "attachment"
	}
	if len(name) > 200 {
		name = name[:200]
	}
	ct := headerString(it.Header, "content_type")
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		ct = mt
	} else {
		ct = "application/octet-stream"
	}
	kind := headerString(it.Header, "attachment_type")
	if kind == "" || len(kind) > 64 {
		kind = "event.attachment"
	}
	return &attachment{name: name, contentType: ct, kind: kind, data: it.Payload}
}

// saveAttachments stores the attachments of an accepted event, encrypted when a key is configured.
func (h *Handler) saveAttachments(ctx context.Context, key *projectKey, eventID string, list []*attachment) error {
	id, err := uuid.Parse(eventID)
	if err != nil || len(list) == 0 {
		return nil
	}
	return h.DB.InScope(ctx, db.Scope{OrgID: key.OrgID}, func(tx pgx.Tx) error {
		for _, a := range list {
			aid := uuid.New()
			data, sealed := a.data, false
			if h.Keyring != nil {
				if data, err = h.Keyring.Seal(ctx, key.OrgID, a.data, aid[:]); err != nil {
					return err
				}
				sealed = true
			}
			if _, err := tx.Exec(ctx, `INSERT INTO attachments (id, org_id, project_id, event_id, name, content_type, kind, size, sealed, data)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
				aid, key.OrgID, key.ProjectID, id, a.name, a.contentType, a.kind, len(a.data), sealed, data); err != nil {
				return err
			}
			metrics.IngestItems.WithLabelValues("attachment", "accepted").Inc()
		}
		return nil
	})
}
