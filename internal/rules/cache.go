package rules

import (
	"fmt"
	"path"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/sh"
)

func init() {
	register(&Rule{
		ID:       "DF020",
		Name:     "copy-before-deps",
		Category: BuildSpeed,
		Severity: Warning,
		Title:    "Whole build context copied before installing dependencies",
		Explanation: "Docker reuses a cached layer only if nothing it depends on changed. With `COPY . .` before " +
			"`npm ci` / `pip install` / `go mod download` / `mvn package`, editing any source file invalidates the " +
			"copy and forces every dependency to be downloaded again. Copying just the manifest and lock files " +
			"first lets the dependency layer stay cached until the dependencies actually change.",
		Fix:      "COPY the dependency manifests first, install dependencies, then COPY the rest of the source.",
		Autofix:  SafeFix,
		FixOrder: 20,
		Check:    checkCopyBeforeDeps,
	})
}

// depInstall describes a dependency-install step found after COPY . .
type depInstall struct {
	eco       string   // human-readable ecosystem, e.g. "npm"
	trigger   string   // the command that was found, for messages
	manifests []string // files (or dirs ending in "/") to copy first
	command   string   // install command to run before the full COPY
	// moved: command is taken out of the existing RUN (it is that RUN's
	// first command). Otherwise it is a new, extra warm-up command.
	moved   bool
	autofix bool
	hint    string // fix advice when there is no autofix
}

func checkCopyBeforeDeps(ctx *Context) []Finding {
	var out []Finding
	for _, st := range ctx.File.Stages {
		broadIdx := -1
		for i, ins := range st.Instructions {
			if ins.CopiesWholeContext() {
				broadIdx = i
				break
			}
		}
		if broadIdx < 0 {
			continue
		}
		var dep *depInstall
		runIdx, segIdx := -1, -1
	search:
		for j := broadIdx + 1; j < len(st.Instructions); j++ {
			ins := st.Instructions[j]
			if ins.Cmd != "run" {
				continue
			}
			for k, s := range ins.Segments() {
				if d := detectDepInstall(ctx, s); d != nil {
					dep, runIdx, segIdx = d, j, k
					break search
				}
			}
		}
		if dep == nil || manifestCopiedBefore(st.Instructions[:broadIdx], dep.manifests) {
			continue
		}
		broad := st.Instructions[broadIdx]
		run := st.Instructions[runIdx]
		fd := Finding{
			Line: broad.StartLine, EndLine: broad.EndLine,
			Message: fmt.Sprintf("Whole build context copied before `%s` (line %d); any source change re-installs all %s dependencies",
				dep.trigger, run.StartLine, dep.eco),
		}
		if !dep.autofix {
			fd.Fix = dep.hint
			out = append(out, fd)
			continue
		}
		fd.Edits = copyBeforeDepsEdits(ctx, st, broadIdx, runIdx, segIdx, dep)
		command := dep.command
		if command == "" {
			command = dep.trigger
		}
		fd.Fix = fmt.Sprintf("COPY %s first and run `%s` before copying the rest of the source.",
			strings.Join(dep.manifests, " "), strings.Join(strings.Fields(command), " "))
		out = append(out, fd)
	}
	return out
}

func manifestCopiedBefore(prev []*dockerfile.Instruction, manifests []string) bool {
	for _, ins := range prev {
		if !ins.CopiesFromContext() {
			continue
		}
		for _, src := range ins.Sources() {
			sb := path.Base(src)
			for _, m := range manifests {
				mb := path.Base(strings.TrimSuffix(m, "/"))
				if ok, _ := path.Match(sb, mb); ok || sb == mb {
					return true
				}
				if ok, _ := path.Match(mb, sb); ok {
					return true
				}
			}
		}
	}
	return false
}

