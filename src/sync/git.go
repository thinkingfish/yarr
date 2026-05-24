package sync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
)

// FetchManifest clones or updates a git repository under cacheDir/<slug> and
// returns the bytes of the file at jsonPath, plus the commit hash it was read
// from. The remote is forced to refspec so the requested ref is always
// resolvable.
func FetchManifest(cacheDir, slug, gitURL, gitRef, jsonPath string) ([]byte, string, error) {
	if gitRef == "" {
		gitRef = "HEAD"
	}
	repoDir := filepath.Join(cacheDir, slug)

	repo, err := gogit.PlainOpen(repoDir)
	if errors.Is(err, gogit.ErrRepositoryNotExists) {
		// MkdirAll the parent so PlainClone can own creation of repoDir
		// itself; passing it a pre-existing empty dir confuses go-git's bare
		// mirror layout setup.
		if err := os.MkdirAll(filepath.Dir(repoDir), 0o755); err != nil {
			return nil, "", err
		}
		_ = os.RemoveAll(repoDir)
		repo, err = gogit.PlainClone(repoDir, true, &gogit.CloneOptions{
			URL:        gitURL,
			Mirror:     true,
			NoCheckout: true,
		})
		if err != nil {
			return nil, "", fmt.Errorf("clone %s: %w", gitURL, err)
		}
	} else if err != nil {
		return nil, "", fmt.Errorf("open repo %s: %w", repoDir, err)
	} else {
		// Make sure the configured remote URL is still in sync with the config.
		_ = repo.DeleteRemote("origin")
		_, err = repo.CreateRemote(&config.RemoteConfig{
			Name:   "origin",
			URLs:   []string{gitURL},
			Fetch:  []config.RefSpec{"+refs/*:refs/*"},
			Mirror: true,
		})
		if err != nil {
			return nil, "", fmt.Errorf("configure remote: %w", err)
		}
		err = repo.Fetch(&gogit.FetchOptions{
			RemoteName: "origin",
			Force:      true,
		})
		if err != nil && !errors.Is(err, gogit.NoErrAlreadyUpToDate) {
			return nil, "", fmt.Errorf("fetch %s: %w", gitURL, err)
		}
	}

	hash, err := resolveRef(repo, gitRef)
	if err != nil {
		return nil, "", err
	}
	commit, err := repo.CommitObject(hash)
	if err != nil {
		return nil, "", fmt.Errorf("read commit %s: %w", hash, err)
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, "", fmt.Errorf("read tree: %w", err)
	}
	file, err := tree.File(jsonPath)
	if err != nil {
		return nil, "", fmt.Errorf("file %q not found at %s: %w", jsonPath, hash, err)
	}
	data, err := file.Contents()
	if err != nil {
		return nil, "", fmt.Errorf("read %q: %w", jsonPath, err)
	}
	return []byte(data), hash.String(), nil
}

// resolveRef accepts a branch name (e.g. "main"), a full ref ("refs/heads/main"),
// a tag, or a raw 40-character hash.
func resolveRef(repo *gogit.Repository, ref string) (plumbing.Hash, error) {
	if len(ref) == 40 && isHex(ref) {
		return plumbing.NewHash(ref), nil
	}
	candidates := []plumbing.ReferenceName{
		plumbing.ReferenceName(ref),
		plumbing.NewBranchReferenceName(ref),
		plumbing.NewTagReferenceName(ref),
		plumbing.NewRemoteReferenceName("origin", ref),
	}
	for _, name := range candidates {
		r, err := repo.Reference(name, true)
		if err == nil {
			return r.Hash(), nil
		}
	}
	if strings.EqualFold(ref, "head") {
		r, err := repo.Head()
		if err == nil {
			return r.Hash(), nil
		}
	}
	return plumbing.ZeroHash, fmt.Errorf("ref %q not found", ref)
}

func isHex(s string) bool {
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}
