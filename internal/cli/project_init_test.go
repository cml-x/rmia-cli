package cli

import (
	"os"
	"strings"
	"testing"
)

func TestProjectInitCreatesFromBlankInTheCurrentFolder(t *testing.T) {
	inTempDir(t)
	os.Mkdir("Orders", 0o755)
	os.Chdir("Orders")
	api := &fakeAPI{
		answers: map[string]string{
			"GET /assets/v1/bu-1/secrets":       `{"data":{"provider":"DEFAULT"}}`,
			"POST /assets/v1/repositories/bu-1": `{"data":{"name":"orders"}}`,
		},
		archive: zipOf(t, map[string]string{"orders-main/routes.yaml": "- from: timer"}),
	}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "init", "--description", "Orders")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	body := api.last("POST").body
	if body["name"] != "orders" || body["private"] != true || body["auto_init"] != true || body["description"] != "Orders" {
		t.Fatalf("body = %+v", body)
	}
	for _, c := range api.calls {
		if strings.HasSuffix(c.path, "/generate") {
			t.Fatal("init generated from a template")
		}
	}
	if data, err := os.ReadFile("routes.yaml"); err != nil || string(data) != "- from: timer" {
		t.Fatalf("%q %v\n%s", data, err, out)
	}
}

func TestProjectInitRefusesAFolderWithFiles(t *testing.T) {
	inTempDir(t)
	os.WriteFile("notes.txt", []byte("x"), 0o644)
	api := &fakeAPI{}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "init", "orders")
	if err == nil || !strings.Contains(err.Error(), "holds files") || len(api.calls) != 0 {
		t.Fatalf("err = %v, calls = %+v", err, api.calls)
	}
}

func TestProjectInitNeedsANameWhenTheFolderGivesNone(t *testing.T) {
	inTempDir(t)
	os.Mkdir("_drafts", 0o755)
	os.Chdir("_drafts")
	_, err := runWith(t, depsWith(inBusinessUnit(nil), &fakeAPI{}), "project", "init")
	if err == nil || !strings.Contains(err.Error(), "rmia project init <name>") {
		t.Fatalf("err = %v", err)
	}
}