// copyBeforeDepsEdits builds the edits for DF020, or nil when the
// Dockerfile does not fit the safe pattern.
func copyBeforeDepsEdits(ctx *Context, st *dockerfile.Stage, broadIdx, runIdx, segIdx int, dep *depInstall) []Edit {
	if !ctx.editable() {
		return nil
	}
	broad := st.Instructions[broadIdx]
	run := st.Instructions[runIdx]
	wd := st.Workdir(broadIdx)
	if broad.JSON || dockerfile.ResolvePath(wd, broad.Dest()) != wd || st.Workdir(runIdx) != wd {
		return nil // install would not run where the manifests land
	}
	var flags []string
	for _, fl := range broad.Flags {
		name, _, _ := strings.Cut(strings.TrimPrefix(fl, "--"), "=")
		switch name {
		case "chown", "chmod", "link":
			flags = append(flags, fl)
		default:
			return nil
		}
	}

	var restLines []string // replacement for the original RUN when moving
	if dep.moved {
		if !shellRunEditable(ctx, run) || len(run.Flags) > 0 || segIdx != 0 {
			return nil
		}
		// Moving the install above anything but metadata could change its environment.
		for _, ins := range st.Instructions[broadIdx+1 : runIdx] {
			if ins.Cmd != "label" && ins.Cmd != "expose" {
				return nil
			}
		}
		segs := run.Segments()
		if len(segs) > 1 {
			if segs[0].Sep != "&&" {
				return nil
			}
			body := strings.Join(runBody(ctx.File.Raw(run)), "\n")
			first, rest, ok := splitFirstAnd(body)
			if !ok {
				return nil
			}
			dep.command = first
			restLines = strings.Split(run.Keyword()+" "+rest, "\n")
		} else {
			dep.command = strings.Join(runBody(ctx.File.Raw(run)), "\n")
		}
	}

	dest := broad.Dest()
	if dest == "." || dest == "./" {
		dest = "./"
	} else if !strings.HasSuffix(dest, "/") {
		dest += "/"
	}
	prefix := "COPY "
	if len(flags) > 0 {
		prefix += strings.Join(flags, " ") + " "
	}
	var lines, rootFiles []string
	for _, m := range dep.manifests {
		dir := path.Dir(strings.TrimSuffix(m, "/"))
		switch {
		case strings.HasSuffix(m, "/"):
			lines = append(lines, prefix+m+" "+dest+m)
		case dir != ".":
			lines = append(lines, prefix+m+" "+dest+dir+"/")
		default:
			rootFiles = append(rootFiles, m)
		}
	}
	if len(rootFiles) > 0 {
		lines = append([]string{prefix + strings.Join(rootFiles, " ") + " " + dest}, lines...)
	}
	runLines := strings.Split(run.Keyword()+" "+dep.command, "\n")
	lines = append(lines, runLines...)

	edits := []Edit{insertEdit(commentStart(ctx.File, broad), lines...)}
	if dep.moved {
		edits = append(edits, Edit{Start: run.StartLine, End: run.EndLine, Lines: restLines})
	}
	return edits
}

// commentStart returns the first line of the comment block directly above
// an instruction (or the instruction's own line when there is none).
func commentStart(f *dockerfile.File, ins *dockerfile.Instruction) int {
	ln := ins.StartLine
	for ln > 1 && strings.HasPrefix(strings.TrimSpace(f.Lines[ln-2]), "#") {
		ln--
	}
	return ln
}

// splitFirstAnd splits a shell command at its first top-level "&&". The
// returned parts have surrounding whitespace and line continuations
// trimmed.
func splitFirstAnd(cmd string) (first, rest string, ok bool) {
	var quote rune
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '\\':
			i++
		case c == '\'' || c == '"':
			quote = c
		case c == '&' && i+1 < len(rs) && rs[i+1] == '&':
			return trimCont(string(rs[:i])), trimCont(string(rs[i+2:])), true
		}
	}
	return "", "", false
}

// trimCont trims whitespace and dangling line continuations from both ends.
func trimCont(s string) string {
	for {
		t := strings.TrimSpace(s)
		t = strings.TrimSuffix(t, "\\")
		t = strings.TrimPrefix(t, "\\")
		t = strings.TrimSpace(t)
		if t == s {
			return t
		}
		s = t
	}
}

