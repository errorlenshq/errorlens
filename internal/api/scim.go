package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/audit"
	"github.com/errorlenshq/errorlens/internal/auth"
	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/mail"
)

// SCIM 2.0 (RFC 7643/7644) user provisioning. An identity provider (Okta, Entra ID, OneLogin, …) creates,
// deactivates and deletes an organization's members with the organization's SCIM token.
//
// Safe on a shared server: a new user is *invited* by email, exactly like an admin invitation, so a SCIM
// token can never attach someone else's existing account to the organization. Deactivating or deleting a
// user removes their membership (owners are never removed through SCIM) and revokes pending invitations.

const (
	scimUserSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
)

type scimOrgKey struct{}

type scimOrg struct {
	ID   uuid.UUID
	Name string
}

func scimError(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"schemas": []string{scimErrorSchema}, "status": strconv.Itoa(status), "detail": detail})
}

func scimJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/scim+json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// scimAuth resolves the organization from the bearer token.
func (s *Server) scimAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(tok) < 20 || len(tok) > 200 {
			scimError(w, http.StatusUnauthorized, "a SCIM bearer token is required")
			return
		}
		var o scimOrg
		err := s.db.System(r.Context(), func(tx pgx.Tx) error {
			return tx.QueryRow(r.Context(), `SELECT id, name FROM organizations WHERE scim_token_hash = $1`, auth.HashToken(tok)).Scan(&o.ID, &o.Name)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			scimError(w, http.StatusUnauthorized, "invalid SCIM token")
			return
		}
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), scimOrgKey{}, &o)))
	})
}

func (s *Server) scimRoutes(r chi.Router) {
	r.Use(limitBody(1<<20, 1<<20))
	r.Use(s.scimAuth)
	r.Get("/ServiceProviderConfig", func(w http.ResponseWriter, _ *http.Request) {
		scimJSON(w, 200, map[string]any{
			"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
			"patch":          map[string]bool{"supported": true},
			"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
			"filter":         map[string]any{"supported": true, "maxResults": 200},
			"changePassword": map[string]bool{"supported": false},
			"sort":           map[string]bool{"supported": false},
			"etag":           map[string]bool{"supported": false},
			"authenticationSchemes": []map[string]string{{"type": "oauthbearertoken", "name": "Bearer token",
				"description": "The organization's SCIM token from Settings → Security."}},
		})
	})
	r.Get("/Users", s.scimListUsers)
	r.Post("/Users", s.scimCreateUser)
	r.Get("/Users/{id}", s.scimGetUser)
	r.Put("/Users/{id}", s.scimReplaceUser)
	r.Patch("/Users/{id}", s.scimPatchUser)
	r.Delete("/Users/{id}", s.scimDeleteUser)
}

type scimUser struct {
	ID          uuid.UUID
	Email       string
	ExternalID  string
	DisplayName string
	Active      bool
	Member      bool
	Created     time.Time
	Updated     time.Time
}

func (s *Server) scimResource(u scimUser) map[string]any {
	return map[string]any{
		"schemas":     []string{scimUserSchema},
		"id":          u.ID,
		"externalId":  u.ExternalID,
		"userName":    u.Email,
		"displayName": u.DisplayName,
		"name":        map[string]string{"formatted": u.DisplayName},
		"emails":      []map[string]any{{"value": u.Email, "primary": true, "type": "work"}},
		"active":      u.Active,
		"meta": map[string]any{"resourceType": "User", "created": u.Created, "lastModified": u.Updated,
			"location": s.cfg.PublicURL.String() + "/scim/v2/Users/" + u.ID.String()},
	}
}

const scimUserCols = `s.id, s.email, s.external_id, s.display_name, s.active,
	EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.org_id = s.org_id AND lower(u.email) = lower(s.email)),
	s.created_at, s.updated_at`

func scanSCIM(row pgx.Row) (scimUser, error) {
	var u scimUser
	err := row.Scan(&u.ID, &u.Email, &u.ExternalID, &u.DisplayName, &u.Active, &u.Member, &u.Created, &u.Updated)
	return u, err
}

func (s *Server) scimScope(r *http.Request) db.Scope {
	return db.Scope{OrgID: r.Context().Value(scimOrgKey{}).(*scimOrg).ID}
}

