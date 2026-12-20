package toolbed

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestMerge(t *testing.T) {
	t.Parallel()
	yours := Layer{Name: LayerYours, Tools: map[string]ToolSpec{
		"rbw": {From: "cargo:rbw"},
		"gh":  {},
	}}
	product := Layer{Name: LayerProduct, Label: "Product", Tools: map[string]ToolSpec{
		"rbw":  {From: "github:doy/rbw", State: &StateSpec{Path: "~/.config/rbw"}},
		"sqlx": {VersionMatch: MatchExact},
	}}
	repo := Layer{Name: LayerRepo, Tools: map[string]ToolSpec{"shellcheck": {}, "gh": {}}}
	set := Merge(yours, product, repo)

	tests := []struct {
		name string
		want Declared
	}{
		{"the user layer wins on from", Declared{Name: "rbw", Layer: LayerYours, Layers: []LayerName{LayerYours, LayerProduct},
			Spec: ToolSpec{From: "cargo:rbw", State: &StateSpec{Path: "~/.config/rbw"}}}},
		{"the repository layer adds a name", Declared{Name: "shellcheck", Layer: LayerRepo, Layers: []LayerName{LayerRepo}}},
		{"a field of a low layer stays", Declared{Name: "sqlx", Layer: LayerProduct, Layers: []LayerName{LayerProduct},
			Spec: ToolSpec{VersionMatch: MatchExact}}},
		{"each layer is listed", Declared{Name: "gh", Layer: LayerYours, Layers: []LayerName{LayerYours, LayerRepo}}},
	}
	for _, tt := range tests {
		got, ok := set.Lookup(tt.want.Name)
		if !ok || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: Lookup = %+v, want %+v", tt.name, got, tt.want)
		}
	}
	var names []string
	for _, d := range set.Tools() {
		names = append(names, d.Name)
	}
	if !reflect.DeepEqual(names, []string{"gh", "rbw", "shellcheck", "sqlx"}) {
		t.Fatalf("Tools = %v", names)
	}
	if only := set.Only([]string{"gh"}).Tools(); len(only) != 1 || only[0].Name != "gh" {
		t.Fatalf("Only = %+v", only)
	}
	if set.Label(LayerProduct) != "Product" || set.Label(LayerRepo) != "repo" {
		t.Fatal("labels")
	}
}

func TestFillSpecSkills(t *testing.T) {
	t.Parallel()
	yoursSkills := &SkillSpec{From: SkillSource("own")}
	productSkills := &SkillSpec{From: "github:o/r/skills/x"}
	yours := Layer{Name: LayerYours, Path: "/home/u/.toolbed/toolbed.yaml", Tools: map[string]ToolSpec{
		"x": {Skills: yoursSkills},
	}}
	product := Layer{Name: LayerProduct, Path: "/home/u/.toolbed/layers/p.yaml", Tools: map[string]ToolSpec{
		"x": {Skills: productSkills},
		"y": {Skills: productSkills},
	}}
	set := Merge(yours, product)
	got, _ := set.Lookup("x")
	if !reflect.DeepEqual(got.Spec.Skills, yoursSkills) || got.Base != filepath.Clean("/home/u/.toolbed") {
		t.Fatalf("x = %+v, base %q", got.Spec.Skills, got.Base)
	}
	got, _ = set.Lookup("y")
	if !reflect.DeepEqual(got.Spec.Skills, productSkills) || got.Base != filepath.Clean("/home/u/.toolbed/layers") {
		t.Fatalf("y = %+v, base %q", got.Spec.Skills, got.Base)
	}
}

func TestLayerNames(t *testing.T) {
	t.Parallel()
	want := []LayerName{LayerYours, LayerInclude, LayerProduct, LayerRepo, LayerNeeds}
	if got := layerNames(); !slices.Equal(got, want) {
		t.Fatalf("layerNames = %q, want %q", got, want)
	}
}

