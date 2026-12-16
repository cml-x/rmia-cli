package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cml-x/rmia-cli/internal/config"
)

type call struct {
	program string
	args    []string
}

type fakePrograms struct {
	path     map[string]string
	java     string
	runs     []call
	script   string
	installs string
	status   int
}

func (f *fakePrograms) LookPath(name string) (string, error) {
	if p, ok := f.path[name]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func (f *fakePrograms) Output(_ context.Context, program string, args ...string) ([]byte, error) {
	return []byte(f.java), nil
}

func (f *fakePrograms) Run(_ context.Context, program string, args []string, _ io.Reader, out, _ io.Writer) error {
	f.runs = append(f.runs, call{program, args})
	if program == "sh" || program == "powershell" {
		if f.installs != "" {
			f.path["camel"] = f.installs
		}
		return nil
	}
	io.WriteString(out, "ran "+strings.Join(args, " ")+"\n")
	if f.status != 0 {
		return ExitCode(f.status)
	}
	return nil
}

func (f *fakePrograms) Download(_ context.Context, url string) ([]byte, error) {
	f.script = url
	return []byte("#!/bin/sh\n"), nil
}

func runPrograms(t *testing.T, addons *memFile[config.Addons], p *fakePrograms, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRootCommand(Deps{Out: &out, Err: &out, Home: t.TempDir(), Context: &memContext{}, Programs: p, AddonFile: addons})
	root.SetArgs(args)
	err := Execute(context.Background(), root)
	return out.String(), err
}

func withJava(version string) *fakePrograms {
	return &fakePrograms{path: map[string]string{"java": "/usr/bin/java"}, java: `openjdk version "` + version + `" 2025-01-21`}
}

func TestAddonEnableInstallsCamelWithItsScript(t *testing.T) {
	t.Setenv("JAVA_HOME", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ctx := &memFile[config.Addons]{}
	p := withJava("21.0.2")
	p.installs = "/home/me/.local/bin/camel"
	out, err := runPrograms(t, ctx, p, "addon", "enable", "camel", "--version", "4.22.2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p.script, "https://camel.apache.org/install.") || len(p.runs) != 1 {
		t.Fatalf("script = %s, runs = %+v", p.script, p.runs)
	}
	if got := strings.Join(p.runs[0].args, " "); !strings.Contains(got, "4.22.2") {
		t.Fatalf("installer args = %s", got)
	}
	if a, ok := ctx.v.Of("camel"); !ok || a.Program != "/home/me/.local/bin/camel" {
		t.Fatalf("addons = %+v", ctx.v.Enabled)
	}
	if !strings.Contains(out, "rmia camel log") {
		t.Fatalf("out = %s", out)
	}
}

func TestAddonEnableInstallsTheVersionOfThePlatform(t *testing.T) {
	t.Setenv("JAVA_HOME", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	ctx := &memFile[config.Addons]{}
	p := withJava("25")
	p.path["camel"] = "/opt/camel/bin/camel"
	if _, err := runPrograms(t, ctx, p, "addon", "enable", "camel"); err != nil {
		t.Fatal(err)
	}
	if len(p.runs) != 1 || p.runs[0].args[len(p.runs[0].args)-1] != "4.22" {
		t.Fatalf("installer = %+v", p.runs)
	}
}

func TestAddonEnableRefusesAnOldJava(t *testing.T) {
	t.Setenv("JAVA_HOME", "")
	for _, version := range []string{"17.0.9", "1.8.0_392"} {
		p := withJava(version)
		_, err := runPrograms(t, &memFile[config.Addons]{}, p, "addon", "enable", "camel")
		if err == nil || !strings.Contains(err.Error(), "Java 21") || p.script != "" {
			t.Fatalf("java %s: err = %v", version, err)
		}
	}
	p := &fakePrograms{path: map[string]string{}}
	if _, err := runPrograms(t, &memFile[config.Addons]{}, p, "addon", "enable", "camel"); err == nil || !strings.Contains(err.Error(), "no") {
		t.Fatalf("without java: err = %v", err)
	}
}

func camelEnabled() *memFile[config.Addons] {
	return &memFile[config.Addons]{v: config.Addons{Enabled: []config.Addon{{Name: "camel", Program: "/opt/camel/bin/camel"}}}}
}

func TestAddonCommandsRunAsCommandsOfRmia(t *testing.T) {
	p := &fakePrograms{path: map[string]string{}}
	out, err := runPrograms(t, camelEnabled(), p, "run", "hello.yaml", "--dev")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.runs) != 1 || p.runs[0].program != "/opt/camel/bin/camel" || strings.Join(p.runs[0].args, " ") != "run hello.yaml --dev" {
		t.Fatalf("runs = %+v", p.runs)
	}
	if !strings.Contains(out, "ran run hello.yaml --dev") {
		t.Fatalf("out = %s", out)
	}

	p.runs = nil
	if _, err := runPrograms(t, camelEnabled(), p, "camel", "log", "hello"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(p.runs[0].args, " ") != "log hello" {
		t.Fatalf("rmia camel log: %+v", p.runs)
	}

	p.runs = nil
	out, err = runPrograms(t, camelEnabled(), p, "version")
	if err != nil || len(p.runs) != 0 || strings.Contains(out, "ran") {
		t.Fatalf("rmia version went to camel: %v %+v %s", err, p.runs, out)
	}
}

func TestAddonCommandsEndWithTheStatusOfTheTool(t *testing.T) {
	p := &fakePrograms{path: map[string]string{}, status: 3}
	_, err := runPrograms(t, camelEnabled(), p, "run", "broken.yaml")
	var code ExitCode
	if !errors.As(err, &code) || code != 3 {
		t.Fatalf("err = %v", err)
	}
}

func TestAddonCommandsAreAbsentWhenDisabled(t *testing.T) {
	ctx := camelEnabled()
	out, err := runPrograms(t, ctx, &fakePrograms{path: map[string]string{}}, "addon", "disable", "camel")
	if err != nil || len(ctx.v.Enabled) != 0 || !strings.Contains(out, "stays installed") {
		t.Fatalf("err = %v, addons = %+v, out = %s", err, ctx.v.Enabled, out)
	}
	p := &fakePrograms{path: map[string]string{}}
	for _, args := range [][]string{{"init", "hello.yaml"}, {"run", "hello.yaml"}, {"camel", "log"}} {
		_, err := runPrograms(t, ctx, p, args...)
		if err == nil || !strings.Contains(err.Error(), "rmia addon enable camel") || len(p.runs) != 0 {
			t.Fatalf("rmia %s without the addon: err = %v, runs = %+v", strings.Join(args, " "), err, p.runs)
		}
	}
	if _, err := runPrograms(t, ctx, p, "nothing"); err == nil || strings.Contains(err.Error(), "addon") {
		t.Fatalf("a command of no addon: err = %v", err)
	}
}

func TestAddonListShowsTheState(t *testing.T) {
	out, err := runPrograms(t, camelEnabled(), &fakePrograms{}, "addon", "list")
	if err != nil || !strings.Contains(out, "camel") || !strings.Contains(out, "enabled") || !strings.Contains(out, "/opt/camel/bin/camel") {
		t.Fatalf("err = %v, out = %s", err, out)
	}
}