func (s *Server) scimListUsers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	start, _ := strconv.Atoi(q.Get("startIndex"))
	if start < 1 {
		start = 1
	}
	count, err := strconv.Atoi(q.Get("count"))
	if err != nil || count > 200 || count < 0 {
		count = 200
	}
	where, args := "", []any{count, start - 1}
	if f := strings.TrimSpace(q.Get("filter")); f != "" {
		// The filters identity providers send: userName eq "x", externalId eq "x", emails.value eq "x".
		attr, val, ok := strings.Cut(f, " eq ")
		val = strings.Trim(strings.TrimSpace(val), `"`)
		switch attr = strings.ToLower(strings.TrimSpace(attr)); {
		case !ok:
			scimError(w, http.StatusBadRequest, "only eq filters on userName, emails.value and externalId are supported")
			return
		case attr == "username" || attr == "emails.value" || attr == `emails[type eq "work"].value`:
			where, args = ` AND lower(s.email) = lower($3)`, append(args, val)
		case attr == "externalid":
			where, args = ` AND s.external_id = $3`, append(args, val)
		default:
			scimError(w, http.StatusBadRequest, "unsupported filter attribute")
			return
		}
	}
	var total int
	users := []map[string]any{}
	err = s.db.InScope(ctx, s.scimScope(r), func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM scim_users s WHERE true`+strings.ReplaceAll(where, "$3", "$1"), args[2:]...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+scimUserCols+` FROM scim_users s WHERE true`+where+` ORDER BY s.created_at, s.id LIMIT $1 OFFSET $2`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			u, err := scanSCIM(rows)
			if err != nil {
				return err
			}
			users = append(users, s.scimResource(u))
		}
		return rows.Err()
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	scimJSON(w, 200, map[string]any{"schemas": []string{scimListSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(users), "Resources": users})
}

func (s *Server) scimLoad(r *http.Request, tx pgx.Tx) (scimUser, error) {
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return scimUser{}, pgx.ErrNoRows
	}
	return scanSCIM(tx.QueryRow(r.Context(), `SELECT `+scimUserCols+` FROM scim_users s WHERE s.id = $1`, id))
}

func (s *Server) scimGetUser(w http.ResponseWriter, r *http.Request) {
	var u scimUser
	err := s.db.InScope(r.Context(), s.scimScope(r), func(tx pgx.Tx) (err error) { u, err = s.scimLoad(r, tx); return })
	s.scimFinish(w, r, err, 200, u)
}

func (s *Server) scimFinish(w http.ResponseWriter, r *http.Request, err error, status int, u scimUser) {
	var he *httpError
	switch {
	case err == nil:
		scimJSON(w, status, s.scimResource(u))
	case errors.Is(err, pgx.ErrNoRows):
		scimError(w, http.StatusNotFound, "user not found")
	case errors.As(err, &he):
		scimError(w, he.status, he.msg)
	case db.IsUniqueViolation(err):
		scimError(w, http.StatusConflict, "a user with that userName exists")
	default:
		s.internalError(w, r, err)
	}
}

// scimInput is the part of a SCIM user ErrorLens keeps.
type scimInput struct {
	UserName    string `json:"userName"`
	ExternalID  string `json:"externalId"`
	DisplayName string `json:"displayName"`
	Name        struct {
		Formatted  string `json:"formatted"`
		GivenName  string `json:"givenName"`
		FamilyName string `json:"familyName"`
	} `json:"name"`
	Emails []struct {
		Value   string `json:"value"`
		Primary bool   `json:"primary"`
	} `json:"emails"`
	Active *bool `json:"active"`
}

func (in scimInput) email() (string, bool) {
	cands := []string{in.UserName}
	for _, e := range in.Emails {
		if e.Primary {
			cands = append([]string{e.Value}, cands...)
		} else {
			cands = append(cands, e.Value)
		}
	}
	for _, c := range cands {
		if e, ok := normalizeEmail(c); ok {
			return e, true
		}
	}
	return "", false
}

func (in scimInput) display() string {
	d := in.DisplayName
	if d == "" {
		d = in.Name.Formatted
	}
	if d == "" {
		d = strings.TrimSpace(in.Name.GivenName + " " + in.Name.FamilyName)
	}
	return clip(d, 200)
}

func (s *Server) scimCreateUser(w http.ResponseWriter, r *http.Request) {
	var in scimInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		scimError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	email, ok := in.email()
	if !ok {
		scimError(w, http.StatusBadRequest, "userName or emails must hold a valid email address")
		return
	}
	active := in.Active == nil || *in.Active
	ctx := r.Context()
	var u scimUser
	var invite string
	err := s.db.InScope(ctx, s.scimScope(r), func(tx pgx.Tx) error {
		id := uuid.New()
		if _, err := tx.Exec(ctx, `INSERT INTO scim_users (id, org_id, email, external_id, display_name, active) VALUES ($1, app_org_id(), $2, $3, $4, $5)`,
			id, email, clip(in.ExternalID, 200), in.display(), active); err != nil {
			return err
		}
		if active {
			var err error
			if invite, err = s.scimProvision(ctx, tx, email); err != nil {
				return err
			}
		}
		if err := audit.Record(ctx, tx, audit.Entry{OrgID: s.scimScope(r).OrgID, Action: "scim.user_create", Target: email, IP: clientIP(r)}); err != nil {
			return err
		}
		var err error
		u, err = scanSCIM(tx.QueryRow(ctx, `SELECT `+scimUserCols+` FROM scim_users s WHERE s.id = $1`, id))
		return err
	})
	if err == nil && invite != "" {
		s.scimMail(r, email, invite)
	}
	s.scimFinish(w, r, err, http.StatusCreated, u)
}

// scimProvision invites email unless they're already a member; returns the invitation token, if any.
func (s *Server) scimProvision(ctx context.Context, tx pgx.Tx, email string) (string, error) {
	var member bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
		WHERE m.org_id = app_org_id() AND lower(u.email) = $1)`, email).Scan(&member); err != nil || member {
		return "", err
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM invitations WHERE lower(email) = $1`, email); err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `INSERT INTO invitations (token_hash, org_id, email, role, expires_at) VALUES ($1, app_org_id(), $2, 'member', $3)`,
		hash, email, time.Now().Add(inviteTTL))
	return token, err
}

func (s *Server) scimMail(r *http.Request, email, token string) {
	if s.mailer == nil {
		return // self-hosted without email: the invitation is listed under Members, where an admin can resend it
	}
	o := r.Context().Value(scimOrgKey{}).(*scimOrg)
	link := s.cfg.PublicURL.String() + "/invite/" + token
	if err := s.mailer.Send(r.Context(), mail.Message{To: []string{email}, Subject: "You're invited to " + o.Name + " on ErrorLens",
		Text: "Your organization's identity provider added you to " + o.Name + " on ErrorLens.\n\nAccept the invitation (valid for 7 days):\n" +
			link + "\n\nIf you weren't expecting this, ignore this email."}); err != nil {
		s.log.Warn("scim invite email failed", "err", err)
	}
}

// scimDeprovision removes email's membership (never an owner's) and pending invitations.
func scimDeprovision(ctx context.Context, tx pgx.Tx, email string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM invitations WHERE lower(email) = $1`, email); err != nil {
		return err
	}
	var ids []uuid.UUID
	rows, err := tx.Query(ctx, `DELETE FROM memberships m USING users u WHERE u.id = m.user_id AND m.org_id = app_org_id()
		AND lower(u.email) = $1 AND m.role <> 'owner' RETURNING m.user_id`, email)
	if err != nil {
		return err
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
		return err
	}
	if len(ids) > 0 {
		_, err = tx.Exec(ctx, `UPDATE issues SET assignee_id = NULL WHERE assignee_id = ANY($1)`, ids)
	}
	return err
}

