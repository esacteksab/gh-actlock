// SPDX-License-Identifier: MIT

package githubclient

import (
	"regexp"
	"slices"
	"strconv"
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
