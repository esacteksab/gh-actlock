// SPDX-License-Identifier: MIT

package githubclient

import (
	"context"
	"fmt"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-github/v91/github"
)

// fullVersionRegex matches full version tags: v1.2.3 and 1.2.3. It deliberately rejects
// floating tags (v1, v1.2), which maintainers move with each release, pre-releases
// (v1.2.3-rc.1) and other release streams in the same repository (codeql-bundle-v2.27.2).
var fullVersionRegex = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// highestVersion returns the highest full version among tags, or "" if there are none.
func highestVersion(tags []string) string {
	var highest string
	var highestParts []int
	for _, tag := range tags {
		match := fullVersionRegex.FindStringSubmatch(tag)
		if match == nil {
			continue
		}
		var parts []int
		for _, part := range match[1:] {
			n, _ := strconv.Atoi(part) // The regex only matches digits
			parts = append(parts, n)
		}
		if slices.Compare(parts, highestParts) > 0 {
			highest, highestParts = tag, parts
		}
	}
	return highest
}

// versionCommentRegex matches a comment that starts with a version: # v1, # v1.2.3 or # 1.2.3.
var versionCommentRegex = regexp.MustCompile(`^#\s*(v\d+(?:\.\d+){0,2}|\d+\.\d+(?:\.\d+)?)(?:\s|$)`)

// VersionFromComment returns the version at the start of a comment, or "" if there is none.
func VersionFromComment(comment string) string {
	match := versionCommentRegex.FindStringSubmatch(comment)
	if match == nil {
		return ""
	}
	return match[1]
}

// tagsForSHA iterates over the names of a repository's tags that point to a commit.
// GitHub can't look up tags by commit, so this reads the tag list until the caller stops.
func tagsForSHA(
	ctx context.Context,
	client *github.Client,
	owner, repo, sha string,
) iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		opts := &github.ListOptions{PerPage: 100} //nolint:mnd
		for tag, err := range client.Repositories.ListTagsIter(ctx, owner, repo, opts) {
			if err != nil {
				yield("", fmt.Errorf("error getting tags for %s/%s: %w", owner, repo, err))
				return
			}
			if strings.EqualFold(tag.GetCommit().GetSHA(), sha) && !yield(tag.GetName(), nil) {
				return
			}
		}
	}
}

// FindTagForSHA returns the name of a tag that points to a commit, or "" if there is none.
// It prefers a full version (v1.2.3) over any other tag for the same commit (v1).
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - owner: The owner (user or organization) of the GitHub repository.
// - repo: The name of the GitHub repository.
// - sha: The full commit SHA to look for.
//
// Returns: The tag name, and an error if the tags cannot be read.
func FindTagForSHA(
	ctx context.Context,
	client *github.Client,
	owner, repo, sha string,
) (string, error) {
	var found string
	for name, err := range tagsForSHA(ctx, client, owner, repo, sha) {
		if err != nil {
			return "", err
		}
		if fullVersionRegex.MatchString(name) {
			return name, nil
		}
		if found == "" {
			found = name
		}
	}
	return found, nil
}

// VersionMatchesSHA reports whether a version describes a commit. A full version (v1.2.3) must
// be a tag on the commit. A floating version (v1) only has to agree with the commit's full
// version, because the tag itself moves on. If the commit has none, it gets the benefit of the
// doubt.
//
// - ctx: The context for API calls, allows for cancellation/timeouts.
// - client: The initialized GitHub client for making API requests.
// - owner: The owner (user or organization) of the GitHub repository.
// - repo: The name of the GitHub repository.
// - sha: The full commit SHA.
// - version: The version that is supposed to describe the commit.
//
// Returns: Whether they match, the commit's actual tag if they don't ("" if it has none), and
// an error if the tags cannot be read.
func VersionMatchesSHA(
	ctx context.Context,
	client *github.Client,
	owner, repo, sha, version string,
) (matches bool, actual string, err error) {
	want := strings.TrimPrefix(version, "v")
	for name, err := range tagsForSHA(ctx, client, owner, repo, sha) {
		if err != nil {
			return false, "", err
		}
		got := strings.TrimPrefix(name, "v")
		isFull := fullVersionRegex.MatchString(name)
		if got == want || isFull && strings.HasPrefix(got, want+".") {
			return true, "", nil
		}
		if actual == "" || isFull {
			actual = name
		}
	}
	if !fullVersionRegex.MatchString(version) && !fullVersionRegex.MatchString(actual) {
		return true, "", nil
	}
	return false, actual, nil
}
