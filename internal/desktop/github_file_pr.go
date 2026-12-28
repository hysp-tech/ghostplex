package desktop

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// All objects in a preview are addressed by immutable SHA. Only the branch
// tip and default branch selection need to be re-resolved on approval.
type filePRPlan struct {
	Base, Head, Commit, Tree, Mode, Before string
	New                                    bool
}

func (s *session) prepareFilePR(ctx context.Context, x resource, p resourceOp) (filePRPlan, error) {
	access, err := s.githubAccess(ctx, x.Account)
	if err != nil {
		return filePRPlan{}, err
	}
	plan, err := access.filePRBase(ctx, x, "ghostplex/change-"+strings.ToLower(rand.Text()[:12]))
	if err == nil {
		err = access.previewFilePR(ctx, x, p, &plan)
	}
	return plan, err
}

func (s *session) recheckFilePR(ctx context.Context, x resource, reviewed filePRPlan) error {
	access, err := s.githubAccess(ctx, x.Account)
	if err != nil {
		return err
	}
	current, err := access.filePRBase(ctx, x, reviewed.Head)
	if err != nil {
		return err
	}
	if current.Commit != reviewed.Commit || current.Tree != reviewed.Tree || current.Base != reviewed.Base {
		return errors.New("Base branch changed. Reopen review to inspect the current file. Nothing was written.")
	}
	return nil
}

func (a githubAccess) filePRBase(ctx context.Context, x resource, head string) (filePRPlan, error) {
	plan, err := a.branchSnapshot(ctx, x)
	if err != nil {
		return plan, err
	}
	if !validBranch(head) || !strings.HasPrefix(head, "ghostplex/") || plan.Base == head {
		return plan, errResources
	}
	plan.Head = head
	return plan, nil
}

func (a githubAccess) branchSnapshot(ctx context.Context, x resource) (filePRPlan, error) {
	plan := filePRPlan{Base: x.Branch}
	root := "/repos/" + x.Name
	if plan.Base == "" {
		var repo githubRow
		if err := a.api(ctx, root, nil, &repo); err != nil {
			return plan, err
		}
		if !strings.EqualFold(repo.FullName, x.Name) {
			return plan, errResources
		}
		plan.Base = repo.Default
	}
	if !validBranch(plan.Base) {
		return plan, errResources
	}
	var branch struct {
		Name   string
		Commit struct {
			SHA    string
			Commit struct{ Tree struct{ SHA string } }
		}
	}
	if err := a.api(ctx, root+"/branches/"+url.PathEscape(plan.Base), nil, &branch); err != nil {
		return plan, err
	}
	plan.Commit, plan.Tree = branch.Commit.SHA, branch.Commit.Commit.Tree.SHA
	if branch.Name != plan.Base || !gitSHA.MatchString(plan.Commit) || !gitSHA.MatchString(plan.Tree) {
		return plan, errors.New("Could not verify the GitHub base branch.")
	}
	return plan, nil
}

type githubTreeEntry struct{ Path, Type, Mode, SHA string }

// A nil entry without an error means only the leaf is absent. Never infer
// absence from a Contents 404, a partial listing or a missing parent.
func (a githubAccess) fileEntry(ctx context.Context, x resource, tree, path string) (*githubTreeEntry, error) {
	parts := strings.Split(path, "/")
	if len(parts) > 5 || !safeResourcePath(path) {
		return nil, errResources
	}
	for i, part := range parts {
		var listing struct {
			SHA       string
			Truncated *bool
			Tree      []githubTreeEntry
		}
		if err := a.api(ctx, "/repos/"+x.Name+"/git/trees/"+tree, nil, &listing); err != nil {
			return nil, err
		}
		if listing.SHA != tree || listing.Truncated == nil || *listing.Truncated || listing.Tree == nil {
			return nil, errors.New("Could not verify the entire GitHub directory. Use an isolated worktree instead.")
		}
		var found *githubTreeEntry
		for _, entry := range listing.Tree {
			if entry.Path == "" {
				return nil, errResources
			}
			if entry.Path == part {
				if found != nil || !gitSHA.MatchString(entry.SHA) {
					return nil, errResources
				}
				found = &entry
			}
		}
		if i == len(parts)-1 {
			return found, nil
		}
		if found == nil || found.Type != "tree" || found.Mode != "040000" {
			return nil, errors.New("Choose an existing directory for the new file.")
		}
		tree = found.SHA
	}
	return nil, errResources
}

