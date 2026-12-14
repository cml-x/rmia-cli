package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func errorOf(t *testing.T, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &out, Home: t.TempDir()})
	root.SetArgs(args)
	err := Execute(context.Background(), root)
	if err == nil {
		t.Fatalf("rmia %s gave no error", strings.Join(args, " "))
	}
	return err.Error()
}

func mustSay(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("lacks %q:\n%s", want, text)
		}
	}
}

func TestAMissingArgumentIsNamedWithTheUsage(t *testing.T) {
	mustSay(t, errorOf(t, "integration", "status"),
		"rmia integration status needs <name>", "rmia integration list gives the names",
		"rmia integration status <name> [flags]", "rmia integration status <name> -o json", "rmia integration status --help")
	mustSay(t, errorOf(t, "integration", "status", "a", "b"), `takes at most 1 argument(s), and was also given "b"`)
}

func TestMissingRequiredOptionsAreNamedWithTheirHelp(t *testing.T) {
	mustSay(t, errorOf(t, "env", "create", "--alias", "x"),
		"rmia env create needs --target:", "--target string  target the environment is placed on")
}

func TestAnUnknownCommandListsThoseThatExist(t *testing.T) {
	mustSay(t, errorOf(t, "app", "status"), `rmia app has no command "status"`, "rmia app show <kind>/<name>")
}

func TestTheHelpOfACommandGroupShowsTheArgumentsOfEach(t *testing.T) {
	out, err := runWith(t, Deps{}, "integration", "--help")
	if err != nil {
		t.Fatal(err)
	}
	mustSay(t, out, "status <name>", "create [<name>]", "an integration")
}
