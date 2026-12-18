package mcpauth

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

type oauthIndex struct {
	Tool     string `json:"tool,omitempty"`
	Resource string `json:"resource,omitempty"`
}

type index struct {
	OAuth map[string]oauthIndex `json:"oauth,omitempty"`
	Env   map[string][]string   `json:"env,omitempty"`
	App   []string              `json:"app,omitempty"`
}

func readIndex(dir string) (index, error) {
	path := filepath.Join(dir, "index.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return index{}, nil
	}
	if err != nil {
		return index{}, fmt.Errorf("read %s: %w", path, err)
	}
	var idx index
	if err := json.Unmarshal(data, &idx); err != nil {
		return index{}, fmt.Errorf("read %s: %w", path, err)
	}
	return idx, nil
}

func writeIndex(dir string, idx index) error {
	b, err := json.Marshal(idx)
	if err != nil {
		return fmt.Errorf("encode index: %w", err)
	}
	return writeFileAtomic(filepath.Join(dir, "index.json"), b)
}

func addString(list []string, s string) []string {
	if !slices.Contains(list, s) {
		list = append(list, s)
	}
	slices.Sort(list)
	return list
}

func removeString(list []string, s string) []string {
	return slices.DeleteFunc(list, func(v string) bool { return v == s })
}
