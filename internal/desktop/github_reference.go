package desktop

import (
	"regexp"
	"strings"
)

var markdownLink = regexp.MustCompile(`\[[^]\n]*\]\(([^)\s]+)\)`)

// Derive temporary references only from the original user message, never
// the prompt (which also contains history, tool results and model output).
// Do not modify the workspace, its selection, or an existing account grant.
func (v *resourceView) withReferences(text string) *resourceView {
	if !strings.Contains(text, "https://github.com/") {
		return v
	}
	out := *v
	out.Items = v.Items[:len(v.Items):len(v.Items)]
	// Match Markdown link destinations, not their display labels.
	text = markdownLink.ReplaceAllString(text, " $1 ")
	for _, word := range strings.Fields(text) {
		link := strings.TrimLeft(word, "(<[\"'`")
		if !strings.HasPrefix(link, "https://github.com/") {
			continue
		}
		name, err := normalizeRepo(strings.TrimRight(link, ")>]\"'`,;.!?"))
		if err != nil || out.lookup("public:"+name) != nil {
			continue
		}
		out.Items = append(out.Items, resource{Kind: "github-reference", ID: "public:" + name, Name: name, Permission: "read", Health: "Anonymous · this message only"})
		if len(out.Items)-len(v.Items) == 4 {
			break
		}
	}
	return &out
}
