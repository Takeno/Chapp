// Package emoji validates single emoji sequences and folds presentation variants.
// Data derived from Unicode 18.0 emoji-test.txt by scripts/reaction_emoji.py.
// See LICENSE.txt for the Unicode copyright and permission notice.
package emoji

import (
	_ "embed"
	"strings"
	"sync"
)

//go:embed sequences.txt
var sequences string

var names = sync.OnceValue(func() map[string]string {
	m := make(map[string]string, 5500)
	for line := range strings.Lines(sequences) {
		forms := strings.Fields(line)
		for _, form := range forms {
			m[form] = forms[0]
		}
	}
	return m
})

// Canonical returns the fully qualified spelling or "" for invalid input.
func Canonical(value string) string {
	if value == "" || len(value) > 128 {
		return ""
	}
	return names()[value]
}
