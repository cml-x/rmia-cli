package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cml-x/rmia-cli/internal/catalog"
	"github.com/cml-x/rmia-cli/internal/filestore"
	"github.com/spf13/cobra"
)

// The catalog is the one the integration editor loads, served with it under /build: static
// files, read without signing in.

const maxCatalogFile = 64 << 20

var catalogHTTP = &http.Client{Timeout: 5 * time.Minute}

type catalogSource struct {
	runtime, version, indexURL string
	refresh                    bool
}

func (c *catalogSource) bind(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&c.runtime, "runtime", "main", "runtime of Camel, as the editor offers them: main, quarkus or springboot")
	fl.StringVar(&c.version, "version", "", "version of Camel for the runtime (default: the newest)")
	fl.StringVar(&c.indexURL, "catalog-url", "", "address of the index.json of the catalog (default: <platform>/build/camel-catalog/index.json)")
	fl.BoolVar(&c.refresh, "refresh", false, "download the files of the catalog again, even when they are kept in ~/.rmia/catalog")
}

func fetchCatalogFile(ctx context.Context, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := catalogHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("the catalog cannot be read at %s: %w", address, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the catalog cannot be read at %s: %s", address, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogFile {
		return nil, fmt.Errorf("%s is larger than %d MiB", address, maxCatalogFile>>20)
	}
	return data, nil
}

// loadedCatalog is one runtime and version of the catalog, its files kept under
// ~/.rmia/catalog/<runtime>/<version>, by their names, which carry their hash.
type loadedCatalog struct {
	index      catalog.Index
	definition catalog.Definition
	versionURL *url.URL
	version    catalog.VersionIndex
	dir        string
	refresh    bool
}

func (c *catalogSource) indexAddress(d Deps) (*url.URL, error) {
	address := c.indexURL
	if address == "" {
		ctx, err := d.Context.Load()
		if err != nil {
			return nil, err
		}
		if ctx.PlatformURL == "" {
			return nil, errors.New("no platform: run rmia config init, or give --catalog-url")
		}
		address = strings.TrimRight(ctx.PlatformURL, "/") + "/build/camel-catalog/index.json"
	}
	return url.Parse(address)
}

func (c *catalogSource) readIndex(ctx context.Context, d Deps) (catalog.Index, *url.URL, error) {
	var index catalog.Index
	address, err := c.indexAddress(d)
	if err != nil {
		return index, nil, err
	}
	data, err := fetchCatalogFile(ctx, address.String())
	if err != nil {
		return index, nil, err
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return index, nil, fmt.Errorf("%s is not the index of a catalog: %w", address, err)
	}
	return index, address, nil
}

func (c *catalogSource) load(ctx context.Context, d Deps) (*loadedCatalog, error) {
	runtime, err := catalog.RuntimeName(c.runtime)
	if err != nil {
		return nil, err
	}
	index, address, err := c.readIndex(ctx, d)
	if err != nil {
		return nil, err
	}
	def, err := index.Pick(runtime, c.version)
	if err != nil {
		return nil, err
	}
	versionURL, err := address.Parse(def.FileName)
	if err != nil {
		return nil, err
	}
	lc := &loadedCatalog{
		index: index, definition: def, versionURL: versionURL, refresh: c.refresh,
	}
	if d.Home != "" {
		lc.dir = filepath.Join(d.Home, "catalog", c.runtime, filepath.Base(def.Version))
	}
	data, err := lc.file(ctx, versionURL)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &lc.version); err != nil {
		return nil, fmt.Errorf("%s is not the index of a catalog version: %w", versionURL, err)
	}
	return lc, nil
}

// memoryCatalog keeps the last files read where there is no home to keep them in, as on the hosted
// server. A few of them: the largest holds 10 MB.
type memoryCatalog struct {
	mu        sync.Mutex
	files     map[string][]byte
	addresses []string
}

const maxFilesInMemory = 8

var catalogMemory = memoryCatalog{files: map[string][]byte{}}

func (m *memoryCatalog) get(address string) ([]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.files[address]
	return data, ok
}

func (m *memoryCatalog) put(address string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.files[address]; !ok {
		m.addresses = append(m.addresses, address)
	}
	m.files[address] = data
	if len(m.addresses) > maxFilesInMemory {
		delete(m.files, m.addresses[0])
		m.addresses = m.addresses[1:]
	}
}

func (lc *loadedCatalog) file(ctx context.Context, address *url.URL) ([]byte, error) {
	if lc.dir == "" {
		if data, ok := catalogMemory.get(address.String()); ok {
			return data, nil
		}
		data, err := fetchCatalogFile(ctx, address.String())
		if err == nil {
			catalogMemory.put(address.String(), data)
		}
		return data, err
	}
	kept := filepath.Join(lc.dir, filepath.Base(address.Path))
	if !lc.refresh {
		if data, err := os.ReadFile(kept); err == nil {
			return data, nil
		}
	}
	data, err := fetchCatalogFile(ctx, address.String())
	if err != nil {
		return nil, err
	}
	// A cache: another rmia may write the same file at the same time, with the same content.
	_ = filestore.Write(kept, data, 0o644)
	return data, nil
}

