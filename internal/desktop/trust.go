package desktop

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"time"
)

// Trust is Desktop-local. Never put grants or receipts in shared context,
// transferable turns, agent prompts, or the provider's configuration.
const trustSchema = `CREATE TABLE IF NOT EXISTS trust_state(workspace TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS trust_log(id INTEGER PRIMARY KEY, workspace TEXT NOT NULL, metadata TEXT NOT NULL, outcome TEXT NOT NULL, receipt TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS trust_history ON trust_log(workspace,id);`

var errTrust = errors.New("Permissions changed or expired. Reopen Trust & Permissions and review the current scope.")

type trustPolicy struct {
	Default, Ceiling, Reviewer string
	Limit                      int
	Protected, Blocked         []string
}

type trustRule struct {
	Fallback                                                                                   bool // Only for other eligible draft PRs after specific rules.
	ID, Scope, Thread, Client, Tool, Resource, Name, Account, Branch, Pattern, Epoch, Reviewer string
	Task, Version                                                                              int64
	Expires                                                                                    time.Time
	Remaining                                                                                  int
}

type trustState struct {
	Version int64
	Policy  trustPolicy
	Paused  bool
	Modes   map[string]string
	Rules   []trustRule
}

type trustEdit struct {
	Fallback                               bool
	Version                                int64
	Policy                                 trustPolicy
	Scope, Tool, Pattern, Branch, Reviewer string
	Minutes, Uses                          int
	Consent                                bool
}

type trustEvent struct {
	Thread, Client, Tool, Name, Account, By, Outcome, Receipt string
	Turn                                                      int64
	At                                                        time.Time
}

type trustDecision struct{ Action, Reason, Rule, Reviewer, Branch string }

type trustSubject struct {
	thread, client string
	turn           int64
	v              *resourceView
	op             resourceOp
}

