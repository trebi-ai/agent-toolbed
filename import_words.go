package toolbed

import (
	_ "embed"
	"strings"
)

// importNoise lists the command names that match a package by chance, for
// example import (ImageMagick) in a pasted script. One word per line.
//
//go:embed import_noise.txt
var importNoise string

// importBase lists the packages that most machines have. Import asks once
// for them. A "*" matches any text. One name per line.
//
//go:embed import_base.txt
var importBase string

// wordList gives the words of an embedded list.
func wordList(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}
