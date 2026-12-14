package project

import "testing"

func TestSuggestReleaseAsTheEditor(t *testing.T) {
	cases := []struct {
		tags []string
		want string
	}{
		{nil, "v1.0.0"},
		{[]string{"latest", "nightly"}, "v1.0.0"},
		{[]string{"v1.2.3", "v1.10.0", "v1.9.9"}, "v1.10.1"},
		{[]string{"1.2.3"}, "1.2.4"},
		{[]string{"v2.4"}, "v2.4.1"},
		{[]string{"v1.2.0", "v1.3.0-rc.1"}, "v1.3.0"},
		{[]string{"v1.3.0-rc.1", "v1.3.0"}, "v1.3.1"},
		{[]string{"v1.0.0", "before-migration", "v1.0.1"}, "v1.0.2"},
		{[]string{"v1.0.0+build.7"}, "v1.0.1"},
	}
	for _, c := range cases {
		if got := SuggestRelease(c.tags).Recommended; got != c.want {
			t.Errorf("SuggestRelease(%v) = %s, want %s", c.tags, got, c.want)
		}
	}
	want := ReleaseSuggestions{Patch: "v1.2.4", Minor: "v1.3.0", Major: "v2.0.0", Recommended: "v1.2.4"}
	if got := SuggestRelease([]string{"v1.2.3"}); got != want {
		t.Fatalf("got %+v", got)
	}
}