func defaultTrust() trustState {
	return trustState{Policy: trustPolicy{Default: "rules", Ceiling: "full", Limit: 4}, Modes: map[string]string{}}
}
func readTrust(ctx context.Context, db policyReader, id string) (trustState, error) {
	t := defaultTrust()
	var raw string
	err := db.QueryRowContext(ctx, `SELECT data FROM trust_state WHERE workspace=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err != nil || json.Unmarshal([]byte(raw), &t) != nil || t.Modes == nil || !t.Policy.valid() {
		return trustState{}, errTrust
	}
	return t, nil
}
func (s *session) trust(ctx context.Context) (trustState, error) {
	if s.registry == nil {
		return defaultTrust(), nil
	}
	return readTrust(ctx, s.registry, s.spaceID())
}
func (p trustPolicy) valid() bool {
	if !slices.Contains([]string{"ask", "rules"}, p.Default) || !slices.Contains([]string{"ask", "rules", "full"}, p.Ceiling) || p.Limit < 1 || p.Limit > 7 || len(p.Protected) > 32 || len(p.Blocked) > 128 {
		return false
	}
	if p.Reviewer != "" && p.Reviewer != "claude" && p.Reviewer != "codex" {
		return false
	}
	for _, pattern := range p.Protected {
		if !validPattern(pattern) {
			return false
		}
	}
	for _, name := range p.Blocked {
		if len(name) > 256 || name == "" || strings.ContainsAny(name, "\r\n\x00") {
			return false
		}
	}
	return true
}
func validPattern(pattern string) bool {
	if !safeResourcePath(pattern) || strings.ContainsAny(pattern, "?[]") {
		return false
	}
	dir, file := path.Split(pattern)
	return !strings.Contains(dir, "*") && (!strings.Contains(file, "*") || strings.HasPrefix(file, "*.") && len(file) > 2 && strings.Count(file, "*") == 1)
}
func matchesPath(pattern, name string) bool {
	if pattern == "" {
		return name == ""
	}
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}
func (p trustPolicy) blocked(tool string) bool {
	if slices.Contains(p.Blocked, tool) || tool == "handoff" && slices.Contains(p.Blocked, "publish") {
		return true
	}
	if strings.HasPrefix(tool, "mcp:") {
		server, _, _ := strings.Cut(strings.TrimPrefix(tool, "mcp:"), ":")
		return slices.Contains(p.Blocked, "mcp") || slices.Contains(p.Blocked, "mcp:"+server)
	}
	return false
}
func (p trustPolicy) protected(name string) bool {
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		if strings.HasSuffix(part, ".tf") || strings.HasSuffix(part, ".tfvars") {
			return true
		}
		for _, prefix := range []string{"license", "licence", "copying", "notice", "copyright", "legal", "security", "codeowners", "deploy", "jenkinsfile", "dockerfile", "makefile", "ci.", "ci/", "permission", "infrastructure", "cloudbuild", "buildkite", "kubernetes", "helm", "terraform", "release", "pipeline", "workflows", "admin", "auth"} {
			if strings.HasPrefix(part+"/", prefix) {
				return true
			}
		}
	}
	for _, pattern := range p.Protected {
		if matchesPath(strings.ToLower(pattern), strings.ToLower(name)) {
			return true
		}
	}
	return false
}
func (t trustState) mode(thread string) string {
	mode := t.Modes[thread]
	if mode == "" {
		mode = t.Policy.Default
	}
	if t.Paused || t.Policy.Ceiling == "ask" || mode == "ask" {
		return "ask"
	}
	if mode == "full" && t.Policy.Ceiling != "full" {
		return "ask"
	}
	return mode
}
func (q trustSubject) event(by string) trustEvent {
	x := q.v.lookup(q.op.ID)
	return trustEvent{Thread: q.thread, Client: q.client, Tool: q.op.Tool, Name: x.Name, Account: x.Health, Turn: q.turn, By: by}
}
func (t trustState) guard(q trustSubject) string {
	p, v := q.op, q.v
	if v == nil || v.thread != q.thread || !v.allowed(p, q.client) {
		return "Not available for this harness"
	}
	x := v.lookup(p.ID)
	if p.write() && v.permission(*x) != "write" {
		return "Preview only"
	}
	if t.Policy.blocked(p.Tool) || p.write() && t.Policy.blocked("writes") {
		return "Blocked by workspace"
	}
	return ""
}
func (t trustState) eligible(q trustSubject) string {
	p, v := q.op, q.v
	if v.Selected[p.ID] == "" {
		return "New destinations require review"
	}
	if p.write() && t.Policy.protected(p.Path) {
		return "Protected file · human review required"
	}
	switch p.Tool {
	case "local_list_files", "local_read_file", "git_status", "git_log", "git_branch", "git_diff", "github_repository", "github_read_file", "github_list_issues", "github_list_prs", "github_file_pr", "git_stage_file":
		if p.Path != "" && (!validPattern(p.Path) || strings.Contains(p.Path, "*")) {
			return "Review this path manually"
		}
		return ""
	}
	return "Human review required for this operation"
}
func (g trustRule) applies(q trustSubject, now time.Time) bool {
	if g.Remaining <= 0 || !now.Before(g.Expires) || g.Client != q.client || g.Resource != q.op.ID || g.Version != q.v.Version {
		return false
	}
	if g.Scope != "workspace" && (g.Thread != q.thread || g.Epoch != q.v.Epoch) {
		return false
	}
	if g.Task != 0 && g.Task != q.turn {
		return false
	}
	x := q.v.lookup(q.op.ID)
	if g.Name != x.Name || g.Account != x.Health || x.Branch != "" && g.Branch != x.Branch {
		return false
	}
	return g.Tool == "full" || g.Tool == q.op.Tool && (g.Fallback || matchesPath(g.Pattern, q.op.Path))
}
func (t trustState) decide(q trustSubject, legacy bool, now time.Time) trustDecision {
	ask := func(reason string) trustDecision { return trustDecision{Action: "ask", Reason: reason} }
	if reason := t.guard(q); reason != "" {
		return trustDecision{Action: "block", Reason: reason}
	}
	mode := t.mode(q.thread)
	if mode == "ask" {
		return ask("Automation paused or Ask me selected")
	}
	if mode == "rules" && legacy && !q.op.write() && !q.op.selection() {
		return trustDecision{Action: "allow", Reason: "Previously enabled automatic read"}
	}
	if reason := t.eligible(q); reason != "" {
		return ask(reason)
	}
	// A peer requirement wins over overlapping direct grants, including Full.
	var direct, fallback trustDecision
	for _, g := range t.Rules {
		if !g.applies(q, now) {
			continue
		}
		if g.Fallback {
			if mode == "rules" && fallback.Action == "" && g.Reviewer != "" && g.Reviewer == t.Policy.Reviewer && g.Reviewer != q.client {
				fallback = trustDecision{Action: "peer", Reason: "Unmatched draft PR · independent review", Rule: g.ID, Reviewer: g.Reviewer, Branch: g.Branch}
			}
			continue
		}
		if g.Reviewer != "" {
			// Full access cannot silently expand a peer rule's scope, or
			// bypass a reviewer by spending the other grant instead.
			if mode == "full" {
				return ask("Peer rule overlaps Full access · review manually")
			}
			if g.Reviewer != t.Policy.Reviewer || g.Reviewer == q.client {
				return ask("Reviewer unavailable")
			}
			return trustDecision{Action: "peer", Reason: "Independent review required", Rule: g.ID, Reviewer: g.Reviewer, Branch: g.Branch}
		}
		if direct.Action == "" && (g.Tool == "full") == (mode == "full") {
			direct = trustDecision{Action: "allow", Reason: "Matching " + g.Scope + " grant", Rule: g.ID, Branch: g.Branch}
		}
	}
	if direct.Action != "" {
		return direct
	}
	if fallback.Action != "" {
		return fallback
	}
	return ask("No matching active grant")
}

// Serialize read/modify/write across windows. A use and its durable unknown
// outcome are committed together BEFORE starting any external effect.
func (s *session) changeTrust(ctx context.Context, fn func(*trustState, *sql.Tx) error) error {
	if s.registry == nil {
		return errTrust
	}
	tx, err := s.registry.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := s.spaceID()
	if _, err = tx.ExecContext(ctx, `UPDATE trust_state SET data=data WHERE workspace=?`, id); err != nil {
		return err
	}
	t, err := readTrust(ctx, tx, id)
	if err != nil {
		return err
	}
	if err = fn(&t, tx); err != nil {
		return err
	}
	if err = writeTrust(ctx, tx, id, t); err != nil {
		return err
	}
	return tx.Commit()
}
func writeTrust(ctx context.Context, tx *sql.Tx, id string, t trustState) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO trust_state VALUES(?,?)`, id, string(raw))
	return err
}

