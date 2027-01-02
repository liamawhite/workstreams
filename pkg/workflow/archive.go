package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type archiveCheckout struct {
	Repository string `yaml:"repository"`
	Path       string `yaml:"path"`
	Branch     string `yaml:"branch,omitempty"`
	Head       string `yaml:"head"`
}

type archivePlan struct {
	SchemaVersion int               `yaml:"schema_version"`
	Checkouts     []archiveCheckout `yaml:"checkouts"`
}

type registeredWorktree struct {
	Path, Branch, Head string
	Locked             bool
}

func registeredWorktrees(ctx context.Context, repository string) ([]registeredWorktree, error) {
	out, err := git(ctx, "", "--git-dir="+repository, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	var worktrees []registeredWorktree
	var current registeredWorktree
	for _, field := range strings.Split(out, "\x00") {
		switch {
		case strings.HasPrefix(field, "worktree "):
			if current.Path != "" {
				worktrees = append(worktrees, current)
			}
			current = registeredWorktree{Path: strings.TrimPrefix(field, "worktree ")}
		case strings.HasPrefix(field, "HEAD "):
			current.Head = strings.TrimPrefix(field, "HEAD ")
		case strings.HasPrefix(field, "branch "):
			current.Branch = strings.TrimPrefix(field, "branch ")
		case field == "locked", strings.HasPrefix(field, "locked "):
			current.Locked = true
		}
	}
	if current.Path != "" {
		worktrees = append(worktrees, current)
	}
	return worktrees, nil
}

func archiveRepository(home, key string) (string, error) {
	// Source names are filenames, not task keys (for example, istio.io).
	if key == "" || key == "." || key == ".." || filepath.Base(key) != key || strings.ContainsAny(key, "\\\x00\r\n") {
		return "", errors.New("archive repository must be a single directory name")
	}
	path := filepath.Join(home, ".repos", key+".git")
	resolved, err := canonicalPath(path)
	if err != nil {
		return "", err
	}
	if resolved != path {
		return "", fmt.Errorf("archive repository must not follow symlinks: %s", path)
	}
	return path, nil
}

func discoverArchivePlan(ctx context.Context, selection Selection) (archivePlan, error) {
	plan := archivePlan{SchemaVersion: SchemaVersion}
	entries, err := os.ReadDir(filepath.Join(selection.Type.Home.Path, ".repos"))
	if errors.Is(err, os.ErrNotExist) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".git") {
			continue
		}
		key := strings.TrimSuffix(entry.Name(), ".git")
		repository, err := archiveRepository(selection.Type.Home.Path, key)
		if err != nil {
			return plan, err
		}
		worktrees, err := registeredWorktrees(ctx, repository)
		if err != nil {
			return plan, err
		}
		for _, worktree := range worktrees {
			rel, err := filepath.Rel(selection.FeatureDir(), worktree.Path)
			if err != nil {
				return plan, err
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			if rel != key {
				return plan, fmt.Errorf("archive expects repository %s at %s, found registered worktree %s", key, filepath.Join(selection.FeatureDir(), key), worktree.Path)
			}
			plan.Checkouts = append(plan.Checkouts, archiveCheckout{Repository: key, Path: worktree.Path, Branch: worktree.Branch, Head: worktree.Head})
		}
	}
	return plan, nil
}

// retainedRemoteRef refreshes remote branches before proving that the checkout's
// commits remain available after removing its local branch. Cached refs alone
// are insufficient: the remote branch may have been deleted since the last fetch.
func retainedRemoteRef(ctx context.Context, repository, head string) (string, error) {
	remotes, err := git(ctx, "", "--git-dir="+repository, "remote")
	if err != nil {
		return "", err
	}
	for _, remote := range strings.Fields(remotes) {
		prefix := "refs/remotes/" + remote + "/"
		if _, err := git(ctx, "", "--git-dir="+repository, "fetch", "--no-tags", "--prune", "--", remote, "+refs/heads/*:"+prefix+"*"); err != nil {
			continue
		}
		refs, err := git(ctx, "", "--git-dir="+repository, "for-each-ref", "--format=%(refname)", "--contains="+head, prefix)
		if err != nil {
			return "", err
		}
		for _, ref := range strings.Fields(refs) {
			if !strings.HasSuffix(ref, "/HEAD") {
				return ref, nil
			}
		}
	}
	return "", errors.New("commits are not retained by a reachable remote branch; push them before archiving (a remote may also be unavailable)")
}

