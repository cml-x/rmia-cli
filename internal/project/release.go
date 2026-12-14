package project

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ReleaseSuggestions are the next tags the editor offers when publishing a release.
type ReleaseSuggestions struct {
	Patch       string `json:"patch"`
	Minor       string `json:"minor"`
	Major       string `json:"major"`
	Recommended string `json:"recommended"`
}

type version struct {
	prefix              string
	major, minor, patch int
	prerelease          bool
}

var versionTag = regexp.MustCompile(`^(v?)(\d+)\.(\d+)(?:\.(\d+))?(-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

const firstRelease = "v1.0.0"

func parseVersion(tag string) (version, bool) {
	m := versionTag.FindStringSubmatch(strings.TrimSpace(tag))
	if m == nil {
		return version{}, false
	}
	v := version{prefix: m[1], prerelease: m[5] != ""}
	v.major, _ = strconv.Atoi(m[2])
	v.minor, _ = strconv.Atoi(m[3])
	if m[4] != "" {
		v.patch, _ = strconv.Atoi(m[4])
	}
	return v, true
}

func (a version) compare(b version) int {
	switch {
	case a.major != b.major:
		return a.major - b.major
	case a.minor != b.minor:
		return a.minor - b.minor
	case a.patch != b.patch:
		return a.patch - b.patch
	case a.prerelease == b.prerelease:
		return 0
	case a.prerelease:
		return -1
	}
	return 1
}

func formatVersion(prefix string, major, minor, patch int) string {
	return fmt.Sprintf("%s%d.%d.%d", prefix, major, minor, patch)
}

// SuggestRelease is the editor's suggestion from the tags of the releases: v1.0.0 first, then
// the next patch of the highest version, or its final version when it is a prerelease.
func SuggestRelease(tags []string) ReleaseSuggestions {
	var latest version
	found := false
	for _, tag := range tags {
		v, ok := parseVersion(tag)
		if ok && (!found || v.compare(latest) > 0) {
			latest, found = v, true
		}
	}
	if !found {
		return ReleaseSuggestions{firstRelease, firstRelease, firstRelease, firstRelease}
	}
	p := latest.prefix
	next := formatVersion(p, latest.major, latest.minor, latest.patch+1)
	if latest.prerelease {
		next = formatVersion(p, latest.major, latest.minor, latest.patch)
	}
	return ReleaseSuggestions{
		Patch:       next,
		Minor:       formatVersion(p, latest.major, latest.minor+1, 0),
		Major:       formatVersion(p, latest.major+1, 0, 0),
		Recommended: next,
	}
}
