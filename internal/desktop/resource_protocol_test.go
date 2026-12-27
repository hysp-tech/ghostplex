package desktop

import (
	"strings"
	"testing"
)

func TestResourceRequestDiagnostics(t *testing.T) {
	pr := resourceOp{Tool: "github_file_pr", ID: "dest", Reason: "propose", Title: "Update", Path: "LICENSE", Content: strings.Repeat("a", maxResourceText)}
	if got := parseResource(resourceAnswer(pr)); got == nil || *got != pr {
		t.Fatal("valid 24 KiB PR did not round trip")
	}
	pr.Content += "!"
	for _, test := range []struct{ answer, want string }{
		{resourceAnswer(pr), "24 KiB"},
		{resourceFence + strings.Repeat(" ", maxPRRequest), "64 KiB"},
		{resourceAnswer(resourceOp{Tool: "github_comment", Body: strings.Repeat("a", 16<<10)}), "16 KiB"},
		{resourceFence + " {}", "closing fence"},
		{resourceFence + " {} {} ```", "multiple requests"},
		{resourceFence + ` {"id":5} ` + "```", "wrong JSON value type"},
		{resourceFence + ` {"private-key":true} ` + "```", "unsupported JSON field"},
		{resourceFence + ` {"tool":"github_repository"} ` + "```", "repository ID"},
		{resourceAnswer(resourceOp{Tool: "github_repository", ID: "dest"}), "reason"},
	} {
		p, answer, problem := decodeResource(test.answer, nil)
		if p != nil || answer != "" || !strings.Contains(problem, test.want) || strings.Contains(problem, "private-key") {
			t.Fatalf("expected %s, got %q", test.want, problem)
		}
	}
}

func TestResourceSourceReadScope(t *testing.T) {
	chain := &resourceChain{}
	chain.add(resourceOp{Tool: "github_read_file", ID: "private"}, "private text")
	chain.add(resourceOp{Tool: "github_repository", ID: "dest"}, "metadata")
	chain.add(resourceOp{Tool: "github_read_file", ID: "public:team/example"}, "sample\nsample\n")
	proposal := func(fields string) string {
		return resourceFence + ` {"tool":"github_file_pr","id":"dest","reason":"change","title":"Update file","path":"LICENSE",` + fields + "} ```"
	}
	for _, fields := range []string{
		`"source_read":1`, `"source_read":2`, `"source_read":4`, `"source_read":0`,
		`"source_read":3,"content":"different"`, `"source_read":3,"replace_to":"new"`,
		`"source_read":3,"replace_from":"sample","replace_to":"new"`,
		`"source_read":3,"replace_from":"absent","replace_to":"new"`,
	} {
		if p, _, problem := decodeResource(proposal(fields), chain); p != nil || problem == "" {
			t.Fatal(fields)
		}
	}
	compact := proposal(`"source_read":3`)
	p, saved, problem := decodeResource(compact, chain)
	if problem != "" || p.Content != "sample\nsample\n" || !matchesOperation(saved, *p) || parseResource(compact) != nil {
		t.Fatal("shortcut must resolve only in this chain and save the exact text", problem)
	}
}

func TestResourceCorrectionLimits(t *testing.T) {
	s, _ := workspaceFixture(t)
	v := repoState(t, s)
	x := v.Items[0]
	repoChange(t, s, request{Action: "resourceSelect", Resource: x, Mode: "thread"})
	v = repoChange(t, s, request{Action: "resourceAutoReads", Resource: x, Client: "codex", Enabled: true})
	text := "Check the file"
	r := request{Thread: "main", Text: &text, ResourceEpoch: v.Epoch, Client: "codex"}
	read := resourceOp{ID: x.ID, Tool: "local_read_file", Path: "file.txt", Reason: "Check"}
	bad := resourceFence + ` {"private-key":"private-value"} ` + "```"
	for _, mode := range []string{"exhausted", "web", "budget", "stale", "automatic only", "after write", "corrected read", "selection", "no results"} {
		t.Run(mode, func(t *testing.T) {
			c := &resourceChain{route: r, prompt: text}
			if mode != "no results" {
				c.add(resourceOp{Tool: "local_list_files", ID: x.ID, Reason: "List"}, "file.txt")
			}
			wantCalls := 1
			switch mode {
			case "web":
				c.route.Tools.Web = true
			case "budget":
				c.route.budgeted = true
			case "stale":
				c.route.ResourceEpoch = "stale"
			case "automatic only":
				c.auto = 1
			case "after write":
				c.add(resourceOp{Tool: "github_file_pr"}, "confirmed")
			case "exhausted", "corrected read", "selection":
				wantCalls = 2
			}
			calls := 0
			var events []string
			out, err := s.runWithResources(t.Context(), c, v, resource{}, func(input string) (string, error) {
				calls++
				if calls > wantCalls || strings.Contains(input, "private-") {
					t.Fatal("unexpected retry or raw data", calls)
				}
				if calls == 2 {
					switch mode {
					case "corrected read":
						return resourceAnswer(read), nil
					case "selection":
						return resourceAnswer(resourceOp{Tool: "resource_release", ID: x.ID, Reason: "Release"}), nil
					}
				}
				return bad, nil
			}, func(label string) { events = append(events, label) })
			if err != nil || calls != wantCalls || strings.Contains(out+strings.Join(events, ""), "private-") {
				t.Fatal(calls, out, events, err)
			}
			if mode == "corrected read" {
				if c.pending != read || !matchesOperation(out, read) || len(events) != 1 {
					t.Fatal("corrected read must pause without auto-running", events)
				}
			} else if c.pending.ID != "" || parseResource(out) != nil || mode != "selection" && !strings.Contains(out, "unsupported JSON field") {
				t.Fatal(out)
			}
		})
	}
}
