//go:build darwin || linux

package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func trustFixture(t *testing.T) (*session, *prFixture, request) {
	t.Helper()
	s := chatFixture(t, `case "$0" in
 *claude) /bin/cp "$TRACE/stdin" "$TRACE/review"
 challenge=$(/usr/bin/sed -n '1s/.*challenge: //p' "$TRACE/stdin")
 printf '{"type":"result","subtype":"success","result":"%s %s"}' "${VERDICT:-approve}" "$challenge";exit;;
esac
if /usr/bin/grep -q 'GhostPlex confirmed write result\|"Read":1' "$TRACE/stdin"; then printf 'Done with the task'; else /bin/cat "$TRACE/propose"; fi`)
	if err := s.startRegistry(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.shutdown(); s.registry.Close() })
	f := mockFilePR(t, s)
	f.op.Path = "README.md"
	f.op.Title = "Edit documentation"
	v := repoState(t, s)
	return s, f, request{Action: "trustGrant", Thread: "main", Client: "codex", Resource: resource{ID: f.repo.ID}, ResourceEpoch: v.Epoch, Trust: trustEdit{Scope: "thread", Tool: f.op.Tool, Pattern: f.op.Path, Minutes: 5, Uses: 1, Branch: "main", Consent: true}}
}
func sendTrust(t *testing.T, s *session, f *prFixture) *conversation {
	t.Helper()
	if err := os.WriteFile(filepath.Join(os.Getenv("TRACE"), "propose"), []byte(resourceAnswer(f.op)), 0600); err != nil {
		t.Fatal(err)
	}
	r := chatRequest(t, s, "codex", "private-question-sentinel")
	r.WorkspaceVersion = 1
	r.ResourceEpoch = repoState(t, s).Epoch
	if _, err := s.chat(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return waitChat(t, s, "completed")
}
func permissions(t *testing.T, s *session) trustCenter {
	t.Helper()
	return workspaceCall(t, s, request{Thread: "main", Action: "trustCenter"}).(trustCenter)
}
func TestTrustDraftPR(t *testing.T) {
	for _, test := range []string{"automatic", "peer", "reject", "malformed", "unconfirmed", "protected", "full"} {
		t.Run(test, func(t *testing.T) {
			s, f, r := trustFixture(t)
			peer := test == "peer" || test == "reject" || test == "malformed"
			if peer {
				p := defaultTrust().Policy
				p.Reviewer = "claude"
				workspaceCall(t, s, request{Thread: "main", Action: "trustPolicy", Trust: trustEdit{Policy: p}})
				r.Trust.Version = 1
				r.Trust.Reviewer = p.Reviewer
				if test == "peer" {
					t.Setenv("VERDICT", "approve")
				} else {
					t.Setenv("VERDICT", test)
				}
			}
			if test == "protected" || test == "full" {
				r.Trust.Tool = "full"
				r.Trust.Pattern = ""
			}
			if test == "protected" {
				f.op.Path = "LICENSE"
			}
			f.failPR = test == "unconfirmed"
			workspaceCall(t, s, r)
			c := sendTrust(t, s, f)
			state := permissions(t, s)
			raw, _ := json.Marshal(state.History)
			for _, secret := range []string{"private-question-sentinel", "Example replacement", "test-account-secret"} {
				if strings.Contains(string(raw), secret) {
					t.Fatal("private data logged")
				}
			}
			if peer {
				text := trace(t, "review")
				if !strings.Contains(text, "Example replacement") || strings.Contains(text, "private-question-sentinel") || strings.Contains(text, "test-account-secret") {
					t.Fatal(text)
				}
			}
			switch test {
			case "malformed", "protected":
				if f.writes != 0 || len(state.Pending) != 1 || c.PendingResource == nil {
					t.Fatal(c.latest(), state.Pending, f.writes)
				}
				plan := workspaceCall(t, s, request{Action: "resourceReview", Thread: "main", ResourceEpoch: r.ResourceEpoch, ID: c.latest().ID}).(resourceReview)
				if test == "protected" && (plan.Remember || plan.Decision.Action != "ask") {
					t.Fatal(plan)
				}
			case "reject":
				if f.writes != 0 || c.PendingResource != nil || !strings.Contains(c.latest().Answer, "reject") {
					t.Fatal(c.latest())
				}
			default:
				if f.writes != 4 || state.Rules[0].Remaining != 0 || c.PendingResource != nil {
					t.Fatal(c.latest(), state.Rules, f.writes)
				}
				if f.failPR {
					if !strings.Contains(c.latest().Answer, "could not confirm") || !strings.Contains(state.History[0].Outcome, "Not confirmed") {
						t.Fatal(c.latest(), state.History)
					}
					return
				}
				if c.latest().Answer != "Done with the task" || !strings.Contains(state.History[0].Receipt, "https://github.com/team/web/pull/42") || !strings.Contains(trace(t, "stdin"), "pull/42") {
					t.Fatal(c.latest(), state.History)
				}
			}
		})
	}
}
func TestTrustReviewerFallback(t *testing.T) {
	s, f, r := trustFixture(t)
	t.Setenv("VERDICT", "approve")
	p := defaultTrust().Policy
	p.Reviewer = "claude"
	workspaceCall(t, s, request{Action: "trustPolicy", Thread: "main", Trust: trustEdit{Policy: p}})
	r.Trust.Version, r.Trust.Reviewer, r.Trust.Fallback, r.Trust.Pattern = 1, "claude", true, ""
	workspaceCall(t, s, r)
	r.Trust.Version, r.Trust.Reviewer, r.Trust.Fallback, r.Trust.Pattern = 2, "", false, "docs/*.md"
	workspaceCall(t, s, r)
	r.Trust.Version = 3
	workspaceCall(t, s, r)
	if len(permissions(t, s).Rules) != 2 {
		t.Fatal("duplicate grants stacked")
	}
	r.Action, r.Trust.Version = "trustPreview", 4
	for path, want := range map[string]string{"README.md": "peer", "docs/test.md": "allow", "LICENSE": "ask"} {
		r.Trust.Pattern = path
		if got := workspaceCall(t, s, r).(trustDecision); got.Action != want {
			t.Fatal(path, got, want)
		}
	}
	c := sendTrust(t, s, f)
	state := permissions(t, s)
	if f.writes != 4 || c.latest().Answer != "Done with the task" || state.Rules[1].Remaining != 0 || state.Rules[0].Remaining != 1 || !strings.Contains(trace(t, "review"), "README.md") {
		t.Fatal(c.latest(), state.Rules)
	}
}

func TestTrustRememberRead(t *testing.T) {
	s, f, r := trustFixture(t)
	f.op = resourceOp{Tool: "github_repository", ID: f.repo.ID, Reason: "Check latest"}
	c := sendTrust(t, s, f)
	if c.PendingResource == nil || f.reads != 0 {
		t.Fatal(c.latest())
	}
	review := request{Thread: "main", Action: "resourceReview", ResourceEpoch: r.ResourceEpoch, ID: c.latest().ID}
	plan := workspaceCall(t, s, review).(resourceReview)
	if !plan.Remember {
		t.Fatal(plan)
	}
	review.Action, review.Token, review.Mode, review.Answer = "resourceRun", plan.Token, "once", true
	review.Trust = trustEdit{Version: plan.TrustVersion, Consent: true, Scope: "thread", Uses: 1, Minutes: 1}
	workspaceCall(t, s, review)
	if waitChat(t, s, "completed").latest().Answer != "Done with the task" || f.reads != 1 {
		t.Fatal(f.reads)
	}
	if sendTrust(t, s, f).PendingResource != nil || f.reads != 2 {
		t.Fatal(f.reads)
	}
	if sendTrust(t, s, f).PendingResource == nil || f.reads != 2 {
		t.Fatal("used exhausted grant")
	}
}
func TestTrustScopeAndRevocation(t *testing.T) {
	s, f, r := trustFixture(t)
	ctx := t.Context()
	r.Scope = s.spaceID()
	for _, bad := range []trustEdit{{}, {Scope: "thread", Tool: "full", Minutes: 481, Uses: 1, Consent: true, Branch: "main"}, {Scope: "workspace", Tool: "full", Minutes: 5, Uses: 1, Consent: true, Branch: "main"}, {Scope: "thread", Tool: f.op.Tool, Pattern: "LICENSE", Minutes: 5, Uses: 1, Consent: true, Branch: "main"}} {
		x := r
		x.Trust = bad
		if _, err := s.handle(ctx, x); err == nil {
			t.Fatal(bad)
		}
	}
	r.Trust.Pattern = "docs/*.md"
	workspaceCall(t, s, r)
	if _, err := s.handle(ctx, r); err == nil {
		t.Fatal("stale grant accepted")
	}
	p := permissions(t, s)
	v := p.Resources
	f.op.Path = "docs/a.md"
	q := trustSubject{"main", "codex", 1, v, f.op}
	now := time.Now()
	check := func(want string) {
		t.Helper()
		if d := p.decide(q, false, now); d.Action != want {
			t.Fatal(d, want)
		}
	}
	check("allow")
	q.client = "claude"
	check("ask")
	q.client = "codex"
	q.op.Path = "docs/sub/file.md"
	check("ask")
	q.op.Path = "docs/LICENSE.md"
	check("ask")
	q.op = f.op
	now = p.Rules[0].Expires
	check("ask")
	now = time.Now()
	q.thread, v.thread = "test", "test"
	check("ask")
	q.thread, v.thread = "main", "main"
	v.Epoch = "mismatch"
	check("ask")
	v.Epoch = r.ResourceEpoch
	check("allow")
	p.Policy.Blocked = []string{"writes"}
	check("block")
	p.Policy.Blocked = nil
	d := p.decide(q, false, now)
	workspaceCall(t, s, request{Thread: "main", Action: "trustPause", Enabled: true, Trust: trustEdit{Version: p.Version}})
	if _, err := s.reserve(ctx, q, false, p.Version, d, 0); err == nil {
		t.Fatal("stale authorization")
	}
	p = permissions(t, s)
	check("ask")
	workspaceCall(t, s, request{Thread: "main", Action: "trustRevoke", Token: d.Rule, Trust: trustEdit{Version: p.Version}})
	if len(permissions(t, s).Rules) != 0 {
		t.Fatal("not revoked")
	}
}

func TestTrustConcurrentUse(t *testing.T) {
	s, f, r := trustFixture(t)
	workspaceCall(t, s, r)
	state := permissions(t, s)
	q := trustSubject{"main", "codex", 1, state.Resources, f.op}
	d := state.decide(q, false, time.Now())
	results := make(chan error, 2)
	for range 2 {
		go func() {
			ticket, err := s.reserve(t.Context(), q, false, state.Version, d, 0)
			ticket.finish("Test", "")
			results <- err
		}()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) {
		t.Fatal("expected exactly one reservation", a, b)
	}
	if permissions(t, s).Rules[0].Remaining != 0 {
		t.Fatal("lost reservation")
	}
}
func TestTrustMCPBlockAndDeny(t *testing.T) {
	s, p, e := gatewayFixture(t)
	ctx := t.Context()
	if err := s.startRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.shutdown(); s.registry.Close() })
	if permissions(t, s).MCP["mcp:"+e.Server] == "" {
		t.Fatal("missing unselected server")
	}
	if err := s.saveTools(ctx, request{Thread: "main", Client: "codex", Tools: p}); err != nil {
		t.Fatal(err)
	}
	r := chatRequest(t, s, "codex", "read main")
	r.Tools = p
	r.WorkspaceVersion = 1
	r.ResourceEpoch = repoState(t, s).Epoch
	if _, err := s.chat(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := waitChat(t, s, "completed")
	req := request{Action: "reviewMCP", Thread: "main", ID: c.latest().ID, Tools: p, Scope: s.spaceID()}
	review := workspaceCall(t, s, req).(gatewayReview)
	policy := defaultTrust().Policy
	policy.Blocked = []string{"mcp:" + e.Server}
	workspaceCall(t, s, request{Thread: "main", Action: "trustPolicy", Trust: trustEdit{Policy: policy}})
	req.Action, req.Token = "startMCP", review.Token
	if _, err := s.handle(ctx, req); err == nil || s.gateway != nil {
		t.Fatal("server executed after workspace block")
	}
	req.Action = "reviewMCP"
	review = workspaceCall(t, s, req).(gatewayReview)
	if !review.Blocked || len(permissions(t, s).Pending) != 1 {
		t.Fatal("blocked proposal not shown")
	}
	req.Action, req.Token = "denyMCP", review.Token
	workspaceCall(t, s, req)
	state := permissions(t, s)
	if len(state.Pending) != 0 || !strings.Contains(state.History[0].Outcome, "Denied") || s.gateway != nil {
		t.Fatal(state.History, state.Pending)
	}
}
func TestTrustWorkspacePolicy(t *testing.T) {
	s, _ := workspaceFixture(t)
	workspaceCall(t, s, request{Action: "trustGlobal", Thread: "main", Mode: "ask"})
	if p := permissions(t, s); p.Global != "ask" || p.Effective != "rules" {
		t.Fatal(p)
	}
	id := workspaceCall(t, s, request{Action: "createWorkspace", Workspace: workspaceSettings{Name: "Fresh"}}).(string)
	workspaceCall(t, s, request{Action: "switchWorkspace", Destination: id})
	if p := permissions(t, s); p.Effective != "ask" {
		t.Fatal(p)
	}
	policy := defaultTrust().Policy
	policy.Ceiling = "ask"
	policy.Blocked = []string{"publish", "python", "workflow", "web", "dispatch"}
	workspaceCall(t, s, request{Thread: "main", Action: "trustPolicy", Trust: trustEdit{Policy: policy}})
	workspaceCall(t, s, request{Thread: "main", Action: "trustMode", Mode: "rules", Trust: trustEdit{Version: 1}})
	if p := permissions(t, s); p.Effective != "ask" {
		t.Fatal(p)
	}
	for _, op := range append(policy.Blocked, "handoff") {
		if _, err := s.humanGate(t.Context(), trustEvent{Tool: op}); err == nil {
			t.Fatal(op)
		}
	}
}