// entries reads one aggregate of the version, such as components, by name.
func (lc *loadedCatalog) entries(ctx context.Context, kind string) (map[string]json.RawMessage, error) {
	ref, ok := lc.version.Catalogs[kind]
	if !ok || ref.File == "" {
		return nil, fmt.Errorf("the catalog %s has no %s", lc.definition.Name, kind)
	}
	address, err := lc.versionURL.Parse(ref.File)
	if err != nil {
		return nil, err
	}
	data, err := lc.file(ctx, address)
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("the %s of the catalog cannot be read: %w", kind, err)
	}
	return entries, nil
}

// aggregates are the files of the catalog behind each kind of entry.
var aggregates = []struct{ kind, file string }{
	{catalog.Component, "components"},
	{catalog.Kamelet, "kamelets"},
	{catalog.Processor, "patterns"},
}

func kindsOf(kind string, all bool) ([]string, error) {
	if kind == "" || (all && kind == "all") {
		return []string{catalog.Component, catalog.Kamelet, catalog.Processor}, nil
	}
	for _, a := range aggregates {
		if a.kind == kind {
			return []string{kind}, nil
		}
	}
	if all {
		return nil, errors.New("--kind is component, kamelet, processor or all")
	}
	return nil, errors.New("--kind is component, kamelet or processor")
}

func fileOf(kind string) string {
	for _, a := range aggregates {
		if a.kind == kind {
			return a.file
		}
	}
	return ""
}

func tileOf(kind string, raw json.RawMessage) (catalog.Tile, error) {
	switch kind {
	case catalog.Component:
		var e catalog.ComponentEntry
		err := json.Unmarshal(raw, &e)
		return catalog.ComponentTile(e), err
	case catalog.Kamelet:
		var e catalog.KameletEntry
		err := json.Unmarshal(raw, &e)
		return catalog.KameletTile(e), err
	}
	var e catalog.PatternEntry
	err := json.Unmarshal(raw, &e)
	return catalog.ProcessorTile(e), err
}

func newProjectCatalogCommand(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalog",
		Short: "Read the catalog of the integration editor: components, kamelets and processors",
		Long: `The catalog is what the integration editor of the console offers when writing an integration:
the components of Camel, the kamelets and the processors (the patterns of a route), for one
runtime (Main, Quarkus or Spring Boot) and one version of Camel, the newest by default, as the
editor chooses it. These commands read the same files as the editor, served with it, and keep
them in ~/.rmia/catalog: a second call reads them from there.`,
		Example: `  rmia project catalog runtimes
  rmia project catalog list --kind kamelet --query kafka
  rmia project catalog show kafka --kind component`,
	}
	cmd.AddCommand(newCatalogRuntimesCommand(d), newCatalogListCommand(d), newCatalogShowCommand(d))
	return cmd
}

