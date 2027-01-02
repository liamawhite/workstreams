package workflow

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archiveFixture(t *testing.T) (*Store, Selection, string, string) {
	t.Helper()
	store, upstream := fixture(t)
	addType(t, store, upstream, "service")
	w := create(t, store, "service", "", "release")
	f := create(t, store, "service", w.Workstream.Key, "rollout")
	repository, checkout := addArchiveCheckout(t, f, upstream, "source.docs")
	return store, f, repository, checkout
}

func addArchiveCheckout(t *testing.T, feature Selection, upstream, key string) (string, string) {
	t.Helper()
	repository := filepath.Join(feature.Type.Home.Path, ".repos", key+".git")
	checkout := filepath.Join(feature.FeatureDir(), key)
	runGit(t, "", "clone", "--bare", "--", upstream, repository)
	runGit(t, "", "--git-dir="+repository, "worktree", "add", "--no-track", "-b", "ws/release/rollout", checkout, "main")
	return repository, checkout
}

func archiveFeature(t *testing.T, store *Store, f Selection) error {
	t.Helper()
	archived := true
	_, err := store.Update(context.Background(), f.Type.Key, f.Workstream.Key, f.Feature.Key, "", &archived)
	return err
}

func assertArchiveActive(t *testing.T, store *Store, f Selection) {
	t.Helper()
	stored, err := store.Select(f.Type.Key, f.Workstream.Key, f.Feature.Key)
	if err != nil || stored.Feature.Archived {
		t.Fatalf("feature unexpectedly archived: %v", err)
	}
}

func TestArchiveFeatureRemovesOnlyOwnedWorktreesAndBranches(t *testing.T) {
	store, f, repository, checkout := archiveFixture(t)
	notes := filepath.Join(f.FeatureDir(), "notes.md")
	if err := os.WriteFile(notes, []byte("Keep these decisions\n"), 0644); err != nil {
		t.Fatal(err)
	}
	other := create(t, store, f.Type.Key, f.Workstream.Key, "another-feature")
	otherCheckout := filepath.Join(other.FeatureDir(), "source")
	runGit(t, "", "--git-dir="+repository, "worktree", "add", "--no-track", "-b", "ws/release/other", otherCheckout, "main")
	if err := archiveFeature(t, store, f); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkout was retained: %v", err)
	}
	refs := runGit(t, "", "--git-dir="+repository, "for-each-ref", "--format=%(refname)")
	if strings.Contains(refs, "refs/heads/ws/release/rollout") || !strings.Contains(refs, "refs/heads/ws/release/other") {
		t.Fatalf("incorrect local branches after archive: %s", refs)
	}
	if _, err := os.Stat(otherCheckout); err != nil {
		t.Fatalf("unrelated checkout changed: %v", err)
	}
	if content, err := os.ReadFile(notes); err != nil || string(content) != "Keep these decisions\n" {
		t.Fatalf("feature notes changed: %v", err)
	}
	stored, err := store.Select(f.Type.Key, f.Workstream.Key, f.Feature.Key)
	if err != nil || !stored.Feature.Archived {
		t.Fatalf("feature was not archived: %v", err)
	}
	if err := archiveFeature(t, store, f); err != nil {
		t.Fatalf("repeated archive failed: %v", err)
	}
	restored := false
	if _, err := store.Update(context.Background(), f.Type.Key, f.Workstream.Key, f.Feature.Key, "", &restored); err != nil {
		t.Fatal(err)
	}
	assertArchiveActive(t, store, f)
	if _, err := os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("restore unexpectedly recreated the source checkout")
	}
}

func TestArchiveRemovesUnsavedAndLockedWorktrees(t *testing.T) {
	for _, kind := range []string{"tracked", "untracked", "ignored", "locked"} {
		t.Run(kind, func(t *testing.T) {
			store, f, repository, first := archiveFixture(t)
			upstream := runGit(t, "", "--git-dir="+repository, "remote", "get-url", "origin")
			secondRepository, second := addArchiveCheckout(t, f, upstream, "z-source")
			switch kind {
			case "tracked":
				if err := os.WriteFile(filepath.Join(second, ".gitignore"), []byte("changed\n"), 0644); err != nil {
					t.Fatal(err)
				}
			case "untracked":
				if err := os.WriteFile(filepath.Join(second, "unfinished.txt"), []byte("keep"), 0644); err != nil {
					t.Fatal(err)
				}
			case "ignored":
				if err := os.Mkdir(filepath.Join(second, "workstreams"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(second, "workstreams", "local.txt"), []byte("keep"), 0644); err != nil {
					t.Fatal(err)
				}
			case "locked":
				runGit(t, "", "--git-dir="+secondRepository, "worktree", "lock", second)
			}
			if err := archiveFeature(t, store, f); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{first, second} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("archive retained checkout %s: %v", path, err)
				}
			}
		})
	}
}

