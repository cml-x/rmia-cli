package cli

import (
	"strings"
	"testing"
)

func TestTheBannerGreetsAPersonInATerminal(t *testing.T) {
	for _, args := range [][]string{{}, {"--version"}} {
		out, err := runWith(t, Deps{Version: "0.3.5", Terminal: true, Color: true, Context: &memContext{c: region("eu")}}, args...)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{bannerLetters[0], brandBlue, "cli", "v0.3.5 · eu.platform.rmia.io"} {
			if !strings.Contains(out, want) {
				t.Errorf("rmia %v lacks %q:\n%s", args, want, out)
			}
		}
	}
}

func TestTheBannerStaysOutOfPipesAndScripts(t *testing.T) {
	for _, args := range [][]string{{}, {"--version"}, {"version"}} {
		out, err := runWith(t, Deps{Version: "0.3.5"}, args...)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, bannerLetters[0]) || strings.Contains(out, "\x1b[") {
			t.Errorf("rmia %v draws the banner outside a terminal:\n%s", args, out)
		}
	}
	out, _ := runWith(t, Deps{Version: "0.3.5", Terminal: true, Color: true}, "version")
	if out != "0.3.5\n" {
		t.Errorf("rmia version = %q, scripts read it", out)
	}
}

func TestWithoutColorsTheBannerIsPlain(t *testing.T) {
	out, err := runWith(t, Deps{Version: "0.3.5", Terminal: true}, "--version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, bannerLetters[0]) || strings.Contains(out, "\x1b[") {
		t.Errorf("rmia --version without colors:\n%s", out)
	}
}
