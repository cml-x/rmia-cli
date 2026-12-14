package cli

import (
	"os"
	"strings"
	"testing"
)

const ordersReleases = "GET /assets/v1/bu-1/repositories/orders/releases?limit=100"

func TestProjectReleasePublishesAsTheEditor(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{
		"POST /assets/v1/bu-1/repositories/orders/releases": `{"success":true,"data":{"tag_name":"v1.2.0"}}`,
	}}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders", "--tag", "v1.2.0", "--notes", "Kafka", "--ref", "release/1.x")
	if err != nil {
		t.Fatal(err)
	}
	body := api.last("POST").body
	if body["tag_name"] != "v1.2.0" || body["name"] != "v1.2.0" || body["body"] != "Kafka" || body["target_commitish"] != "release/1.x" {
		t.Fatalf("body = %+v", body)
	}
	if !strings.Contains(out, "Release v1.2.0 of orders published") {
		t.Fatalf("out:\n%s", out)
	}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders", "--tag", "v1.2.1"); err != nil {
		t.Fatal(err)
	}
	if _, sent := api.last("POST").body["target_commitish"]; sent {
		t.Fatalf("body = %+v", api.last("POST").body)
	}
}

func TestProjectReleaseWithoutTagPrintsTheSuggestion(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{ordersReleases: `{"success":true,"data":[{"tag_name":"v1.2.0"},{"tag_name":"v1.3.0-rc.1"}]}`}}
	_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders")
	if err == nil || !strings.Contains(err.Error(), "v1.3.0 (--next patch)") || !strings.Contains(err.Error(), "v1.4.0") || api.last("POST").path != "" {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectReleaseNextComputesTheTag(t *testing.T) {
	inTempDir(t)
	os.WriteFile("CHANGES.md", []byte("## Notes"), 0o644)
	api := &fakeAPI{answers: map[string]string{ordersReleases: `{"success":true,"data":[{"tag_name":"v1.2.3"}]}`}}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders", "--next", "minor", "--notes-file", "CHANGES.md"); err != nil {
		t.Fatal(err)
	}
	if body := api.last("POST").body; body["tag_name"] != "v1.3.0" || body["body"] != "## Notes" {
		t.Fatalf("body = %+v", body)
	}
	if _, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders", "--next", "micro"); err == nil {
		t.Fatal("--next micro was taken")
	}
}

func TestProjectReleaseWordsTheRefusalsAsTheConsole(t *testing.T) {
	for status, want := range map[string]string{
		"!409 exists":     "a release with tag v1.0.0 already exists",
		"!404 not found":  "project orders not found",
		"!422 ":           "invalid release: check the tag name and the branch",
		"!403 forbidden ": "permission to create releases on orders",
	} {
		api := &fakeAPI{answers: map[string]string{"POST /assets/v1/bu-1/repositories/orders/releases": status}}
		_, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "release", "orders", "--tag", "v1.0.0")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", status, err)
		}
	}
}

func TestProjectReleasesListsThem(t *testing.T) {
	api := &fakeAPI{answers: map[string]string{ordersReleases: `{"success":true,"data":[
	  {"id":2,"tag_name":"v1.1.0-rc.1","name":"v1.1.0-rc.1","prerelease":true,"author":{"login":"ada"},"published_at":"2026-12-02T10:00:00Z"},
	  {"id":1,"tag_name":"v1.0.0","name":"v1.0.0","author":{"login":"ada"},"published_at":"2026-12-01T10:00:00Z"}]}`}}
	out, err := runWith(t, depsWith(inBusinessUnit(nil), api), "project", "releases", "orders")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TAG", "DRAFT/PRE", "pre-release", "ada", "2026-12-01T10:00:00Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("lacks %q:\n%s", want, out)
		}
	}
}
