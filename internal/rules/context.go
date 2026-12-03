package rules

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func init() {
	register(&Rule{
		ID:       "DF040",
		Name:     "missing-healthcheck",
		Category: BestPractice,
		Severity: Info,
		Title:    "No HEALTHCHECK instruction",
		Explanation: "Without a HEALTHCHECK, Docker (and Compose/Swarm) only know whether the process is running, " +
			"not whether it is actually serving. A health check lets them restart or stop routing to a hung " +
			"container. (Kubernetes ignores HEALTHCHECK and uses probes instead; disable this rule if you only " +
			"deploy there.)",
		Fix:   "Add e.g. HEALTHCHECK --interval=30s --timeout=3s CMD curl -fsS http://localhost:8080/health || exit 1",
		Check: checkHealthcheck,
	})
	register(&Rule{
		ID:       "DF041",
		Name:     "missing-dockerignore",
		Category: BuildSpeed,
		Severity: Warning,
		Title:    "No .dockerignore file",
		Explanation: "Without a .dockerignore the whole directory (including .git, node_modules, build output and " +
			"local secrets like .env) is sent to the builder. That slows every build, busts the cache for " +
			"COPY . on unrelated changes, and can leak files into the image.",
		Fix:   "Create a .dockerignore next to the Dockerfile listing at least .git, node_modules, build output and .env files.",
		Check: checkDockerignore,
	})
	register(&Rule{
		ID:       "DF042",
		Name:     "dockerignore-incomplete",
		Category: BuildSpeed,
		Severity: Warning,
		Title:    ".dockerignore does not exclude .git or node_modules",
		Explanation: ".git (full repository history) and node_modules (platform-specific, often hundreds of MB) " +
			"should never be part of the build context: they slow down context upload, invalidate COPY caching " +
			"on every commit, and host node_modules can contain binaries built for the wrong OS.",
		Fix:   "Add the missing entries to .dockerignore.",
		Check: checkDockerignoreEntries,
	})
}

func checkHealthcheck(ctx *Context) []Finding {
	final := ctx.File.FinalStage()
	for _, st := range final.Chain() {
		for _, ins := range st.Instructions {
			if ins.Cmd == "healthcheck" {
				return nil
			}
		}
	}
	// Nothing to check if the image does not run a long-lived process.
	hasCmd := false
	for _, st := range final.Chain() {
		for _, ins := range st.Instructions {
			if ins.Cmd == "cmd" || ins.Cmd == "entrypoint" || ins.Cmd == "expose" {
				hasCmd = true
			}
		}
	}
	if !hasCmd {
		return nil
	}
	return []Finding{{
		Line: final.From.StartLine, EndLine: final.From.EndLine,
		Message: "Final stage has no HEALTHCHECK",
	}}
}

// dockerignorePath returns the ignore file BuildKit would use: either
// <Dockerfile>.dockerignore next to the Dockerfile or <context>/.dockerignore.
func (c *Context) dockerignorePath() (string, bool) {
	if c.File.Path != "" {
		p := c.File.Path + ".dockerignore"
		if fileExists(p) {
			return p, true
		}
	}
	p := filepath.Join(c.Dir, ".dockerignore")
	return p, fileExists(p)
}

func (c *Context) copiesFromContext() bool {
	for _, ins := range c.File.Instructions {
		if ins.CopiesFromContext() {
			return true
		}
	}
	return false
}

func checkDockerignore(ctx *Context) []Finding {
	if ctx.Dir == "" || !ctx.copiesFromContext() {
		return nil
	}
	if _, ok := ctx.dockerignorePath(); ok {
		return nil
	}
	entries := []string{".git", ".env", "*.log"}
	if ctx.isNode() {
		entries = append(entries, "node_modules", "npm-debug.log")
	}
	return []Finding{{
		Message: fmt.Sprintf("No .dockerignore in the build context (%s)", filepath.ToSlash(ctx.Dir)),
		Fix:     "Create .dockerignore containing at least: " + strings.Join(entries, ", "),
	}}
}

func (c *Context) isNode() bool {
	if c.exists("package.json") {
		return true
	}
	for _, st := range c.File.Stages {
		if b, ok := st.RootBase(); ok && b.Repo() == "node" {
			return true
		}
	}
	found := false
	eachRun(c.File, func(ins *dockerfile.Instruction) {
		for _, s := range ins.Segments() {
			switch s.Name() {
			case "npm", "yarn", "pnpm", "npx":
				found = true
			}
		}
	})
	return found
}

func checkDockerignoreEntries(ctx *Context) []Finding {
	if ctx.Dir == "" || !ctx.copiesFromContext() {
		return nil
	}
	p, ok := ctx.dockerignorePath()
	if !ok {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	patterns, err := ignorefile.ReadAll(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	pm, err := patternmatcher.New(patterns)
	if err != nil {
		return nil
	}
	want := []string{".git"}
	if ctx.isNode() {
		want = append(want, "node_modules")
	}
	var missing []string
	for _, w := range want {
		if m, err := pm.MatchesOrParentMatches(w); err == nil && !m {
			missing = append(missing, w)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return []Finding{{
		Message: fmt.Sprintf("%s does not exclude %s", filepath.Base(p), strings.Join(missing, " or ")),
		Fix:     fmt.Sprintf("Add %s to %s.", strings.Join(missing, " and "), filepath.Base(p)),
	}}
}