func newCatalogRuntimesCommand(d Deps) *cobra.Command {
	var src catalogSource
	var out outputFlag
	cmd := &cobra.Command{
		Use:   "runtimes",
		Short: "List the runtimes and versions of Camel the catalog has",
		Long: `Lists the runtimes of the catalog and their versions of Camel, newest first. The version marked
* is the one the other catalog commands read when --version is not given.

Needs:    rmia config init, or --catalog-url; no sign-in.
Writes:   nothing.
Prints:   one line per version; with -o json, the index of the catalog as it is.`,
		Example: `  rmia project catalog runtimes
  rmia project catalog runtimes -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			index, _, err := src.readIndex(cmd.Context(), d)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			return out.print(w, index, func() {
				tw := table(w)
				fmt.Fprintln(tw, "RUNTIME\tVERSION\tDEFAULT\tNAME")
				for _, r := range catalog.Runtimes {
					for i, def := range index.OfRuntime(r.Name) {
						mark := ""
						if i == 0 {
							mark = "*"
						}
						fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Key, def.Version, mark, def.Name)
					}
				}
				tw.Flush()
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&src.indexURL, "catalog-url", "", "address of the index.json of the catalog (default: <platform>/build/camel-catalog/index.json)")
	out.bind(cmd)
	return cmd
}

func newCatalogListCommand(d Deps) *cobra.Command {
	var src catalogSource
	var out outputFlag
	var kind, query string
	var tags, providers []string
	var page, size int
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the components, kamelets and processors of the catalog, searched as in the editor",
		Long: `Lists the entries of the catalog as the tiles of the editor: kind, name, title, tags, version
and support level. A component is tagged with its labels, and consumerOnly or producerOnly; a
kamelet with its type, source, sink or action; a processor with its labels.

--query searches as the editor does: the name starting with the words first, then the name, the
title and the description holding them. --tag keeps the entries carrying every tag given.

Needs:    rmia config init, or --catalog-url; no sign-in.
Writes:   the files of the catalog in ~/.rmia/catalog, when not kept yet.
Prints:   one line per entry, then the total when there are more pages; with -o json, the entries
          of the page with their description.
Next:     rmia project catalog show <name>.`,
		Example: `  rmia project catalog list --query kafka
  rmia project catalog list --kind kamelet --tag source
  rmia project catalog list --kind component --tag messaging --tag consumerOnly --runtime quarkus`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if page < 1 || size < 1 || size > 100 {
				return errors.New("--page starts at 1 and --page-size goes from 1 to 100")
			}
			kinds, err := kindsOf(kind, true)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			lc, err := src.load(ctx, d)
			if err != nil {
				return err
			}
			var tiles []catalog.Tile
			for _, k := range kinds {
				entries, err := lc.entries(ctx, fileOf(k))
				if err != nil {
					return err
				}
				for name, raw := range entries {
					tile, err := tileOf(k, raw)
					if err != nil {
						return fmt.Errorf("%s %s cannot be read: %w", k, name, err)
					}
					tile.Name = orElseText(tile.Name, name)
					tiles = append(tiles, tile)
				}
			}
			tiles = catalog.Filter(tiles, query, tags, providers)
			total := len(tiles)
			first := min((page-1)*size, total)
			tiles = tiles[first:min(first+size, total)]
			others := ""
			if total > size {
				others = fmt.Sprintf("%d entries in all, %d per page: --page gives the others\n", total, size)
			}
			if asJSON, _ := out.json(); asJSON {
				fmt.Fprint(cmd.ErrOrStderr(), others)
			}
			w := cmd.OutOrStdout()
			return out.print(w, tiles, func() {
				if total == 0 {
					fmt.Fprintf(w, "Nothing found in %s\n", lc.definition.Name)
					return
				}
				tw := table(w)
				fmt.Fprintln(tw, "KIND\tNAME\tTITLE\tTAGS\tVERSION\tSUPPORT")
				for _, t := range tiles {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.Kind, t.Name, orDash(t.Title), orDash(strings.Join(t.Tags, ",")), orDash(t.Version), orDash(t.Support))
				}
				tw.Flush()
				fmt.Fprint(w, others)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&kind, "kind", "all", "component, kamelet, processor or all")
	fl.StringVar(&query, "query", "", "words searched in the names, titles and descriptions")
	fl.StringArrayVar(&tags, "tag", nil, "keep the entries carrying this tag; repeat it for several, all must be there")
	fl.StringArrayVar(&providers, "provider", nil, "keep the entries of this provider, such as Community or Red Hat; repeat it for several")
	pageFlags(cmd, &page, &size, 50)
	src.bind(cmd)
	out.bind(cmd)
	return cmd
}

type propertyRow struct {
	name, title, kind, group, typ, required, def, example, description string
}

func newCatalogShowCommand(d Deps) *cobra.Command {
	var src catalogSource
	var out outputFlag
	var kind, query string
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Show the properties of a component, kamelet or processor of the catalog",
		Long: `Shows one entry of the catalog with what writing it in a route needs. For a component: its
title, URI syntax, Maven artifact and properties (path or parameter, group, type, whether
required, default, secret); for a kamelet: its type and its properties, with their default and
an example; for a processor: its properties. The name is searched among the components, then the
kamelets, then the processors, unless --kind says which. --query keeps the properties whose name,
title, group or description holds a text: kafka alone has more than a hundred.

Needs:    rmia config init, or --catalog-url; no sign-in.
Writes:   the files of the catalog in ~/.rmia/catalog, when not kept yet.
Prints:   the entry and one line per property; with -o json, the entry of the catalog as it is,
          all its properties included.`,
		Example: `  rmia project catalog show kafka
  rmia project catalog show kafka --query offset
  rmia project catalog show aws-s3-source --kind kamelet
  rmia project catalog show split --kind processor -o json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kinds, err := kindsOf(kind, false)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			lc, err := src.load(ctx, d)
			if err != nil {
				return err
			}
			name := args[0]
			for _, k := range kinds {
				entries, err := lc.entries(ctx, fileOf(k))
				if err != nil {
					return err
				}
				raw, ok := entries[name]
				if !ok {
					continue
				}
				w := cmd.OutOrStdout()
				return out.print(w, raw, func() { printEntry(w, k, name, query, raw) })
			}
			return fmt.Errorf("no %s named %s in %s: search it with rmia project catalog list --query %s", strings.Join(kinds, " or "), name, lc.definition.Name, name)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "component, kamelet or processor (default: the first found, in that order)")
	cmd.Flags().StringVar(&query, "query", "", "keep the properties that hold this text")
	src.bind(cmd)
	out.bind(cmd)
	return cmd
}