// scimSetActive applies an active change and returns an invitation token to email, if one was made.
func (s *Server) scimSetActive(ctx context.Context, tx pgx.Tx, u scimUser, active bool) (string, error) {
	if active == u.Active {
		return "", nil
	}
	if _, err := tx.Exec(ctx, `UPDATE scim_users SET active = $2, updated_at = now() WHERE id = $1`, u.ID, active); err != nil {
		return "", err
	}
	if active {
		return s.scimProvision(ctx, tx, u.Email)
	}
	return "", scimDeprovision(ctx, tx, u.Email)
}

func (s *Server) scimReplaceUser(w http.ResponseWriter, r *http.Request) {
	var in scimInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		scimError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	s.scimUpdate(w, r, func(u *scimUser) {
		if in.ExternalID != "" {
			u.ExternalID = clip(in.ExternalID, 200)
		}
		if d := in.display(); d != "" {
			u.DisplayName = d
		}
		if in.Active != nil {
			u.Active = *in.Active
		}
	})
}

func (s *Server) scimPatchUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Operations []struct {
			Op    string          `json:"op"`
			Path  string          `json:"path"`
			Value json.RawMessage `json:"value"`
		} `json:"Operations"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Operations) > 50 {
		scimError(w, http.StatusBadRequest, "invalid PatchOp")
		return
	}
	s.scimUpdate(w, r, func(u *scimUser) {
		for _, op := range req.Operations {
			if o := strings.ToLower(op.Op); o != "replace" && o != "add" {
				continue
			}
			vals := map[string]json.RawMessage{}
			if op.Path != "" {
				vals[strings.ToLower(op.Path)] = op.Value
			} else {
				var m map[string]json.RawMessage
				json.Unmarshal(op.Value, &m)
				for k, v := range m {
					vals[strings.ToLower(k)] = v
				}
			}
			for k, v := range vals {
				switch k {
				case "active":
					var b bool
					// Some providers send "False" as a string.
					if json.Unmarshal(v, &b) != nil {
						var str string
						json.Unmarshal(v, &str)
						b = strings.EqualFold(str, "true")
					}
					u.Active = b
				case "displayname", "name.formatted":
					var str string
					if json.Unmarshal(v, &str) == nil {
						u.DisplayName = clip(str, 200)
					}
				case "externalid":
					var str string
					if json.Unmarshal(v, &str) == nil {
						u.ExternalID = clip(str, 200)
					}
				}
			}
		}
	})
}

func (s *Server) scimUpdate(w http.ResponseWriter, r *http.Request, apply func(*scimUser)) {
	ctx := r.Context()
	var u scimUser
	var invite string
	err := s.db.InScope(ctx, s.scimScope(r), func(tx pgx.Tx) error {
		cur, err := s.scimLoad(r, tx)
		if err != nil {
			return err
		}
		next := cur
		apply(&next)
		if _, err := tx.Exec(ctx, `UPDATE scim_users SET external_id = $2, display_name = $3, updated_at = now() WHERE id = $1`,
			cur.ID, next.ExternalID, next.DisplayName); err != nil {
			return err
		}
		if invite, err = s.scimSetActive(ctx, tx, cur, next.Active); err != nil {
			return err
		}
		if next.Active != cur.Active {
			action := "scim.user_deactivate"
			if next.Active {
				action = "scim.user_activate"
			}
			if err := audit.Record(ctx, tx, audit.Entry{OrgID: s.scimScope(r).OrgID, Action: action, Target: cur.Email, IP: clientIP(r)}); err != nil {
				return err
			}
		}
		u, err = s.scimLoad(r, tx)
		return err
	})
	if err == nil && invite != "" {
		s.scimMail(r, u.Email, invite)
	}
	s.scimFinish(w, r, err, 200, u)
}

func (s *Server) scimDeleteUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	err := s.db.InScope(ctx, s.scimScope(r), func(tx pgx.Tx) error {
		u, err := s.scimLoad(r, tx)
		if err != nil {
			return err
		}
		if err := scimDeprovision(ctx, tx, u.Email); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM scim_users WHERE id = $1`, u.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: s.scimScope(r).OrgID, Action: "scim.user_delete", Target: u.Email, IP: clientIP(r)})
	})
	if err != nil {
		s.scimFinish(w, r, err, 0, scimUser{})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// rotateSCIMToken (owner) makes a new SCIM token, shown once; DELETE turns SCIM off.
func (s *Server) rotateSCIMToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token, hash, err := auth.NewToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	token = "elscim_" + token
	hash = auth.HashToken(token)
	if r.Method == http.MethodDelete {
		hash, token = nil, ""
	}
	err = s.db.InScope(ctx, scope(r), func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE organizations SET scim_token_hash = $2 WHERE id = $1`, orgFrom(ctx).ID, hash); err != nil {
			return err
		}
		action := "scim.token_rotate"
		if hash == nil {
			action = "scim.disable"
		}
		return audit.Record(ctx, tx, audit.Entry{OrgID: orgFrom(ctx).ID, ActorID: userFrom(ctx).ID, Action: action, IP: clientIP(r)})
	})
	if token == "" {
		s.finish(w, r, err, nil)
		return
	}
	s.finish(w, r, err, map[string]string{"token": token, "url": s.cfg.PublicURL.String() + "/scim/v2"})
}
