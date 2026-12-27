package desktop

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hysp-tech/ghostplex/internal/localdb"
	"github.com/hysp-tech/ghostplex/internal/sac"
)

type trustCenter struct {
	trustState
	Effective, Global string
	History           []trustEvent
	Pending           []trustEvent
	MCP               map[string]string
	Resources         *resourceView
}

func (s *session) trustPending(ctx context.Context) ([]trustEvent, error) {
	if _, err := os.Stat(filepath.Join(s.project.Space, chatFile)); os.IsNotExist(err) {
		return nil, nil
	}
	db, err := localdb.Open(s.project.Space, chatFile, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var present bool
	if err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='turns')`).Scan(&present); err != nil || !present {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT thread FROM turns t WHERE state='completed' AND id=(SELECT max(id) FROM turns WHERE thread=t.thread) AND ltrim(answer,char(9,10,13,32)) LIKE '```ghostplex-%' ORDER BY id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []trustEvent
	for rows.Next() {
		var thread string
		if err = rows.Scan(&thread); err != nil {
			return nil, err
		}
		c, err := s.conversation(ctx, thread, 0)
		if err != nil {
			return nil, err
		}
		last := c.latest()
		if last.ID == 0 || last.State != "completed" {
			continue
		}
		e := trustEvent{Thread: thread, Turn: last.ID, Client: last.Harness}
		if p := c.PendingResource; p != nil {
			e.Tool = p.Tool
			x := c.Resources.withReferences(last.Question).lookup(p.ID)
			if x == nil {
				continue
			}
			e.Name = x.Name
		} else if c.PendingMCP != "" {
			e.Tool = "MCP · " + c.PendingMCP
		} else {
			continue
		}
		list = append(list, e)
	}
	return list, rows.Err()
}
func (s *session) center(ctx context.Context, thread string) (trustCenter, error) {
	t, err := s.trust(ctx)
	if err != nil {
		return trustCenter{}, err
	}
	c := trustCenter{trustState: t, Effective: t.mode(thread), Global: "rules", MCP: map[string]string{}}
	err = s.registry.QueryRowContext(ctx, `SELECT data FROM trust_state WHERE workspace=''`).Scan(&c.Global)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	c.Pending, err = s.trustPending(ctx)
	if err != nil {
		return c, err
	}
	chat, err := s.conversation(ctx, thread, 0)
	if err != nil {
		return c, err
	}
	c.Resources = chat.Resources
	c.Effective = chat.TrustMode
	// Workspace blocks also apply to tools outside the current chat. Use
	// cached discovery only; never start a server or look up credentials.
	for _, global := range []bool{false, true} {
		space := s.registrySpace(global)
		if _, err := os.Stat(filepath.Join(space, "environments.sqlite")); err != nil {
			continue
		}
		db, catalog, err := openRegistry(ctx, space)
		if err != nil {
			continue
		}
		db.Close()
		scope := "Workspace"
		if global {
			scope = "Global"
		}
		for _, env := range catalog.Environments {
			for _, srv := range env.Servers {
				if !srv.Enabled || srv.Last == nil || srv.Last.Error != "" || srv.Last.Ticket == "" {
					continue
				}
				key, name := "mcp:"+srv.ID, scope+" · "+env.Name+" · "+srv.Name
				c.MCP[key] = name + " · entire server"
				for _, tool := range srv.Last.Tools {
					if advertisedName.MatchString(tool) && srv.Last.Inputs[tool] != nil {
						c.MCP[key+":"+tool] = name + " · " + tool
					}
				}
			}
		}
	}
	rows, err := s.registry.QueryContext(ctx, `SELECT metadata,outcome,receipt FROM trust_log WHERE workspace=? ORDER BY id DESC LIMIT 150`, s.spaceID())
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw, status, receipt string
		var e trustEvent
		if err = rows.Scan(&raw, &status, &receipt); err != nil {
			return c, err
		}
		if err = json.Unmarshal([]byte(raw), &e); err != nil {
			return c, err
		}
		e.Outcome, e.Receipt = status, receipt
		c.History = append(c.History, e)
	}
	return c, rows.Err()
}