func TestArchiveRemovesUnpublishedAndStaleRemoteCommits(t *testing.T) {
	for _, pushed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unpublished", true: "deleted-remote-branch"}[pushed], func(t *testing.T) {
			store, f, repository, checkout := archiveFixture(t)
			runGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Feature work")
			if pushed {
				runGit(t, checkout, "push", "origin", "HEAD:refs/heads/review")
				runGit(t, "", "--git-dir="+repository, "fetch", "origin", "+refs/heads/*:refs/remotes/origin/*")
				upstream := runGit(t, "", "--git-dir="+repository, "remote", "get-url", "origin")
				runGit(t, upstream, "branch", "-D", "review")
			}
			if err := archiveFeature(t, store, f); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unpublished checkout was retained")
			}
		})
	}
}

func TestArchiveDoesNotRequireRemoteAccess(t *testing.T) {
	for _, remote := range []string{"missing", "unavailable"} {
		t.Run(remote, func(t *testing.T) {
			store, f, repository, checkout := archiveFixture(t)
			if remote == "missing" {
				runGit(t, "", "--git-dir="+repository, "remote", "remove", "origin")
			} else {
				runGit(t, "", "--git-dir="+repository, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "unavailable.git"))
			}
			if err := archiveFeature(t, store, f); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(checkout); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("archive retained the checkout")
			}
			refs := runGit(t, "", "--git-dir="+repository, "for-each-ref", "--format=%(refname)", "refs/heads/ws/release/rollout")
			if refs != "" {
				t.Fatal("archive retained the local branch")
			}
		})
	}
}

func TestArchiveRemovesPushedUnmergedBranch(t *testing.T) {
	store, f, _, checkout := archiveFixture(t)
	runGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Feature work")
	runGit(t, checkout, "push", "origin", "HEAD:refs/heads/review")
	if err := archiveFeature(t, store, f); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveResumesAfterWorktreeRemoval(t *testing.T) {
	store, f, repository, checkout := archiveFixture(t)
	plan, err := discoverArchivePlan(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(f.FeatureDir(), ".archive-cleanup.yaml"), plan); err != nil {
		t.Fatal(err)
	}
	// Reproduce interruption after Git removed the checkout, before branch removal.
	runGit(t, "", "--git-dir="+repository, "worktree", "remove", checkout)
	if err := archiveFeature(t, store, f); err != nil {
		t.Fatal(err)
	}
	if refs := runGit(t, "", "--git-dir="+repository, "for-each-ref", "--format=%(refname)", "refs/heads/ws/release/rollout"); refs != "" {
		t.Fatal("resume retained the local branch")
	}
	if _, err := os.Stat(filepath.Join(f.FeatureDir(), ".archive-cleanup.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed archive retained its journal: %v", err)
	}
}

func TestArchiveRefusesSymlinkedSharedStores(t *testing.T) {
	store, f, repository, checkout := archiveFixture(t)
	outside := filepath.Join(t.TempDir(), "source.git")
	if err := os.Rename(repository, outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, repository); err != nil {
		t.Fatal(err)
	}
	if err := archiveFeature(t, store, f); err == nil {
		t.Fatal("archive followed a symlinked shared store")
	}
	if _, err := os.Stat(checkout); err != nil {
		t.Fatal("symlink refusal removed checkout")
	}
	assertArchiveActive(t, store, f)
}

func TestArchiveResumeRefusesChangedBranch(t *testing.T) {
	store, f, repository, checkout := archiveFixture(t)
	plan, err := discoverArchivePlan(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if err := write(filepath.Join(f.FeatureDir(), ".archive-cleanup.yaml"), plan); err != nil {
		t.Fatal(err)
	}
	runGit(t, "", "--git-dir="+repository, "worktree", "remove", checkout)
	runGit(t, "", "--git-dir="+repository, "branch", "-m", "ws/release/rollout", "original")
	runGit(t, "", "--git-dir="+repository, "branch", "ws/release/rollout", "main")
	// Advance the replacement branch so a saved journal cannot delete it.
	runGit(t, "", "--git-dir="+repository, "worktree", "add", checkout, "ws/release/rollout")
	runGit(t, checkout, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "New work")
	if err := archiveFeature(t, store, f); err == nil || !strings.Contains(err.Error(), "changed since archive began") {
		t.Fatalf("expected stale-journal refusal, got %v", err)
	}
	assertArchiveActive(t, store, f)
	if _, err := os.Stat(checkout); err != nil {
		t.Fatal("stale journal removed new work")
	}
}

func TestArchiveRefusesBranchUsedByAnotherCheckout(t *testing.T) {
	store, f, repository, checkout := archiveFixture(t)
	other := filepath.Join(t.TempDir(), "collaborator")
	runGit(t, "", "--git-dir="+repository, "worktree", "add", "--force", other, "ws/release/rollout")
	if err := archiveFeature(t, store, f); err == nil || !strings.Contains(err.Error(), "also checked out") {
		t.Fatalf("expected shared-branch refusal, got %v", err)
	}
	assertArchiveActive(t, store, f)
	for _, path := range []string{checkout, other} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("shared-branch refusal removed a checkout")
		}
	}
}
