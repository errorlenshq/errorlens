package process

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/errorlenshq/errorlens/internal/db"
	"github.com/errorlenshq/errorlens/internal/rules"
)

// RulesTTL is how long a project's grouping and ownership rules are cached by a worker: changes apply to
// new events within this time.
const RulesTTL = 30 * time.Second

type projectRules struct {
	grouping, ownership rules.Rules
	loaded              time.Time
}

type rulesCache struct {
	mu sync.Mutex
	m  map[uuid.UUID]projectRules
}

// rulesFor returns a project's parsed rules, loading them when the cached copy is older than RulesTTL.
// Rules are validated when saved; if stored ones don't parse any more, they are ignored rather than
// stopping events.
func (p *Processor) rulesFor(ctx context.Context, org, project uuid.UUID) projectRules {
	p.rules.mu.Lock()
	r, ok := p.rules.m[project]
	p.rules.mu.Unlock()
	if ok && time.Since(r.loaded) < RulesTTL {
		return r
	}
	var grouping, ownership string
	err := p.DB.InScope(ctx, db.Scope{OrgID: org}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT grouping_rules, ownership_rules FROM projects WHERE id = $1`, project).Scan(&grouping, &ownership)
	})
	if err != nil {
		return r // keep using what we had (or nothing) and try again on the next event
	}
	r = projectRules{loaded: time.Now()}
	r.grouping, _ = rules.ParseGrouping(grouping)
	r.ownership, _ = rules.ParseOwnership(ownership)
	p.rules.mu.Lock()
	if p.rules.m == nil {
		p.rules.m = map[uuid.UUID]projectRules{}
	}
	p.rules.m[project] = r
	p.rules.mu.Unlock()
	return r
}

// RulesEvent is what grouping and ownership rules see of an event.
func RulesEvent(ev *Event) *rules.Event {
	out := &rules.Event{
		Level:       ev.Level,
		Message:     ev.Message,
		Tags:        ev.Tags,
		Environment: ev.Environment,
		Release:     ev.Release,
	}
	if out.Message == "" {
		out.Message = ev.Title
	}
	if req, ok := ev.Payload["request"].(map[string]any); ok {
		out.URL, _ = req["url"].(string)
	}
	for _, ex := range ev.Exceptions {
		e := rules.Exception{Type: ex.Type, Value: ex.Value, Module: ex.Module}
		for _, f := range ex.Frames {
			e.Frames = append(e.Frames, rules.Frame{Path: f.Filename, AbsPath: f.AbsPath, Module: f.Module, Function: f.Function})
		}
		out.Exceptions = append(out.Exceptions, e)
	}
	return out
}

// assignOwner assigns a new issue to the first owner of the last matching ownership rule who is a member of
// the organization, and records it in the issue's activity.
func assignOwner(ctx context.Context, tx pgx.Tx, org uuid.UUID, issue int64, owners []string, line int) error {
	_, err := tx.Exec(ctx, `
		WITH who AS (
			SELECT u.id FROM users u JOIN memberships m ON m.user_id = u.id AND m.org_id = $1
			WHERE lower(u.email) = ANY($3::text[])
			ORDER BY array_position($3::text[], lower(u.email)) LIMIT 1
		), upd AS (
			UPDATE issues SET assignee_id = (SELECT id FROM who) WHERE id = $2 AND assignee_id IS NULL AND EXISTS (SELECT 1 FROM who)
			RETURNING id
		)
		INSERT INTO issue_activity (org_id, issue_id, kind, data)
		SELECT $1, upd.id, 'assigned', jsonb_build_object('assignee', (SELECT id FROM who), 'rule', $4::int) FROM upd`,
		org, issue, owners, line)
	return err
}