// The bridge supplies preferences, never the principal, resource identity,
// actual branch from the preview, or the proposed operation being approved.
func (t *trustState) grant(q trustSubject, edit trustEdit, base string) error {
	if t.Version != edit.Version || !edit.Consent || edit.Minutes < 1 || edit.Minutes > 43200 || edit.Uses < 1 || edit.Uses > 100 || t.Policy.Ceiling == "ask" || t.Paused {
		return errTrust
	}
	if _, ok := chatHarnesses[q.client]; !ok {
		return errTrust
	}
	x := q.v.lookup(q.op.ID)
	if x == nil || q.v.Selected[x.ID] == "" || !q.v.visible(*x, q.client) {
		return errResources
	}
	g := trustRule{
		ID: rand.Text()[:12], Scope: edit.Scope, Thread: q.thread, Client: q.client, Tool: q.op.Tool,
		Resource: x.ID, Name: x.Name, Account: x.Health, Branch: x.Branch,
		Pattern: edit.Pattern, Epoch: q.v.Epoch, Version: q.v.Version, Remaining: edit.Uses,
		Expires:  time.Now().UTC().Add(time.Duration(edit.Minutes) * time.Minute),
		Reviewer: edit.Reviewer, Fallback: edit.Fallback,
	}
	if g.Fallback && (g.Tool != "github_file_pr" || g.Reviewer == "" || g.Pattern != "" || q.turn != 0) {
		return errTrust
	}
	switch edit.Scope {
	case "task":
		if q.turn < 1 || edit.Minutes > 10 {
			return errTrust
		}
		g.Task = q.turn
	case "thread":
	case "workspace":
		if x.Kind == "worktree" {
			return errTrust
		}
		g.Thread, g.Epoch = "", ""
	default:
		return errTrust
	}
	if g.Tool == "full" {
		if t.Policy.Ceiling != "full" || edit.Scope != "thread" || edit.Minutes > 480 || g.Reviewer != "" || edit.Pattern != "" {
			return errTrust
		}
		t.Modes[q.thread] = "full"
		t.Rules = slices.DeleteFunc(t.Rules, func(old trustRule) bool { return old.Thread == q.thread && old.Tool == "full" })
	} else {
		if t.guard(q) != "" || t.eligible(q) != "" || (g.Pattern != "" && !pathTool(g.Tool)) || !g.Fallback && !matchesPath(g.Pattern, q.op.Path) || g.Pattern != "" && !validPattern(g.Pattern) {
			return errTrust
		}
		if g.Reviewer != "" && (g.Tool != "github_file_pr" || g.Reviewer != t.Policy.Reviewer || g.Reviewer == q.client) {
			return errTrust
		}
	}
	if x.Kind == "github" && (g.Tool == "github_file_pr" || g.Tool == "full" && q.v.permission(*x) == "write") {
		if g.Branch == "" {
			g.Branch = base
		}
		if !validBranch(g.Branch) || g.Branch != base {
			return errors.New("Specify the exact GitHub base branch for draft pull requests")
		}
	}
	// Saving the same scope replaces it. Do not leave an older allowance
	// that would silently resume when the new one runs out.
	now := time.Now()
	t.Rules = slices.DeleteFunc(t.Rules, func(old trustRule) bool {
		return old.Remaining < 1 || !now.Before(old.Expires) ||
			old.Scope == g.Scope && old.Thread == g.Thread && old.Task == g.Task &&
				old.Client == g.Client && old.Tool == g.Tool && old.Resource == g.Resource &&
				old.Pattern == g.Pattern && old.Reviewer == g.Reviewer && old.Fallback == g.Fallback
	})
	if len(t.Rules) >= 128 {
		return errors.New("Revoke unused rules first")
	}
	t.Rules = append([]trustRule{g}, t.Rules...)
	return nil
}
func pathTool(tool string) bool {
	switch tool {
	case "github_file_pr", "github_read_file", "local_read_file", "git_stage_file", "local_list_files":
		return true
	}
	return false
}