// Walk tree entries rather than Contents, which may follow symlinks. Only
// replace a regular text blob or create one in an existing directory.
func (a githubAccess) previewFilePR(ctx context.Context, x resource, p resourceOp, plan *filePRPlan) error {
	entry, err := a.fileEntry(ctx, x, plan.Tree, p.Path)
	if err != nil {
		return err
	}
	if entry == nil {
		plan.New, plan.Mode = true, "100644"
		return nil
	}
	if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") {
		return errors.New("Only regular files can be replaced.")
	}
	var blob struct{ SHA, Content, Encoding string }
	if err := a.api(ctx, "/repos/"+x.Name+"/git/blobs/"+entry.SHA, nil, &blob); err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(blob.Content)
	if err != nil || blob.SHA != entry.SHA || blob.Encoding != "base64" {
		return errResources
	}
	before, err := textResult(raw)
	if err != nil {
		return err
	}
	if a.token != "" && strings.Contains(before, a.token) {
		return errResources
	}
	if before == p.Content {
		return errors.New("The proposed file is already identical on the base branch. No PR needed.")
	}
	plan.Before, plan.Mode = before, entry.Mode
	return nil
}

func (a githubAccess) createFilePR(ctx context.Context, x resource, p resourceOp, plan filePRPlan) (string, error) {
	root := "/repos/" + x.Name + "/git/"
	create := func(path string, body any) (string, error) {
		var obj struct{ SHA string }
		if err := a.api(ctx, root+path, body, &obj); err != nil {
			return "", err
		}
		if !gitSHA.MatchString(obj.SHA) {
			return "", errors.New("GitHub did not confirm the new object.")
		}
		return obj.SHA, nil
	}
	change := map[string]string{"path": p.Path, "mode": plan.Mode, "type": "blob", "content": p.Content}
	tree, err := create("trees", map[string]any{"base_tree": plan.Tree, "tree": []any{change}})
	if err != nil {
		return "", fmt.Errorf("Could not prepare file; no branch created: %w", err)
	}
	if tree == plan.Tree {
		return "", errors.New("No file change. No branch created.")
	}
	commit, err := create("commits", map[string]any{"message": p.Title, "tree": tree, "parents": []string{plan.Commit}})
	if err != nil {
		return "", fmt.Errorf("Could not commit file; no branch created: %w", err)
	}
	// Create only: never update an existing ref, even if the name collides.
	ref := "refs/heads/" + plan.Head
	var created struct {
		Ref    string
		Object struct{ SHA string }
	}
	if err = a.api(ctx, root+"refs", map[string]string{"ref": ref, "sha": commit}, &created); err != nil {
		return "", fmt.Errorf("Check branch %s before retrying. No PR requested: %w", plan.Head, err)
	}
	if created.Ref != ref || created.Object.SHA != commit {
		return "", fmt.Errorf("Could not verify branch %s. No PR requested.", plan.Head)
	}
	p.Head, p.Base = plan.Head, plan.Base
	out, err := a.openDraftPR(ctx, x, p, commit)
	if err != nil {
		return "", fmt.Errorf("Created %s on %s. Check GitHub for an existing PR before opening one from this branch into %s: %w", commit, plan.Head, plan.Base, err)
	}
	return out, nil
}

func (a githubAccess) openDraftPR(ctx context.Context, x resource, p resourceOp, commit string) (string, error) {
	var row struct {
		Number     int
		Draft      bool
		Head, Base struct{ SHA, Ref string }
	}
	err := a.api(ctx, "/repos/"+x.Name+"/pulls", map[string]any{"title": p.Title, "body": p.Body, "head": p.Head, "base": p.Base, "draft": true}, &row)
	if err != nil {
		return "", err
	}
	if row.Number <= 0 || !row.Draft || row.Base.Ref != p.Base || row.Head.Ref != p.Head || commit != "" && row.Head.SHA != commit {
		return "", errors.New("GitHub did not confirm the requested PR. Check the repository before retrying.")
	}
	return fmt.Sprintf("Draft PR #%d: https://github.com/%s/pull/%d\n%s → %s", row.Number, x.Name, row.Number, p.Head, p.Base), nil
}
