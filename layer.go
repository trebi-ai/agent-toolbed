package toolbed

import (
	"path/filepath"
	"slices"
	"sort"
)

// LayerName names a layer. The library names no product: a product gives
// the label of its layer in LayerFile.Label.
type LayerName string

// LayerFile is a layer that a product owns. The CLI never writes it.
type LayerFile struct {
	Name  LayerName
	Label string
	Path  string
}

// Layer is the tools of one layer.
type Layer struct {
	Name  LayerName
	Label string
	Path  string
	Tools map[string]ToolSpec
}

// Declared is one tool of the merged layers. Layer is the layer that wins.
// Layers are all the layers that name the tool.
type Declared struct {
	Name   string      `json:"name"`
	Spec   ToolSpec    `json:"spec"`
	Layer  LayerName   `json:"layer"`
	Layers []LayerName `json:"layers"`
	// Base is the folder of the layer file that set Skills, for a ./
	// source.
	Base string `json:"base,omitempty"`
}

// Set is the merged layers.
type Set struct {
	layers []Layer
}

const (
	LayerYours   LayerName = "yours"
	LayerProduct LayerName = "product"
	LayerRepo    LayerName = "repo"
	LayerNeeds   LayerName = "needs"
)

// Merge takes the layers in the order of priority. The set is the union of
// the names. For each field, the first layer that sets it wins.
func Merge(layers ...Layer) Set { return Set{layers: layers} }

// Tools gives each declared tool, sorted by name.
func (s Set) Tools() []Declared {
	seen := map[string]bool{}
	var names []string
	for _, l := range s.layers {
		for n := range l.Tools {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	sort.Strings(names)
	out := make([]Declared, 0, len(names))
	for _, n := range names {
		d, _ := s.Lookup(n)
		out = append(out, d)
	}
	return out
}

// Lookup gives the merged entry of one tool.
func (s Set) Lookup(name string) (Declared, bool) {
	d := Declared{Name: name}
	for _, l := range s.layers {
		spec, ok := l.Tools[name]
		if !ok {
			continue
		}
		if d.Layer == "" {
			d.Layer = l.Name
		}
		if !slices.Contains(d.Layers, l.Name) {
			d.Layers = append(d.Layers, l.Name)
		}
		if d.Spec.Skills == nil && spec.Skills != nil && l.Path != "" {
			d.Base = filepath.Dir(l.Path)
		}
		d.Spec = fillSpec(d.Spec, spec)
	}
	return d, d.Layer != ""
}

// Only limits the set to names.
func (s Set) Only(names []string) Set {
	out := Set{}
	for _, l := range s.layers {
		k := l
		k.Tools = map[string]ToolSpec{}
		for n, spec := range l.Tools {
			if slices.Contains(names, n) {
				k.Tools[n] = spec
			}
		}
		out.layers = append(out.layers, k)
	}
	return out
}

// Layers gives the layers of the set in the order of priority.
func (s Set) Layers() []Layer { return s.layers }

// Label gives the label of a layer: the product label, else the name.
func (s Set) Label(name LayerName) string {
	for _, l := range s.layers {
		if l.Name == name && l.Label != "" {
			return l.Label
		}
	}
	return string(name)
}

// fillSpec sets each field of have that is empty from low.
func fillSpec(have, low ToolSpec) ToolSpec {
	if have.From == "" {
		have.From = low.From
	}
	if have.State == nil {
		have.State = low.State
	}
	if len(have.Bins) == 0 {
		have.Bins = low.Bins
	}
	if have.VersionMatch == "" {
		have.VersionMatch = low.VersionMatch
	}
	if have.Skills == nil {
		have.Skills = low.Skills
	}
	return have
}

func layerNames() []LayerName { return []LayerName{LayerYours, LayerProduct, LayerRepo, LayerNeeds} }
