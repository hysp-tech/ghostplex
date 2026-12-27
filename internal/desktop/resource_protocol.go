package desktop

import (
	"encoding/json"
	"errors"
	"strings"
)

const (
	resourceFence   = "```ghostplex-resource"
	maxResourceText = 24 << 10
	maxPRRequest    = 64 << 10
)

// These shortcuts are only valid in a live CLI reply. The database, review
// token and executor always refer to a fully resolved, self-contained op.
type resourceWire struct {
	resourceOp
	SourceRead  *int    `json:"source_read"`
	ReplaceFrom *string `json:"replace_from"`
	ReplaceTo   *string `json:"replace_to"`
}

func parseResource(answer string) *resourceOp {
	p, _, _ := decodeResource(answer, nil)
	return p
}

// Return the exact request to save, or a fixed diagnostic safe for activity
// and a corrective prompt. Never echo the model's keys, values or raw errors.
func decodeResource(answer string, chain *resourceChain) (*resourceOp, string, string) {
	body, ok := strings.CutPrefix(strings.TrimSpace(answer), resourceFence)
	if !ok {
		return nil, answer, ""
	}
	if len(answer) > maxPRRequest {
		return nil, "", "request exceeds 64 KiB"
	}
	// Some CLIs flatten fence newlines into spaces.
	if len(body) == 0 || !strings.ContainsAny(body[:1], " \t\r\n") {
		return nil, "", "missing space or newline after the request tag"
	}
	body, ok = strings.CutSuffix(body, "```")
	if !ok {
		return nil, "", "missing closing fence or extra text after it"
	}
	d := json.NewDecoder(strings.NewReader(body))
	d.DisallowUnknownFields()
	var w resourceWire
	if err := d.Decode(&w); err != nil {
		var wrongType *json.UnmarshalTypeError
		switch {
		case errors.As(err, &wrongType):
			return nil, "", "wrong JSON value type"
		case strings.HasPrefix(err.Error(), "json: unknown field "):
			return nil, "", "unsupported JSON field"
		default:
			return nil, "", "invalid or unfinished JSON"
		}
	}
	p := &w.resourceOp
	switch {
	case strings.TrimSpace(body[d.InputOffset():]) != "":
		return nil, "", "extra text or multiple requests in one reply"
	case p.Tool != "github_file_pr" && len(answer) > 16<<10:
		return nil, "", "request exceeds 16 KiB"
	case strings.TrimSpace(p.Tool) == "" || strings.TrimSpace(p.ID) == "":
		return nil, "", "missing tool or repository ID"
	case strings.TrimSpace(p.Reason) == "" || len(p.Reason) > 500:
		return nil, "", "reason must be 1–500 bytes"
	}
	if w.SourceRead != nil || w.ReplaceFrom != nil || w.ReplaceTo != nil {
		if problem := w.expand(chain); problem != "" {
			return nil, "", problem
		}
		var buf strings.Builder
		buf.WriteString(resourceFence + "\n")
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(p); err != nil || buf.Len()+3 > maxPRRequest {
			return nil, "", "expanded file request exceeds 64 KiB"
		}
		answer = buf.String() + "```"
	}
	if p.Tool == "github_file_pr" {
		if problem := p.filePRProblem(); problem != "" {
			return nil, "", problem
		}
	}
	return p, answer, ""
}

func (w *resourceWire) expand(chain *resourceChain) string {
	if chain == nil || w.Tool != "github_file_pr" || w.SourceRead == nil || w.Content != "" {
		return "source_read requires a single-file PR without content"
	}
	for _, read := range chain.seen {
		if read.read != *w.SourceRead || read.op.Tool != "github_read_file" || !strings.HasPrefix(read.op.ID, "public:") {
			continue
		}
		w.Content = read.output
		if w.ReplaceFrom != nil || w.ReplaceTo != nil {
			if w.ReplaceFrom == nil || w.ReplaceTo == nil || *w.ReplaceFrom == "" || strings.Count(w.Content, *w.ReplaceFrom) != 1 {
				return "provide replace_to and a replace_from that matches exactly once"
			}
			w.Content = strings.Replace(w.Content, *w.ReplaceFrom, *w.ReplaceTo, 1)
		}
		return ""
	}
	return "source_read must identify a public reference file shared in this reply"
}

func (p resourceOp) filePRProblem() string {
	switch {
	case !safeResourcePath(p.Path) || strings.Count(p.Path, "/") >= 5:
		return "single-file PR needs an allowed relative path of up to five segments"
	case len(p.Content) > maxResourceText:
		return "proposed file exceeds 24 KiB"
	case strings.TrimSpace(p.Content) == "" || strings.ContainsRune(p.Content, 0):
		return "single-file PR needs nonempty text content or a public source_read"
	case strings.TrimSpace(p.Title) == "" || len(p.Title) > 200 || strings.ContainsAny(p.Title, "\r\n\x00"):
		return "PR title must be one line of 1–200 bytes"
	case p.Base != "" || p.Head != "" || p.Number != 0 || p.Query != "":
		return "single-file PR does not accept base, head, number or query"
	}
	return ""
}
