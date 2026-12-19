package toolbed

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSkillContract(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		file string
		dst  any
	}{
		{"skill row", "skill-row.v1.json", &SkillRow{}},
		{"which skill", "which-skill.v1.json", &WhichSkill{}},
		{"skill scan", "skill-scan.v1.json", &SkillScan{}},
		{"skill import", "skill-import.v1.json", &SkillImportReport{}},
		{"instructions", "instructions.v1.json", &InstructionsStatus{}},
		{"instruction scan", "instruction-scan.v1.json", &InstructionScan{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(filepath.Join("contract", tt.file))
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(data))
			dec.DisallowUnknownFields()
			if err := dec.Decode(tt.dst); err != nil {
				t.Fatalf("decode %s: %v", tt.file, err)
			}
			out, err := json.Marshal(tt.dst)
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal(data, &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(want, got) {
				t.Fatalf("round trip differs:\n%s\nwant\n%s", out, data)
			}
		})
	}
}
