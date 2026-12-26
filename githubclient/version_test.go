// SPDX-License-Identifier: MIT

package githubclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/google/go-github/v91/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/esacteksab/gh-actlock/githubclient"
	"github.com/esacteksab/gh-actlock/utils"
)

// handlerTransport answers requests from an http.Handler, without a network.
type handlerTransport struct{ http.Handler }

func (h handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func TestGetLatestActionRef(t *testing.T) {
	utils.CreateLogger(false)

	tests := []struct {
		name        string
		releases    []string // Release tags, newest first
		prereleases []string // Which of those are marked as pre-releases
		latest      string   // Tag of the release marked "latest"
		tags        []string // Tags, if they need to be looked at
		want        string
	}{
		{
			// Issues #74 and #270
			name:     "latest release is another release stream",
			releases: []string{"v3.39.7", "v4.39.7", "codeql-bundle-v2.27.7", "v4.39.6"},
			latest:   "codeql-bundle-v2.27.7",
			want:     "v4.39.7",
		},
		{
			name:     "latest release is an older major version",
			releases: []string{"v2.0.1", "v3.0.0", "v2.0.0"},
			latest:   "v2.0.1",
			want:     "v3.0.0",
		},
		{
			name:     "versions compare numerically",
			releases: []string{"v1.9.0", "v1.10.0", "v1.2.0"},
			want:     "v1.10.0",
		},
		{
			name:     "floating tags are never chosen over a full version",
			releases: []string{"v7", "v6", "v6.0.1", "v6.0"},
			latest:   "v7",
			want:     "v6.0.1",
		},
		{
			name:        "pre-releases are skipped",
			releases:    []string{"v3.0.0-rc.1", "v2.0.0", "v1.1.0"},
			prereleases: []string{"v2.0.0"},
			want:        "v1.1.0",
		},
		{
			name:     "versions without a v prefix",
			releases: []string{"0.6.0", "0.5.3"},
			want:     "0.6.0",
		},
		{
			name:     "only floating releases uses full version tag",
			releases: []string{"v6"},
			latest:   "v6",
			tags:     []string{"v6", "v6.0.1", "v6.0.0"},
			want:     "v6.0.1",
		},
		{
			name:     "no full version falls back to latest release",
			releases: []string{"nightly", "stable"},
			latest:   "stable",
			tags:     []string{"nightly", "stable"},
			want:     "stable",
		},
		{
			name: "no full version or releases falls back to first tag",
			tags: []string{"v1"},
			want: "v1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const base = "/repos/o/r"
			reply := func(w http.ResponseWriter, v any) {
				assert.NoError(t, json.NewEncoder(w).Encode(v))
			}
			mux := http.NewServeMux()
			mux.HandleFunc(base+"/releases", func(w http.ResponseWriter, _ *http.Request) {
				releases := []any{}
				for _, name := range tt.releases {
					releases = append(releases, map[string]any{
						"tag_name": name, "prerelease": slices.Contains(tt.prereleases, name),
					})
				}
				reply(w, releases)
			})
			mux.HandleFunc(base+"/tags", func(w http.ResponseWriter, _ *http.Request) {
				assert.NotEmpty(t, tt.tags, "tags should not have been requested")
				tags := []any{}
				for _, name := range tt.tags {
					tags = append(tags, map[string]any{
						"name": name, "commit": map[string]string{"sha": "sha-of-" + name},
					})
				}
				reply(w, tags)
			})
			if tt.latest != "" {
				mux.HandleFunc(
					base+"/releases/latest",
					func(w http.ResponseWriter, _ *http.Request) {
						reply(w, map[string]string{"tag_name": tt.latest})
					},
				)
			}
			mux.HandleFunc(
				base+"/git/ref/tags/{tag}",
				func(w http.ResponseWriter, r *http.Request) {
					reply(w, map[string]any{"object": map[string]string{
						"type": "commit", "sha": "sha-of-" + r.PathValue("tag"),
					}})
				},
			)

			client, err := github.NewClient(
				github.WithHTTPClient(&http.Client{Transport: handlerTransport{mux}}),
			)
			require.NoError(t, err)

			ref, sha, err := githubclient.GetLatestActionRef(context.Background(), client, "o", "r")
			require.NoError(t, err)
			assert.Equal(t, tt.want, ref)
			assert.Equal(t, "sha-of-"+tt.want, sha)
		})
	}
}
