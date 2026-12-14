package catalog

import (
	"reflect"
	"testing"
)

func TestCompareVersionsAsTheEditor(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"4.18.0", "4.14.5", 1},
		{"4.14.2.redhat-00019", "4.14.5", -1},
		{"4.14.2.redhat-00019", "4.14.2", 0},
		{"3.32.0", "3.32", 0},
		{"4.10.7", "4.9.2", 1},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%s, %s) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestPickTakesTheNewestOfTheRuntime(t *testing.T) {
	x := Index{Definitions: []Definition{
		{Version: "4.14.5", Runtime: "Main"}, {Version: "4.18.0", Runtime: "Main"}, {Version: "3.32.0", Runtime: "Quarkus"},
	}}
	d, err := x.Pick("Main", "")
	if err != nil || d.Version != "4.18.0" {
		t.Fatalf("%+v, %v", d, err)
	}
	if _, err := x.Pick("Main", "9.9.9"); err == nil {
		t.Fatal("an unknown version was picked")
	}
	if _, err := RuntimeName("camel-k"); err == nil {
		t.Fatal("an unknown runtime was taken")
	}
}

func TestFilterScoresAsTheEditor(t *testing.T) {
	tiles := []Tile{
		{Name: "http", Title: "HTTP", Description: "Send requests to external HTTP servers", Tags: []string{"http"}},
		{Name: "kafka", Title: "Kafka", Description: "Send and receive messages", Tags: []string{"messaging"}},
		{Name: "aws-kafka", Title: "AWS MSK", Tags: []string{"cloud", "messaging"}, Provider: "Red Hat"},
		{Name: "log", Title: "Log", Description: "Prints kafka records"},
	}
	names := func(ts []Tile) []string {
		var out []string
		for _, t := range ts {
			out = append(out, t.Name)
		}
		return out
	}
	if got := names(Filter(tiles, "kafka", nil, nil)); !reflect.DeepEqual(got, []string{"kafka", "aws-kafka", "log"}) {
		t.Fatalf("kafka: %v", got)
	}
	if got := names(Filter(tiles, "", []string{"messaging", "cloud"}, nil)); !reflect.DeepEqual(got, []string{"aws-kafka"}) {
		t.Fatalf("tags: %v", got)
	}
	if got := names(Filter(tiles, "", nil, []string{"Community"})); !reflect.DeepEqual(got, []string{"http", "kafka", "log"}) {
		t.Fatalf("providers: %v", got)
	}
}

func TestTilesCarryTheTagsOfTheEditor(t *testing.T) {
	c := ComponentTile(ComponentEntry{Component: ComponentModel{Name: "timer", Label: "core,scheduling", ConsumerOnly: true, SupportLevel: "Stable"}})
	if !reflect.DeepEqual(c.Tags, []string{"core", "scheduling", "consumerOnly"}) || c.Support != "Stable" {
		t.Fatalf("component: %+v", c)
	}
	if d := ComponentTile(ComponentEntry{Component: ComponentModel{Name: "old", SupportLevel: "Stable", Deprecated: true}}); d.Support != "Deprecated" {
		t.Fatalf("deprecated: %+v", d)
	}
	var k KameletEntry
	k.Metadata.Name = "kafka-source"
	k.Metadata.Labels = map[string]string{labelKameletType: "source"}
	k.Metadata.Annotations = map[string]string{annotationVersion: "4.18.0", annotationSupport: "Stable"}
	if tile := KameletTile(k); !reflect.DeepEqual(tile.Tags, []string{"source"}) || tile.Version != "4.18.0" {
		t.Fatalf("kamelet: %+v", tile)
	}
}
