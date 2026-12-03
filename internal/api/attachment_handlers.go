package api

import (
	"errors"
	"mime"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
)

type attachmentInfo struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	ContentType string    `json:"contentType"`
	Kind        string    `json:"kind"`
	Size        int       `json:"size"`
}

// downloadAttachment: GET /attachments/{attachmentID}. The file is always sent as a download of opaque
// bytes, never rendered by the browser on our origin: an attachment is whatever an SDK (or an attacker with
// a DSN) uploaded, so an HTML or SVG file must not run as part of the dashboard. Each download is audited.
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "attachmentID"))
	if err != nil {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	ctx := r.Context()
	var name string
	var data []byte
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		var sealed bool
		if err := tx.QueryRow(ctx, `SELECT name, sealed, data FROM attachments WHERE id = $1`, id).Scan(&name, &sealed, &data); err != nil {
			return err
		}
		if sealed {
			if s.keyring == nil {
				return errors.New("attachment is encrypted but ERRORLENS_ENCRYPTION_KEY is not set")
			}
			pt, err := s.keyring.Open(ctx, orgFrom(ctx).ID, data, id[:])
			if err != nil {
				return err
			}
			data = pt
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: "attachment.download",
			Target: id.String(), IP: clientIP(r)})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "attachment not found")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}