// optional returns the files that exist in the build context. When the
// context is unknown it returns them as globs so a COPY cannot fail.
func (c *Context) optional(files ...string) []string {
	var out []string
	for _, f := range files {
		if c.Dir == "" {
			out = append(out, f+"*")
		} else if c.exists(f) {
			out = append(out, f)
		}
	}
	return out
}

func positional(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

func detectDepInstall(ctx *Context, s sh.Segment) *depInstall {
	name, sub := s.Name(), s.Subcommand()
	trigger := strings.TrimSpace(strings.Join(s.Words, " "))
	switch name {
	case "npm":
		if (sub == "install" || sub == "i" || sub == "ci") && len(positional(s.Args())) == 1 && !s.HasArg("-g", "--global") {
			return nodeDep(ctx, "npm", trigger, "package*.json")
		}
	case "yarn":
		if (sub == "" || sub == "install") && !s.HasArg("global") {
			return nodeDep(ctx, "yarn", trigger, append([]string{"package.json"}, ctx.optional("yarn.lock", ".yarnrc.yml")...)...)
		}
	case "pnpm":
		if (sub == "install" || sub == "i") && len(positional(s.Args())) == 1 && !s.HasArg("-g", "--global") {
			d := nodeDep(ctx, "pnpm", trigger, append([]string{"package.json"}, ctx.optional("pnpm-lock.yaml")...)...)
			if ctx.exists("pnpm-workspace.yaml") {
				d.autofix = false
			}
			return d
		}
	case "bun":
		if sub == "install" && len(positional(s.Args())) == 1 {
			return nodeDep(ctx, "bun", trigger, append([]string{"package.json"}, ctx.optional("bun.lockb", "bun.lock")...)...)
		}
	case "pip", "pip3", "python", "python3":
		return pipDep(ctx, s, trigger)
	case "pipenv":
		if sub == "install" && len(positional(s.Args())) == 1 {
			return &depInstall{eco: "Python (pipenv)", trigger: trigger, moved: true, autofix: true,
				manifests: append([]string{"Pipfile"}, ctx.optional("Pipfile.lock")...)}
		}
	case "poetry":
		if sub == "install" {
			return &depInstall{eco: "Python (poetry)", trigger: trigger,
				manifests: []string{"pyproject.toml", "poetry.lock"},
				hint:      "COPY pyproject.toml poetry.lock ./ and RUN poetry install --no-root before COPY . ., then install the project itself."}
		}
	case "uv":
		if sub == "sync" {
			return &depInstall{eco: "Python (uv)", trigger: trigger,
				manifests: []string{"pyproject.toml", "uv.lock"},
				hint:      "COPY pyproject.toml uv.lock ./ and RUN uv sync --no-install-project before COPY . ., then run uv sync again."}
		}
	case "go":
		return goDep(ctx, s, trigger)
	case "mvn", "./mvnw", "mvnw":
		return mavenDep(ctx, s, name, trigger)
	case "gradle", "./gradlew", "gradlew":
		for _, a := range s.Args() {
			switch a {
			case "build", "assemble", "bootJar", "jar", "shadowJar", "installDist", "test":
				return &depInstall{eco: "Gradle", trigger: trigger,
					manifests: []string{"build.gradle", "settings.gradle"},
					hint: "COPY settings.gradle* build.gradle* (and gradlew + gradle/) first and RUN " + name +
						" dependencies --no-daemon before COPY . ., or use a BuildKit cache mount for ~/.gradle."}
			}
		}
	}
	return nil
}

func nodeDep(ctx *Context, tool, trigger string, manifests ...string) *depInstall {
	d := &depInstall{eco: "Node.js (" + tool + ")", trigger: trigger, moved: true, autofix: true,
		manifests: append(manifests, ctx.optional(".npmrc")...)}
	if b, ok := ctx.readFile("package.json"); ok && strings.Contains(string(b), `"workspaces"`) {
		d.autofix = false
		d.hint = "This is a workspace (monorepo): COPY every package.json and the lock file first, install, then COPY . ."
	}
	return d
}

func pipDep(ctx *Context, s sh.Segment, trigger string) *depInstall {
	args := s.Args()
	if s.Name() == "python" || s.Name() == "python3" {
		if len(args) < 2 || args[0] != "-m" || args[1] != "pip" {
			return nil
		}
		args = args[2:]
	}
	if len(args) == 0 || args[0] != "install" {
		return nil
	}
	var reqs []string
	local := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "-r" || a == "--requirement" || a == "-c" || a == "--constraint") && i+1 < len(args):
			reqs = append(reqs, args[i+1])
			i++
		case strings.HasPrefix(a, "--requirement="):
			reqs = append(reqs, strings.TrimPrefix(a, "--requirement="))
		case strings.HasPrefix(a, "-r") && len(a) > 2:
			reqs = append(reqs, a[2:])
		case a == "." || a == "-e" || strings.HasPrefix(a, "./") || strings.HasPrefix(a, ".["):
			local = true
		}
	}
	if len(reqs) == 0 && !local {
		return nil // pip install <packages>: not driven by project files
	}
	if len(reqs) == 0 {
		return &depInstall{eco: "Python (pip)", trigger: trigger, manifests: []string{"pyproject.toml", "setup.py"},
			hint: "Install dependencies from a requirements/lock file copied before COPY . ., then `pip install --no-deps .` after it."}
	}
	d := &depInstall{eco: "Python (pip)", trigger: trigger, moved: true, autofix: true}
	seen := map[string]bool{}
	var walk func(string)
	walk = func(r string) {
		if seen[r] || strings.ContainsAny(r, "$*") {
			d.autofix = d.autofix && !strings.Contains(r, "$")
			return
		}
		seen[r] = true
		d.manifests = append(d.manifests, r)
		b, ok := ctx.readFile(r)
		if !ok {
			return
		}
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) == 0 {
				continue
			}
			switch {
			case (f[0] == "-r" || f[0] == "-c") && len(f) > 1:
				walk(path.Join(path.Dir(r), f[1]))
			case f[0] == "-e" || f[0] == "." || strings.HasPrefix(f[0], "./") || strings.HasPrefix(f[0], "file:"):
				d.autofix = false // requirements reference local source
			}
		}
	}
	for _, r := range reqs {
		walk(path.Clean(r))
	}
	if local {
		d.autofix = false
	}
	if !d.autofix {
		d.hint = "COPY the requirements file(s) first and install them before COPY . .; install local packages after the full COPY."
	}
	return d
}