func TestLayerTools(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	prod := filepath.Join(dir, "product.yaml")
	child := filepath.Join(dir, "child.yaml")
	if err := os.WriteFile(prod, []byte("version: 1\ninclude: [child.yaml]\nneeds: [gh]\ntools:\n  jq:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(child, []byte("version: 1\nneeds: [curl]\ntools:\n  sling:\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), Options{Home: t.TempDir(), Layers: []LayerFile{{Name: LayerProduct, Label: "Product", Path: prod}}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := b.LayerTools(prod), []string{"curl", "gh", "jq", "sling"}; !slices.Equal(got, want) {
		t.Fatalf("LayerTools(product) = %q, want %q", got, want)
	}
	if got, want := b.LayerTools(child), []string{"curl", "sling"}; !slices.Equal(got, want) {
		t.Fatalf("LayerTools(child) = %q, want %q", got, want)
	}
	if got := b.LayerTools(filepath.Join(dir, "unknown.yaml")); got != nil {
		t.Fatalf("LayerTools(unknown) = %q, want nil", got)
	}
	var parent string
	for _, l := range b.allLayers() {
		if l.Name == LayerInclude {
			parent = l.Parent
		}
	}
	if parent != prod {
		t.Fatalf("include parent = %q, want %q", parent, prod)
	}
}

func TestSetHonorsConfigLayers(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cfg := writeTemp(t, "toolbed.yaml", "version: 1\nlayers: [yours]\ntools:\n  gh:\n")
	needs := writeTemp(t, "needs.yaml", "needs: [jq]\n")
	b, err := Open(t.Context(), Options{Home: home, Config: cfg, Needs: []string{needs}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Set().Lookup("jq"); ok {
		t.Fatal("layers: [yours] kept the needs layer")
	}
	if _, ok := b.Set().Lookup("gh"); !ok {
		t.Fatal("layers: [yours] dropped the user layer")
	}
}

// TestSetSourceOfFiles pins that the from of a needs file gives the set
// its source, that the from of a repository file counts only after trust,
// and that the file of the user wins.
func TestSetSourceOfFiles(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	root := m.repo()
	m.write(filepath.Join(root, RepoFileName), "needs: [jq, yq]\ntools:\n  jq:\n    from: npm:node-jq\n  yq:\n    from: github:mikefarah/yq\n")
	needs := m.write(filepath.Join(m.root, "ws", "needs.yaml"), "needs: [gh]\ntools:\n  gh:\n    from: github:cli/cli\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n    from: github:jqlang/jq\n")
	opts := Options{WorkDir: root, Needs: []string{needs}}
	if d, ok := m.open(opts).Set().Lookup("yq"); !ok || d.Spec.From != "" {
		t.Fatalf("before the trust: yq = %+v, want no from", d)
	}
	for tool, want := range map[string]Source{"jq": "github:jqlang/jq", "gh": "github:cli/cli"} {
		if d, ok := m.open(opts).Set().Lookup(tool); !ok || d.Spec.From != want {
			t.Errorf("%s = %+v, want from %s", tool, d, want)
		}
	}
	if _, err := m.open(opts).TrustRepo(t.Context(), root, TrustOptions{}); err != nil {
		t.Fatal(err)
	}
	for tool, want := range map[string]Source{"jq": "github:jqlang/jq", "yq": "github:mikefarah/yq", "gh": "github:cli/cli"} {
		if d, ok := m.open(opts).Set().Lookup(tool); !ok || d.Spec.From != want {
			t.Errorf("%s after the trust = %+v, want from %s", tool, d, want)
		}
	}
}

func TestMergeLoginCheck(t *testing.T) {
	t.Parallel()
	yours := Layer{Name: LayerYours, Tools: map[string]ToolSpec{
		"x": {Login: []string{"x", "login"}},
	}}
	product := Layer{Name: LayerProduct, Tools: map[string]ToolSpec{
		"x": {Check: []string{"x", "status"}},
		"y": {Login: []string{"y", "auth", "login"}, Check: []string{"y", "auth", "status"}},
	}}
	set := Merge(yours, product)
	got, _ := set.Lookup("x")
	if !reflect.DeepEqual(got.Spec.Login, []string{"x", "login"}) || !reflect.DeepEqual(got.Spec.Check, []string{"x", "status"}) {
		t.Fatalf("x = %+v", got.Spec)
	}
	got, _ = set.Lookup("y")
	if !reflect.DeepEqual(got.Spec.Login, []string{"y", "auth", "login"}) || !reflect.DeepEqual(got.Spec.Check, []string{"y", "auth", "status"}) {
		t.Fatalf("y = %+v", got.Spec)
	}
	p := writeTemp(t, "toolbed.yaml", "version: 1\ntools:\n")
	c, err := LoadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Add("x", ToolSpec{Login: []string{"x", "login"}, Check: []string{"x", "status"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	want := "version: 1\ntools:\n  x:\n    login: [x, login]\n    check: [x, status]\n"
	if text := readFile(t, p); text != want {
		t.Fatalf("config =\n%s\nwant\n%s", text, want)
	}
}

func TestLayerFileSkillsDir(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	prod := filepath.Join(dir, "product.yaml")
	skills := filepath.Join(dir, "product-skills")
	if err := os.WriteFile(prod, []byte("version: 1\ntools: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := Open(t.Context(), Options{Home: t.TempDir(), Layers: []LayerFile{{
		Name: LayerProduct, Label: "Product", Path: prod, SkillsDir: skills,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range b.products {
		if l.Name != LayerProduct || l.Path != absPath(prod) {
			continue
		}
		found = true
		if l.SkillsDir != absPath(skills) || l.Label != "Product" {
			t.Fatalf("product layer = %+v, want SkillsDir %q", l, absPath(skills))
		}
	}
	if !found {
		t.Fatal("the product layer did not reach the bed")
	}
	for _, l := range b.allLayers() {
		if l.Name == LayerProduct && l.SkillsDir == absPath(skills) {
			return
		}
	}
	t.Fatal("SkillsDir is not in the merged layers")
}