func preflightArchiveCheckout(ctx context.Context, selection Selection, checkout archiveCheckout) (string, error) {
	repository, err := archiveRepository(selection.Type.Home.Path, checkout.Repository)
	if err != nil {
		return "", err
	}
	expected := filepath.Join(selection.FeatureDir(), checkout.Repository)
	resolved, err := canonicalPath(checkout.Path)
	if err != nil || checkout.Path != expected || resolved != expected {
		return "", fmt.Errorf("archive checkout must be a real directory at %s", expected)
	}
	worktrees, err := registeredWorktrees(ctx, repository)
	if err != nil {
		return "", err
	}
	registered := false
	for _, worktree := range worktrees {
		if checkout.Branch != "" && worktree.Branch == checkout.Branch && worktree.Path != checkout.Path {
			return "", fmt.Errorf("branch %s is also checked out at %s", checkout.Branch, worktree.Path)
		}
		if worktree.Path != checkout.Path {
			continue
		}
		registered = true
		if worktree.Locked || worktree.Head != checkout.Head || worktree.Branch != checkout.Branch {
			return "", fmt.Errorf("worktree is locked or changed since archive began: %s", checkout.Path)
		}
	}
	_, statErr := os.Lstat(checkout.Path)
	if registered {
		if statErr != nil {
			return "", fmt.Errorf("registered worktree is missing: %s", checkout.Path)
		}
		common, err := git(ctx, checkout.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil || common != repository {
			return "", fmt.Errorf("checkout does not belong to shared repository %s", repository)
		}
		status, err := git(ctx, checkout.Path, "status", "--porcelain=v1", "--untracked-files=all", "--ignored=matching")
		if err != nil {
			return "", err
		}
		if status != "" {
			return "", fmt.Errorf("worktree has modified, untracked, or ignored files: %s; commit, move, or remove them before archiving", checkout.Path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return "", fmt.Errorf("refusing to remove an unregistered checkout: %s", checkout.Path)
	}
	if checkout.Branch != "" {
		if !strings.HasPrefix(checkout.Branch, "refs/heads/") {
			return "", errors.New("archive branch must be a local branch")
		}
		if _, err := git(ctx, "", "check-ref-format", checkout.Branch); err != nil {
			return "", err
		}
		head, err := git(ctx, "", "--git-dir="+repository, "rev-parse", "--verify", checkout.Branch)
		if err != nil && !registered {
			return "", nil // A previous attempt already removed both surfaces.
		}
		if err != nil || head != checkout.Head {
			return "", fmt.Errorf("local branch changed since archive began: %s", checkout.Branch)
		}
	}
	return retainedRemoteRef(ctx, repository, checkout.Head)
}

func cleanupFeature(ctx context.Context, selection Selection) error {
	journal := filepath.Join(selection.FeatureDir(), ".archive-cleanup.yaml")
	plan, err := discoverArchivePlan(ctx, selection)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(journal); err == nil {
		if !info.Mode().IsRegular() {
			return errors.New("archive cleanup journal must be a regular file")
		}
		var pending archivePlan
		if err := decode(journal, &pending); err != nil {
			return err
		}
		for _, checkout := range pending.Checkouts {
			found := false
			for _, current := range plan.Checkouts {
				if checkout.Path == current.Path {
					if checkout != current {
						return fmt.Errorf("checkout changed since archive began: %s", checkout.Path)
					}
					found = true
				}
			}
			if !found {
				plan.Checkouts = append(plan.Checkouts, checkout)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	retained := make([]string, len(plan.Checkouts))
	for i, checkout := range plan.Checkouts {
		retained[i], err = preflightArchiveCheckout(ctx, selection, checkout)
		if err != nil {
			return fmt.Errorf("cannot archive feature %s: %w", selection.Feature.Key, err)
		}
	}
	if len(plan.Checkouts) == 0 {
		return nil
	}
	if err := write(journal, plan); err != nil {
		return err
	}
	for i, checkout := range plan.Checkouts {
		repository, err := archiveRepository(selection.Type.Home.Path, checkout.Repository)
		if err != nil {
			return err
		}
		if _, err := os.Lstat(checkout.Path); err == nil {
			if _, err := git(ctx, "", "--git-dir="+repository, "worktree", "remove", "--", checkout.Path); err != nil {
				return fmt.Errorf("cleanup incomplete; archive metadata was not changed, retry archive to continue: %w", err)
			}
		}
		if checkout.Branch != "" && retained[i] != "" {
			branch := strings.TrimPrefix(checkout.Branch, "refs/heads/")
			// A temporary upstream lets Git's normal safe branch deletion check
			// the freshly fetched retaining ref, even for a --no-track branch.
			if _, err := git(ctx, "", "--git-dir="+repository, "-c", "branch."+branch+".remote=.", "-c", "branch."+branch+".merge="+retained[i], "branch", "-d", "--", branch); err != nil {
				return fmt.Errorf("cleanup incomplete; archive metadata was not changed, retry archive to continue: %w", err)
			}
		}
	}
	return nil
}