func goDep(ctx *Context, s sh.Segment, trigger string) *depInstall {
	args := s.Args()
	if len(args) == 0 {
		return nil
	}
	moved := false
	switch args[0] {
	case "mod":
		if len(args) < 2 || args[1] != "download" {
			return nil
		}
		moved = true
	case "build", "install", "test", "vet", "generate", "run":
		for _, a := range args[1:] {
			if strings.Contains(a, "@") {
				return nil // go install pkg@version does not use the module
			}
		}
	default:
		return nil
	}
	if ctx.Dir != "" && !ctx.exists("go.mod") {
		return nil
	}
	return &depInstall{eco: "Go module", trigger: trigger, moved: moved, autofix: true,
		manifests: append([]string{"go.mod"}, ctx.optional("go.sum")...),
		command:   "go mod download"}
}

func mavenDep(ctx *Context, s sh.Segment, exe, trigger string) *depInstall {
	build, offline := false, false
	for _, a := range s.Args() {
		switch a {
		case "package", "install", "verify", "compile", "test", "spring-boot:repackage":
			build = true
		case "dependency:go-offline", "dependency:resolve":
			offline = true
		}
	}
	if !build && !offline {
		return nil
	}
	d := &depInstall{eco: "Maven", trigger: trigger, autofix: true, manifests: []string{"pom.xml"},
		command: exe + " -B dependency:go-offline"}
	if offline && !build {
		d.moved = true
	}
	if exe != "mvn" {
		d.manifests = append(d.manifests, "mvnw", ".mvn/")
	}
	if b, ok := ctx.readFile("pom.xml"); ok && strings.Contains(string(b), "<modules>") {
		d.autofix = false
		d.hint = "Multi-module build: COPY every pom.xml first, run `mvn -B dependency:go-offline`, then COPY . ."
	}
	return d
}