func (s *session) trustAction(ctx context.Context, r request) (any, error) {
	if s.registry == nil || !sac.ValidLabel(r.Thread) {
		return nil, errTrust
	}
	if r.Action == "trustCenter" {
		return s.center(ctx, r.Thread)
	}
	edit := r.Trust
	if r.Action == "trustGlobal" {
		if r.Mode != "ask" && r.Mode != "rules" {
			return nil, errTrust
		}
		_, err := s.registry.ExecContext(ctx, `INSERT OR REPLACE INTO trust_state VALUES('',?)`, r.Mode)
		return nil, err
	}
	var q trustSubject
	if r.Action == "trustPreview" || r.Action == "trustGrant" {
		v, err := s.currentResources(ctx, r)
		if err != nil {
			return nil, err
		}
		if _, ok := chatHarnesses[r.Client]; !ok {
			return nil, errTrust
		}
		op := resourceOp{ID: r.Resource.ID, Tool: edit.Tool, Path: edit.Pattern, Title: "Preview", Body: "Preview", Content: "Preview"}
		if edit.Fallback {
			op.Path = "example.md"
		}
		if strings.Contains(op.Path, "*") {
			op.Path = strings.Replace(op.Path, "*", "example", 1)
		}
		q = trustSubject{r.Thread, r.Client, 0, v, op}
		if r.Action == "trustPreview" {
			t, err := s.trust(ctx)
			if err != nil {
				return nil, err
			}
			if edit.Tool == "full" {
				return nil, errors.New("Choose an operation to simulate")
			}
			if edit.Version != t.Version {
				return nil, errTrust
			}
			chat, err := s.conversation(ctx, r.Thread, 0)
			if err != nil {
				return nil, err
			}
			d := t.decide(q, v.canAutoRead(r, op), time.Now())
			if d.Action != "block" && (chat.Tools.Web || chat.Profiles[r.Client].Budget > 0) {
				return trustDecision{Action: "ask", Reason: "Live web or a per-reply budget pauses automation"}, nil
			}
			if op.Tool == "github_file_pr" && d.Branch != "" && d.Branch != edit.Branch {
				d = trustDecision{Action: "ask", Reason: "Base branch differs"}
			}
			return d, nil
		}
	}
	err := s.changeTrust(ctx, func(t *trustState, tx *sql.Tx) error {
		if t.Version != edit.Version && !(r.Action == "trustPause" && r.Enabled) {
			return errTrust
		}
		switch r.Action {
		case "trustPause":
			t.Paused = r.Enabled
		case "trustPolicy":
			if !edit.Policy.valid() {
				return errTrust
			}
			if edit.Policy.Ceiling != "full" {
				t.Rules = slices.DeleteFunc(t.Rules, func(g trustRule) bool { return g.Tool == "full" })
			}
			// Keep explicit peer requirements on reviewer changes. Dropping them
			// could make an overlapping direct grant take effect instead.
			t.Policy = edit.Policy
		case "trustMode":
			if !slices.Contains([]string{"", "ask", "rules"}, r.Mode) {
				return errTrust
			}
			t.Modes[r.Thread] = r.Mode
			t.Rules = slices.DeleteFunc(t.Rules, func(g trustRule) bool { return g.Thread == r.Thread && g.Tool == "full" })
		case "trustGrant":
			if err := t.grant(q, edit, edit.Branch); err != nil {
				return err
			}
		case "trustRevoke":
			old := len(t.Rules)
			t.Rules = slices.DeleteFunc(t.Rules, func(g trustRule) bool { return g.ID == r.Token })
			if len(t.Rules) == old {
				return errTrust
			}
		default:
			return errTrust
		}
		t.Version++
		e := trustEvent{Thread: r.Thread, Client: "user", Tool: r.Action, By: "You", Name: r.Mode}
		switch r.Action {
		case "trustGrant":
			e = q.event("You · saved " + t.Rules[0].ID)
		case "trustRevoke":
			e.Name = r.Token
		case "trustPause":
			if t.Paused {
				e.Name = "Paused"
			} else {
				e.Name = "Resumed"
			}
		}
		return s.logTrustEdit(ctx, tx, e)
	})
	return nil, err
}

func (s *session) logTrustEdit(ctx context.Context, tx *sql.Tx, e trustEvent) error {
	id, err := logTrust(ctx, tx, s.spaceID(), e)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE trust_log SET outcome='Saved' WHERE id=?`, id)
	return err
}
