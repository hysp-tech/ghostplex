//go:build darwin || linux

package desktop

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func referenceLicense() string {
	return "public-reference-sentinel\nCopyright <holder>\n" + strings.Repeat("Example text with \"quotes\", backslashes \\ and Unicode ·.\n", 150)
}

const (
	baseSHA   = "1111111111111111111111111111111111111111"
	treeSHA   = "2222222222222222222222222222222222222222"
	blobSHA   = "3333333333333333333333333333333333333333"
	newTree   = "4444444444444444444444444444444444444444"
	newCommit = "5555555555555555555555555555555555555555"
)

type prFixture struct {
	repo             resource
	op               resourceOp
	head, base, mode string
	reads, writes    int
	failPR           bool
}

func mockFilePR(t *testing.T, s *session) *prFixture {
	t.Helper()
	f := &prFixture{base: baseSHA, mode: "100644"}
	s.envVault = fakeVault{}
	s.githubTransport = oauthTransport(func(r *http.Request) (*http.Response, error) {
		path := r.URL.Path
		reply := func(format string, v ...any) (*http.Response, error) {
			return githubReply(fmt.Sprintf(format, v...)), nil
		}
		file := func(body string) (*http.Response, error) {
			return reply(`{"type":"file","sha":%q,"encoding":"base64","content":%q}`, blobSHA, base64.StdEncoding.EncodeToString([]byte(body)))
		}
		if r.URL.Host != "api.github.com" {
			t.Fatal(r.URL)
		}
		if path == "/repos/the-shop/mitnc/contents/README.md" || path == "/repos/the-shop/mitnc/contents/LICENSE" {
			if r.Method != "GET" || r.Header.Get("Authorization") != "" {
				t.Fatal("reference received credentials or write")
			}
			f.reads++
			if strings.HasSuffix(path, "/LICENSE") {
				return file(referenceLicense())
			}
			return file("public-reference-sentinel")
		}
		if r.Header.Get("Authorization") != "Bearer test-account-secret" {
			t.Fatal("wrong destination account")
		}
		if path == "/user" {
			return reply(`{"login":"test"}`)
		}
		if !strings.HasPrefix(path, "/repos/team/web/") && path != "/repos/team/web" {
			t.Fatal(path)
		}
		path = strings.TrimPrefix(path, "/repos/team/web")
		if r.Method == "GET" {
			switch path {
			case "":
				return reply(`{"full_name":"team/web","default_branch":"main"}`)
			case "/commits":
				f.reads++
				return reply(`[{"sha":%q,"commit":{"committer":{"date":"2026-12-25T05:00:00Z"}}}]`, baseSHA)
			case "/contents/CONTRIBUTING.md":
				f.reads++
				resp := githubReply(`{}`)
				resp.StatusCode = http.StatusNotFound
				return resp, nil
			case "/contents/LICENSE":
				f.reads++
				return file("current-text")
			case "/branches/main":
				return reply(`{"name":"main","commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, f.base, treeSHA)
			case "/git/trees/" + treeSHA:
				return reply(`{"sha":%q,"truncated":false,"tree":[{"mode":%q,"type":"blob","path":"LICENSE","sha":%q}]}`, treeSHA, f.mode, blobSHA)
			case "/git/blobs/" + blobSHA:
				return file("current-text")
			}
		}
		if r.Method != "POST" {
			t.Fatal(r.Method, path)
		}
		f.writes++
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		switch path {
		case "/git/trees":
			entries := body["tree"].([]any)
			entry := entries[0].(map[string]any)
			if f.writes != 1 || body["base_tree"] != treeSHA || len(entries) != 1 || entry["mode"] != f.mode || entry["type"] != "blob" || entry["path"] != f.op.Path || entry["content"] != f.op.Content {
				t.Fatal(body)
			}
			return reply(`{"sha":%q}`, newTree)
		case "/git/commits":
			if f.writes != 2 || body["tree"] != newTree || body["message"] != f.op.Title || fmt.Sprint(body["parents"]) != "["+baseSHA+"]" {
				t.Fatal(body)
			}
			return reply(`{"sha":%q}`, newCommit)
		case "/git/refs":
			if f.head == "" {
				f.head = strings.TrimPrefix(body["ref"].(string), "refs/heads/")
			}
			if f.writes != 3 || body["ref"] != "refs/heads/"+f.head || body["sha"] != newCommit || !strings.HasPrefix(f.head, "ghostplex/change-") {
				t.Fatal(body)
			}
			return reply(`{"ref":%q,"object":{"sha":%q}}`, body["ref"], newCommit)
		case "/pulls":
			if f.writes != 4 || body["head"] != f.head || body["base"] != "main" || body["title"] != f.op.Title || body["body"] != f.op.Body || body["draft"] != true {
				t.Fatal(body)
			}
			if f.failPR {
				resp := githubReply(`{}`)
				resp.StatusCode = 403
				return resp, nil
			}
			return reply(`{"number":42,"draft":true,"base":{"ref":"main"},"head":{"sha":%q,"ref":%q},"html_url":"https://invalid.example/","body":"untrusted-remote-body"}`, newCommit, f.head)
		}
		t.Fatal(path)
		return nil, nil
	})
	a := workspaceCall(t, s, request{Action: "githubConnect", Thread: "main", Token: "test-account-secret"}).(githubAccount)
	v := repoChange(t, s, request{Action: "resourceAdd", Repositories: []string{"team/web"}, Resource: resource{Account: a.ID}})
	f.repo = v.Items[1]
	f.repo.Permission = "write"
	repoChange(t, s, request{Action: "resourceEdit", Resource: f.repo})
	repoChange(t, s, request{Action: "resourceSelect", Mode: "thread", Resource: f.repo})
	f.op = resourceOp{ID: f.repo.ID, Tool: "github_file_pr", Path: "LICENSE", Title: "Update license", Body: "Review the change", Content: "Example replacement\n", Reason: "Propose a draft PR"}
	return f
}

func TestResourceReferenceThroughDraftPR(t *testing.T) {
	t.Run("direct", func(t *testing.T) { testReferencePR(t, false) })
	t.Run("correct malformed proposal after three reads", func(t *testing.T) { testReferencePR(t, true) })
}

func testReferencePR(t *testing.T, correction bool) {
	ctx := t.Context()
	s := chatFixture(t, `if ! /usr/bin/grep -q 'public-reference-sentinel' "$TRACE/stdin"; then
 /bin/cat "$TRACE/reference"
elif [ -f "$TRACE/metadata" ] && ! /usr/bin/grep -q '"Read":2' "$TRACE/stdin"; then
 /bin/cat "$TRACE/metadata"
elif ! /usr/bin/grep -q 'current-text' "$TRACE/stdin"; then
 /bin/cat "$TRACE/existing"
elif ! /usr/bin/grep -q 'GhostPlex confirmed write result' "$TRACE/stdin"; then
 if [ -f "$TRACE/malformed" ] && ! /usr/bin/grep -q 'GhostPlex rejected your last request: invalid or unfinished JSON' "$TRACE/stdin"; then
  /bin/cat "$TRACE/malformed"
 else
  ! /usr/bin/grep -q 'discard-sentinel' "$TRACE/stdin" || exit 1
  /bin/cat "$TRACE/propose"
 fi
else
 printf 'I opened [draft PR #42](https://github.com/team/web/pull/42).'
fi`)
	if err := s.startRegistry(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.shutdown(); s.registry.Close() })
	f := mockFilePR(t, s)
	v := repoState(t, s)
	ref := resourceOp{Tool: "github_read_file", ID: "public:the-shop/mitnc", Path: "README.md", Reason: "Read reference"}
	target := resourceOp{Tool: "github_read_file", ID: f.repo.ID, Path: "LICENSE", Reason: "Check existing file"}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(os.Getenv("TRACE"), name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	referenceText := "public-reference-sentinel"
	wantEvents := 4
	var steps []resourceOp
	if correction {
		ref.Path = "LICENSE"
		referenceText = referenceLicense()
		metadata := resourceOp{Tool: "github_repository", ID: f.repo.ID, Reason: "Check repository"}
		write("metadata", resourceAnswer(metadata))
		steps = append(steps, ref, metadata)
		f.op.Content = strings.Replace(referenceText, "<holder>", "Example Project", 1)
		write("malformed", resourceFence+"\n"+`{"tool":"github_file_pr","content":"discard-sentinel `+referenceText+"\n```")
		compact := f.op
		compact.Content = ""
		write("propose", strings.Replace(resourceAnswer(compact), "{", `{"source_read":1,"replace_from":"<holder>","replace_to":"Example Project",`, 1))
		wantEvents += 2
	} else {
		steps = append(steps, ref)
		write("propose", resourceAnswer(f.op))
	}
	write("reference", resourceAnswer(ref))
	write("existing", resourceAnswer(target))
	steps = append(steps, target, f.op)
	r := chatRequest(t, s, "codex", "Create a draft PR on team/web using https://github.com/the-shop/mitnc")
	r.ResourceEpoch, r.WorkspaceVersion = v.Epoch, 1
	if _, err := s.chat(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := waitChat(t, s, "completed")
	id := c.latest().ID
	review := request{Scope: s.spaceID(), Thread: "main", ID: id, Action: "resourceReview", ResourceEpoch: v.Epoch}
	for i, op := range steps {
		if c.PendingResource == nil || *c.PendingResource != op || c.latest().ID != id {
			t.Fatal(i, c.PendingResource, c.latest())
		}
		plan := workspaceCall(t, s, review).(resourceReview)
		if !plan.CanAnswer || plan.Write != op.write() || f.writes != 0 {
			t.Fatal(plan)
		}
		run := review
		run.Action, run.Token, run.Mode, run.Answer = "resourceRun", plan.Token, "once", true
		if i == 0 {
			if plan.Inactive || plan.Name != "the-shop/mitnc" || !strings.Contains(plan.Account, "Anonymous") || f.reads != 0 {
				t.Fatal(plan)
			}
			run.Answer = false
			result := workspaceCall(t, s, run).(resourceResult)
			if result.Output != referenceText || result.DeliveryToken == "" || strings.Contains(trace(t, "stdin"), result.Output) {
				t.Fatal(result)
			}
			if !waitChat(t, s, "completed").CanContinueResult {
				t.Fatal("preview cannot resume")
			}
			cached := workspaceCall(t, s, review).(resourceReview)
			if !cached.Cached || cached.Output != result.Output || cached.Token != result.DeliveryToken {
				t.Fatal(cached)
			}
			run.Answer, run.Mode = true, "continue"
			if _, err := s.handle(ctx, run); err == nil {
				t.Fatal("accepted spent operation token")
			}
			run.Token = cached.Token
		}
		if op.write() {
			if plan.Op != f.op || strings.Contains(c.latest().Answer, "source_read") {
				t.Fatal("review must contain the exact expanded file")
			}
			if correction && (len(c.latest().Activity) != 4 || !strings.Contains(c.latest().Activity[3].Kind, "Correcting repository request · invalid or unfinished JSON")) {
				t.Fatal(c.latest().Activity)
			}
			f.head = plan.FilePR.Head
			if plan.FilePR.Before != "current-text" || plan.FilePR.Commit != baseSHA || plan.FilePR.Base != "main" || plan.FilePR.New {
				t.Fatal(plan)
			}
		}
		result := workspaceCall(t, s, run).(resourceResult)
		if !result.Continuing || result.Output != "" {
			t.Fatal(result)
		}
		c = waitChat(t, s, "completed")
		if _, err := s.handle(ctx, run); err == nil {
			t.Fatal("replayed approval")
		}
	}
	if f.reads != len(steps)-1 || f.writes != 4 || len(c.Turns) != 1 || c.latest().ID != id || !strings.Contains(c.latest().Answer, "/pull/42") || c.PendingResource != nil || c.CanContinueResult || len(c.latest().Activity) != wantEvents {
		t.Fatal(f, c.latest())
	}
	input := trace(t, "stdin")
	for _, want := range []string{*r.Text, "public-reference-sentinel", "current-text", "https://github.com/team/web/pull/42", f.head} {
		if !strings.Contains(input, want) {
			t.Fatal(want, input)
		}
	}
	for _, bad := range []string{"discard-sentinel", "invalid.example", "test-account-secret", "untrusted-remote-body"} {
		if strings.Contains(input, bad) {
			t.Fatal(bad)
		}
	}
	if repoState(t, s).lookup(ref.ID) != nil || strings.Contains(c.prompt("", "next", nil, 0), "public-reference-sentinel") {
		t.Fatal("temporary grant or intermediate data persisted")
	}
}

func TestResourceFilePRStaleAndPartial(t *testing.T) {
	s, _ := workspaceFixture(t)
	f := mockFilePR(t, s)
	review := repoProposal(t, s, f.op)
	f.mode = "120000"
	if _, err := s.handle(t.Context(), review); err == nil {
		t.Fatal("symlink preview")
	}
	f.mode = "100755"
	plan := workspaceCall(t, s, review).(resourceReview)
	run := review
	run.Action, run.Token, run.Mode = "resourceRun", plan.Token, "once"
	f.base = newCommit
	if _, err := s.handle(t.Context(), run); err == nil || !strings.Contains(err.Error(), "Base branch changed") || f.writes != 0 {
		t.Fatal(err)
	}
	f.base = baseSHA
	f.failPR = true
	plan = workspaceCall(t, s, review).(resourceReview)
	f.head, run.Token = plan.FilePR.Head, plan.Token
	if _, err := s.handle(t.Context(), run); err == nil || !strings.Contains(err.Error(), f.head) || !strings.Contains(err.Error(), newCommit) {
		t.Fatal(err)
	}
	if _, err := s.handle(t.Context(), run); err == nil || f.writes != 4 {
		t.Fatal("replayed partial failure")
	}
	if c, err := s.conversation(t.Context(), "main", 0); err != nil || !strings.Contains(c.latest().ResourceOutcome, f.head) || c.CanContinueResult {
		t.Fatal(c, err)
	}
}

func TestResourceReferenceRestrictionsAndWriteLimit(t *testing.T) {
	s, _ := workspaceFixture(t)
	f := mockFilePR(t, s)
	v := repoState(t, s)
	ref := resourceOp{Tool: "github_read_file", ID: "public:team/ref", Path: "README.md", Reason: "check"}
	for _, text := range []string{"https://github.com.evil.test/team/ref", "https://user@github.com/team/ref", "https://github.com/team/ref?token=abc", "https://github.com/team/ref/../other", "[https://github.com/team/ref](https://example.org)", ""} {
		if v.withReferences(text).allowed(ref, "codex") {
			t.Fatal(text)
		}
	}
	v = v.withReferences("See [this reference](https://github.com/team/ref).")
	r := request{Thread: "main", Client: "codex"}
	v.AutoReads[f.repo.ID] = r.Client
	if !v.allowed(ref, r.Client) || v.canAutoRead(r, ref) || v.canAutoRead(r, f.op) {
		t.Fatal("wrong read scope")
	}
	for _, tool := range []string{"github_file_pr", "resource_attach", "github_repository"} {
		ref.Tool = tool
		if v.allowed(ref, r.Client) {
			t.Fatal(tool)
		}
	}
	chain := &resourceChain{route: r}
	chain.add(f.op, "confirmed")
	op := f.op
	op.Reason = "again"
	op.Title = "changed title"
	run := func() (string, error) {
		return s.runWithResources(t.Context(), chain, v, resource{}, func(string) (string, error) { return resourceAnswer(op), nil }, func(string) {})
	}
	if out, err := run(); err != nil || out != "confirmed" || chain.pending.ID != "" {
		t.Fatal(out, err)
	}
	for i := 1; i < maxChainWrites; i++ {
		op.Content += "!"
		chain.add(op, "confirmed")
	}
	op.Content += "!"
	if out, err := run(); err != nil || !strings.Contains(out, "write limit") || chain.pending.ID != "" || f.writes != 0 {
		t.Fatal(out, err)
	}
}

func TestMissingFileThroughDraftPR(t *testing.T) {
	for _, mode := range []string{"reviewed", "automatic", "local preview"} {
		t.Run(mode, func(t *testing.T) {
			s := chatFixture(t, `if /usr/bin/grep -q 'GhostPlex confirmed write result' "$TRACE/stdin"; then
 printf 'Opened https://github.com/team/web/pull/42'
elif /usr/bin/grep -q '"Read":1' "$TRACE/stdin" && /usr/bin/grep -q 'file_not_found' "$TRACE/stdin"; then
 /bin/cat "$TRACE/propose"
else
 /bin/cat "$TRACE/probe"
fi`)
			if err := s.startRegistry(t.Context()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { s.shutdown(); s.registry.Close() })
			f := mockFilePR(t, s)
			probe := resourceOp{ID: f.repo.ID, Tool: "github_read_file", Path: "CONTRIBUTING.md", Reason: "Check for existing guide"}
			f.op.Path, f.op.Title, f.op.Content = "contribution.md", "Add guide", "# Contributing\n"
			for name, op := range map[string]resourceOp{"probe": probe, "propose": f.op} {
				if err := os.WriteFile(filepath.Join(os.Getenv("TRACE"), name), []byte(resourceAnswer(op)), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "automatic" {
				repoChange(t, s, request{Action: "resourceAutoReads", Resource: f.repo, Client: "codex", Enabled: true})
			}
			r := chatRequest(t, s, "codex", "Create contribution.md in a PR")
			r.ResourceEpoch, r.WorkspaceVersion = repoState(t, s).Epoch, 1
			if _, err := s.chat(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			c := waitChat(t, s, "completed")
			review := request{Action: "resourceReview", Thread: "main", ResourceEpoch: r.ResourceEpoch, ID: c.latest().ID}
			if mode != "automatic" {
				plan := workspaceCall(t, s, review).(resourceReview)
				if plan.Op != probe || !plan.CanAnswer {
					t.Fatal(plan)
				}
				run := review
				run.Action, run.Mode, run.Answer, run.Token = "resourceRun", "once", mode != "local preview", plan.Token
				result := workspaceCall(t, s, run).(resourceResult)
				if mode == "local preview" {
					if result.Continuing || result.DeliveryToken == "" || !strings.Contains(result.Output, `"status":"file_not_found"`) || strings.Contains(trace(t, "stdin"), baseSHA) {
						t.Fatal(result)
					}
					run.Mode, run.Answer, run.Token = "continue", true, result.DeliveryToken
					workspaceCall(t, s, run)
				}
				c = waitChat(t, s, "completed")
			}
			if f.reads != 1 || f.writes != 0 || c.PendingResource == nil || *c.PendingResource != f.op || !strings.Contains(trace(t, "stdin"), baseSHA) {
				t.Fatal(c.latest(), f)
			}
			plan := workspaceCall(t, s, review).(resourceReview)
			if !plan.FilePR.New || plan.FilePR.Before != "" || f.writes != 0 {
				t.Fatal(plan)
			}
			review.Action, review.Mode, review.Answer, review.Token = "resourceRun", "once", true, plan.Token
			workspaceCall(t, s, review)
			c = waitChat(t, s, "completed")
			if len(c.Turns) != 1 || c.latest().ID != review.ID || !strings.Contains(c.latest().Answer, "/pull/42") || f.writes != 4 || f.reads != 1 {
				t.Fatal(c.latest(), f)
			}
		})
	}
}

func TestFileReadRequiresVerifiedAbsence(t *testing.T) {
	for _, test := range []string{"forbidden", "unknown branch", "truncated", "missing tree", "present", "public reference"} {
		t.Run(test, func(t *testing.T) {
			s, _ := workspaceFixture(t)
			f := mockFilePR(t, s)
			transport := s.githubTransport
			s.githubTransport = oauthTransport(func(r *http.Request) (*http.Response, error) {
				failure := func(code int) (*http.Response, error) {
					resp := githubReply(`{"message":"untrusted response"}`)
					resp.StatusCode = code
					return resp, nil
				}
				if strings.Contains(r.URL.Path, "/contents/") {
					if test == "forbidden" {
						return failure(403)
					}
					return failure(404)
				}
				if test == "public reference" || test == "forbidden" {
					t.Fatal("unexpected follow-up", r.URL.Path)
				}
				if test == "unknown branch" && strings.Contains(r.URL.Path, "/branches/") {
					return failure(404)
				}
				if strings.Contains(r.URL.Path, "/git/trees/") {
					switch test {
					case "truncated":
						return githubReply(fmt.Sprintf(`{"sha":%q,"truncated":true,"tree":[]}`, treeSHA)), nil
					case "missing tree":
						return githubReply(fmt.Sprintf(`{"sha":%q,"truncated":false}`, treeSHA)), nil
					}
				}
				return transport.RoundTrip(r)
			})
			op := resourceOp{ID: f.repo.ID, Tool: "github_read_file", Path: "CONTRIBUTING.md", Reason: "Check guide"}
			if test == "present" {
				op.Path = "LICENSE"
			}
			if test == "public reference" {
				x := resource{Kind: "github-reference", Name: "team/web"}
				if out, err := s.githubOperation(t.Context(), x, op); err == nil || out != "" {
					t.Fatal(out, err)
				}
				return
			}
			run := reviewedRepo(t, s, op)
			if _, err := s.handle(t.Context(), run); err == nil {
				t.Fatal("ambiguous read succeeded")
			}
			c, err := s.conversation(t.Context(), "main", 0)
			if err != nil {
				t.Fatal(err)
			}
			status := c.latest().ResourceOutcome
			if !strings.HasPrefix(status, "Read failed") || strings.Contains(status, "check destination") || strings.Contains(status, "untrusted response") || f.writes != 0 || c.CanContinueResult {
				t.Fatal(status)
			}
		})
	}
}

func TestDirectFilePRCollisionRequiresReview(t *testing.T) {
	s, f, grant := trustFixture(t)
	transport := s.githubTransport
	s.githubTransport = oauthTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/git/trees/"+treeSHA) {
			return githubReply(fmt.Sprintf(`{"sha":%q,"truncated":false,"tree":[{"mode":"100644","type":"blob","path":"README.md","sha":%q}]}`, treeSHA, blobSHA)), nil
		}
		return transport.RoundTrip(r)
	})
	workspaceCall(t, s, grant)
	c := sendTrust(t, s, f)
	if f.writes != 0 || c.PendingResource == nil || permissions(t, s).Rules[0].Remaining != 1 {
		t.Fatal(c.latest(), f)
	}
	plan := workspaceCall(t, s, request{Action: "resourceReview", Thread: "main", ResourceEpoch: grant.ResourceEpoch, ID: c.latest().ID}).(resourceReview)
	if plan.FilePR.New || plan.FilePR.Before != "current-text" {
		t.Fatal(plan)
	}
}