// matching keeps the properties whose name, title, group or description holds the text.
func matching(rows []propertyRow, text string) []propertyRow {
	text = strings.ToLower(text)
	return slices.DeleteFunc(rows, func(r propertyRow) bool {
		return !strings.Contains(strings.ToLower(strings.Join([]string{r.name, r.title, r.group, r.description}, "\n")), text)
	})
}

func printEntry(w io.Writer, kind, name, query string, raw json.RawMessage) {
	tile, _ := tileOf(kind, raw)
	fmt.Fprintf(w, "%s %s: %s\n", kind, name, orDash(tile.Title))
	var rows []propertyRow
	switch kind {
	case catalog.Component:
		var e catalog.ComponentEntry
		_ = json.Unmarshal(raw, &e)
		c := e.Component
		fmt.Fprintf(w, "syntax     %s\n", orDash(c.Syntax))
		fmt.Fprintf(w, "artifact   %s:%s:%s\n", c.GroupID, c.ArtifactID, c.Version)
		rows = catalogRows(e.Properties)
	case catalog.Kamelet:
		var e catalog.KameletEntry
		_ = json.Unmarshal(raw, &e)
		fmt.Fprintf(w, "type       %s\n", orDash(e.Type()))
		rows = kameletRows(e)
	default:
		var e catalog.PatternEntry
		_ = json.Unmarshal(raw, &e)
		rows = catalogRows(e.Properties)
	}
	fmt.Fprintf(w, "tags       %s\n", orDash(strings.Join(tile.Tags, ",")))
	fmt.Fprintf(w, "support    %s\n", orDash(tile.Support))
	if tile.Description != "" {
		fmt.Fprintf(w, "\n%s\n", tile.Description)
	}
	if rows = matching(rows, query); len(rows) == 0 {
		fmt.Fprintln(w, "\nNo property.")
		return
	}
	fmt.Fprintln(w)
	tw := table(w)
	if kind == catalog.Kamelet {
		fmt.Fprintln(tw, "NAME\tTITLE\tTYPE\tREQUIRED\tDEFAULT\tEXAMPLE\tDESCRIPTION")
		for _, r := range rows {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.name, orDash(r.title), orDash(r.typ), r.required, orDash(r.def), orDash(r.example), orDash(r.description))
		}
	} else {
		fmt.Fprintln(tw, "NAME\tTITLE\tKIND\tGROUP\tTYPE\tREQUIRED\tDEFAULT\tDESCRIPTION")
		for _, r := range rows {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.name, orDash(r.title), orDash(r.kind), orDash(r.group), orDash(r.typ), r.required, orDash(r.def), orDash(r.description))
		}
	}
	tw.Flush()
}

func requiredText(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func valueText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	data, _ := json.Marshal(v)
	return string(data)
}

func catalogRows(props map[string]catalog.Property) []propertyRow {
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := props[names[i]], props[names[j]]
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return names[i] < names[j]
	})
	rows := make([]propertyRow, len(names))
	for i, name := range names {
		p := props[name]
		typ := p.Type
		if len(p.Enum) > 0 {
			typ += ": " + strings.Join(p.Enum, "|")
		}
		if p.Secret {
			typ += ", secret"
		}
		if p.Deprecated {
			typ += ", deprecated"
		}
		rows[i] = propertyRow{
			name: name, title: p.DisplayName, kind: p.Kind, group: p.Group, typ: typ,
			required: requiredText(p.Required), def: valueText(p.DefaultValue), description: oneLine(p.Description),
		}
	}
	return rows
}

func kameletRows(e catalog.KameletEntry) []propertyRow {
	def := e.Spec.Definition
	required := map[string]bool{}
	for _, name := range def.Required {
		required[name] = true
	}
	names := make([]string, 0, len(def.Properties))
	for name := range def.Properties {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if required[names[i]] != required[names[j]] {
			return required[names[i]]
		}
		return names[i] < names[j]
	})
	raw := func(m json.RawMessage) string {
		var v any
		if len(m) == 0 || json.Unmarshal(m, &v) != nil {
			return ""
		}
		return valueText(v)
	}
	rows := make([]propertyRow, len(names))
	for i, name := range names {
		p := def.Properties[name]
		typ := p.Type
		if p.Format == "password" {
			typ += ", secret"
		}
		rows[i] = propertyRow{
			name: name, title: p.Title, typ: typ, required: requiredText(required[name]),
			def: raw(p.Default), example: raw(p.Example), description: oneLine(p.Description),
		}
	}
	return rows
}