// Transfers never carry automation to a new chat or leave grants behind
// for a later thread with the same name. Called in the transfer transaction.
func resetThreadTrust(ctx context.Context, tx *sql.Tx, id, thread string) error {
	t, err := readTrust(ctx, tx, id)
	if err != nil {
		return err
	}
	t.Modes[thread] = "ask"
	t.Rules = slices.DeleteFunc(t.Rules, func(g trustRule) bool { return g.Thread == thread })
	t.Version++
	return writeTrust(ctx, tx, id, t)
}
func logTrust(ctx context.Context, tx *sql.Tx, id string, e trustEvent) (int64, error) {
	e.At = time.Now().UTC()
	raw, _ := json.Marshal(e)
	result, err := tx.ExecContext(ctx, `INSERT INTO trust_log(workspace,metadata,outcome) VALUES(?,?,'Outcome unknown')`, id, string(raw))
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

type trustTicket struct {
	db *sql.DB
	id int64
}

func (a trustTicket) finish(status, receipt string) {
	if a.id != 0 {
		_, _ = a.db.Exec(`UPDATE trust_log SET outcome=?,receipt=? WHERE id=?`, status, receipt, a.id)
	}
}
func (a trustTicket) result(err error, op resourceOp, out string) {
	status, receipt := "Completed", ""
	if err != nil {
		status = "Failed"
		if op.write() {
			status = "Not confirmed · inspect destination"
		}
	} else if op.Tool == "github_file_pr" || op.Tool == "github_create_pr" {
		receipt, _, _ = strings.Cut(out, "\n")
	}
	a.finish(status, receipt)
}
func (a trustTicket) complete(err error) {
	if err != nil {
		a.finish("Failed", "")
	} else {
		a.finish("Completed", "")
	}
}

func (s *session) humanGate(ctx context.Context, e trustEvent) (trustTicket, error) {
	return s.gate(ctx, e, nil)
}
func (s *session) gate(ctx context.Context, e trustEvent, authorize func(trustState) bool) (trustTicket, error) {
	if s.registry == nil {
		return trustTicket{}, nil
	}
	var a trustTicket
	err := s.changeTrust(ctx, func(t *trustState, tx *sql.Tx) error {
		if authorize != nil && !authorize(*t) {
			return errTrust
		}
		if t.Policy.blocked(e.Tool) || (resourceOp{Tool: e.Tool}).write() && t.Policy.blocked("writes") {
			return errors.New("Blocked by workspace Trust & Permissions")
		}
		var err error
		a.db = s.registry
		a.id, err = logTrust(ctx, tx, s.spaceID(), e)
		return err
	})
	return a, err
}
func (s *session) reserve(ctx context.Context, q trustSubject, legacy bool, version int64, want trustDecision, count int) (trustTicket, error) {
	var a trustTicket
	err := s.changeTrust(ctx, func(t *trustState, tx *sql.Tx) error {
		if t.Version != version || count >= t.Policy.Limit || t.decide(q, legacy, time.Now()) != want || want.Action != "allow" && want.Action != "peer" {
			return errTrust
		}
		by := want.Reason
		if want.Rule != "" {
			for i := range t.Rules {
				if t.Rules[i].ID == want.Rule {
					t.Rules[i].Remaining--
					break
				}
			}
			by = "Rule " + want.Rule
		}
		if want.Reviewer != "" {
			by += " · " + want.Reviewer
		}
		var err error
		a.db = s.registry
		a.id, err = logTrust(ctx, tx, s.spaceID(), q.event(by))
		return err
	})
	return a, err
}
