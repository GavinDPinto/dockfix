package fixer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

// FuzzFix checks that linting and fixing never panic and that fixed output
// always parses. Run longer with: go test ./internal/fixer -fuzz FuzzFix
func FuzzFix(f *testing.F) {
	paths, _ := filepath.Glob(filepath.Join("..", "..", "testdata", "fixtures", "*", "Dockerfile"))
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	for _, s := range []string{
		"FROM a\nCMD\n",
		"FROM a\nRUN\n",
		"FROM a\nCOPY\nADD x\n",
		"FROM a AS\nFROM\n",
		"FROM golang\nRUN go build\nCMD\nENTRYPOINT []\n",
		"FROM a\nRUN a \\\n\n  b\nRUN c;\nRUN d &\n",
		"FROM a\nENV\nARG\nUSER\nWORKDIR\n",
		"FROM rust\nRUN cargo build\nCMD [\"./x\"]\nHEALTHCHECK CMD curl x\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		for _, unsafe := range []bool{false, true} {
			res, err := Fix("Dockerfile", content, Options{Unsafe: unsafe})
			if err != nil {
				return // unparsable input, or reported internal error
			}
			if _, err := dockerfile.Parse("fixed", res.Fixed); err != nil {
				t.Fatalf("fixed output does not parse: %v\ninput:\n%s\noutput:\n%s", err, content, res.Fixed)
			}
		}
	})
}
