package rules

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/sh"
)

func init() {
	register(&Rule{
		ID:       "DF050",
		Name:     "single-stage-compiled",
		Category: Size,
		Severity: Warning,
		Title:    "Compiled language built in a single stage",
		Explanation: "A single-stage build of a compiled language ships the compiler, build tools, dependency " +
			"caches and source code in the final image: typically 500 MB-1 GB where the application needs " +
			"a few MB. A multi-stage build compiles in one stage and copies only the artifact into a small " +
			"runtime image, shrinking size and attack surface.",
		Fix:      "Split into a build stage and a minimal runtime stage (see the suggested Dockerfile).",
		Autofix:  UnsafeFix,
		FixOrder: 10,
		Check:    checkSingleStage,
	})
}

type buildInfo struct {
	lang   string // "Go", "Rust", "Java", ".NET"
	tool   string // "maven", "gradle" for Java
	runIdx int    // index of the last build RUN in the stage
	seg    sh.Segment
	cgoOff bool
}

func detectBuild(st *dockerfile.Stage) *buildInfo {
	var info *buildInfo
	cgoOff := false
	for i, ins := range st.Instructions {
		if ins.Cmd == "env" || ins.Cmd == "arg" {
			for _, kv := range append(ins.EnvPairs(), ins.ArgPairs()...) {
				if kv.Key == "CGO_ENABLED" && kv.Value == "0" {
					cgoOff = true
				}
			}
		}
		if ins.Cmd != "run" {
			continue
		}
		for _, s := range ins.Segments() {
			b := classifyBuild(s)
			if b == nil {
				continue
			}
			b.runIdx, b.seg = i, s
			for _, w := range s.Words {
				if w == "CGO_ENABLED=0" {
					cgoOff = true
				}
			}
			info = b
		}
	}
	if info != nil {
		info.cgoOff = cgoOff
	}
	return info
}

func classifyBuild(s sh.Segment) *buildInfo {
	args := s.Args()
	sub := s.Subcommand()
	switch s.Name() {
	case "go":
		if sub == "build" || sub == "install" && !strings.Contains(strings.Join(args, " "), "@") {
			return &buildInfo{lang: "Go"}
		}
	case "cargo":
		if sub == "build" || sub == "install" {
			return &buildInfo{lang: "Rust"}
		}
	case "mvn", "./mvnw", "mvnw":
		for _, a := range args {
			if a == "package" || a == "install" || a == "verify" || a == "spring-boot:repackage" {
				return &buildInfo{lang: "Java", tool: "maven"}
			}
		}
	case "gradle", "./gradlew", "gradlew":
		for _, a := range args {
			switch a {
			case "build", "assemble", "bootJar", "jar", "shadowJar", "installDist":
				return &buildInfo{lang: "Java", tool: "gradle"}
			}
		}
	case "dotnet":
		if sub == "publish" || sub == "build" {
			return &buildInfo{lang: ".NET"}
		}
	}
	return nil
}

func checkSingleStage(ctx *Context) []Finding {
	f := ctx.File
	if len(f.Stages) != 1 {
		return nil
	}
	st := f.Stages[0]
	info := detectBuild(st)
	if info == nil {
		return nil
	}
	rw := planRewrite(f, st, info)
	full := strings.Join(append(cloneLines(f.Lines[:st.From.StartLine-1]), rw.lines...), "\n") + "\n"
	fd := Finding{
		Line: st.From.StartLine, EndLine: st.From.EndLine,
		Message: fmt.Sprintf("Single-stage %s build: the final image ships the toolchain and sources", info.lang),
		Fix: fmt.Sprintf("Build in a \"%s\" stage and copy only %s into %s.",
			rw.buildName, rw.artifactDesc, rw.runtime),
		Suggestion: full,
	}
	if rw.complete && ctx.editable() {
		fd.Edits = []Edit{{Start: st.From.StartLine, End: len(f.Lines), Lines: rw.lines}}
	}
	return []Finding{fd}
}

type rewrite struct {
	lines        []string // replacement for the stage (FROM to end of file)
	buildName    string
	runtime      string
	artifactDesc string
	complete     bool // artifact and runtime fully determined
}

// Instructions that only configure the running container; they move to the
// runtime stage.
var movesToRuntime = map[string]bool{
	"cmd": true, "entrypoint": true, "expose": true, "healthcheck": true,
	"volume": true, "stopsignal": true, "label": true, "maintainer": true,
}

var buildOnlyEnv = regexp.MustCompile(`^(CGO_ENABLED|GOOS|GOARCH|GOARM|GOAMD64|GOFLAGS|GOPROXY|GOPRIVATE|GONOSUMDB|GO111MODULE|GOCACHE|GOMODCACHE|GOPATH|MAVEN_.*|GRADLE_.*|CARGO_.*|RUSTFLAGS|RUSTUP_.*|DOTNET_CLI_.*|NUGET_.*|DEBIAN_FRONTEND)$`)

func planRewrite(f *dockerfile.File, st *dockerfile.Stage, info *buildInfo) rewrite {
	rw := rewrite{buildName: st.Name, complete: true}
	if rw.buildName == "" {
		rw.buildName = "build"
	}
	finalWD := st.Workdir(len(st.Instructions))
	base, _ := st.RootBase()
	alpine := base.Contains("alpine")

	// --- entrypoint/cmd of the original image
	var entry, cmd *dockerfile.Instruction
	for _, ins := range st.Instructions {
		switch ins.Cmd {
		case "entrypoint":
			entry = ins
		case "cmd":
			cmd = ins
		}
	}
	exe := ""
	var cmdWords []string
	for _, ins := range []*dockerfile.Instruction{entry, cmd} {
		if ins == nil {
			continue
		}
		words := ins.Args
		if !ins.JSON && len(ins.Args) == 1 {
			words = strings.Fields(ins.Args[0])
		}
		cmdWords = append(cmdWords, words...)
		if exe == "" && len(words) > 0 {
			exe = words[0]
		}
	}

	// --- artifact and runtime image
	var src, dst string
	shellNeeded := false
	switch info.lang {
	case "Go", "Rust":
		out := flagValue(info.seg.Args(), "-o", "--out-dir")
		wd := st.Workdir(info.runIdx)
		switch {
		case info.lang == "Go" && out != "":
			src = dockerfile.ResolvePath(wd, out)
			dst = src
		case exe != "" && strings.Contains(exe, "/"):
			src = dockerfile.ResolvePath(finalWD, exe)
			dst = src
		case exe != "" && info.seg.Subcommand() == "install":
			if info.lang == "Go" {
				src = "/go/bin/" + exe
			} else {
				src = "/usr/local/cargo/bin/" + exe
			}
			dst = "/usr/local/bin/" + exe
		}
		switch {
		case alpine:
			rw.runtime = "alpine:3.20"
		case info.lang == "Rust":
			rw.runtime = "gcr.io/distroless/cc-debian12:nonroot"
		case info.cgoOff:
			rw.runtime = "gcr.io/distroless/static-debian12:nonroot"
		default:
			rw.runtime = "gcr.io/distroless/base-debian12:nonroot"
		}
		rw.artifactDesc = "the compiled binary"
	case "Java":
		if jar := jarArg(cmdWords); jar != "" {
			src = dockerfile.ResolvePath(finalWD, jar)
			dst = src
		}
		if src == "" {
			dir := "target"
			if info.tool == "gradle" {
				dir = "build/libs"
			}
			src = dockerfile.ResolvePath(finalWD, dir) + "/*.jar"
			dst = dockerfile.ResolvePath(finalWD, dir) + "/"
		}
		ver := javaVersion(base.Tag)
		if alpine {
			rw.runtime = "eclipse-temurin:" + ver + "-jre-alpine"
		} else {
			rw.runtime = "eclipse-temurin:" + ver + "-jre"
		}
		shellNeeded = true
		rw.artifactDesc = "the application jar"
	case ".NET":
		out := flagValue(info.seg.Args(), "-o", "--output")
		switch {
		case out != "":
			src = dockerfile.ResolvePath(st.Workdir(info.runIdx), out)
		default:
			for _, w := range cmdWords {
				if strings.HasSuffix(w, ".dll") && strings.Contains(w, "/") {
					src = path.Dir(dockerfile.ResolvePath(finalWD, w))
				}
			}
		}
		dst = src
		tag := "8.0"
		if base.Tag != "" && base.Repo() == "sdk" {
			tag = base.Tag
		}
		rw.runtime = "mcr.microsoft.com/dotnet/aspnet:" + tag
		shellNeeded = true
		rw.artifactDesc = "the published output"
	}
	if src == "" {
		rw.complete = false
		src, dst = "/path/to/artifact", "/app/"
	}

	// Distroless has no shell: CMD/ENTRYPOINT must be exec form.
	distroless := strings.Contains(rw.runtime, "distroless")
	execForm := map[*dockerfile.Instruction][]string{}
	for _, ins := range []*dockerfile.Instruction{entry, cmd} {
		if ins == nil || ins.JSON || !distroless || len(ins.Args) == 0 {
			continue
		}
		words, ok := toExecForm(strings.Join(ins.Args, " "))
		if !ok {
			shellNeeded = true
			break
		}
		execForm[ins] = words
	}
	if distroless && shellNeeded {
		rw.runtime = "debian:12-slim"
		distroless = false
		execForm = nil
	}

	// --- build stage: everything except run-time configuration
	moved := map[int]bool{} // source line numbers that move to the runtime stage
	var runtimeIns []*dockerfile.Instruction
	for i, ins := range st.Instructions {
		// Files added after the build are runtime assets (configs, agents).
		postBuildCopy := i > info.runIdx && (ins.Cmd == "copy" || ins.Cmd == "add")
		if _, fromStage := ins.Flag("from"); fromStage {
			postBuildCopy = false
		}
		if !movesToRuntime[ins.Cmd] && !postBuildCopy {
			continue
		}
		runtimeIns = append(runtimeIns, ins)
		for ln := commentStart(f, ins); ln <= ins.EndLine; ln++ {
			moved[ln] = true
		}
	}
	from := "FROM "
	for _, fl := range st.From.Flags {
		from += fl + " "
	}
	from += st.BaseRaw + " AS " + rw.buildName
	lines := []string{strings.Replace(from, "FROM", st.From.Keyword(), 1)}
	for ln := st.From.EndLine + 1; ln <= len(f.Lines); ln++ {
		if !moved[ln] {
			lines = append(lines, f.Lines[ln-1])
		}
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}

	// --- runtime stage
	lines = append(lines, "", "FROM "+rw.runtime)
	if finalWD != "/" {
		lines = append(lines, "WORKDIR "+finalWD)
	}
	for _, ins := range st.Instructions {
		if ins.Cmd != "env" {
			continue
		}
		for _, kv := range ins.EnvPairs() {
			if !buildOnlyEnv.MatchString(kv.Key) {
				lines = append(lines, f.Raw(ins)...)
				break
			}
		}
	}
	if !rw.complete {
		lines = append(lines, "# TODO: could not determine the build output; adjust the COPY below")
	}
	lines = append(lines, fmt.Sprintf("COPY --from=%s %s %s", rw.buildName, src, dst))
	emit := func(ins *dockerfile.Instruction) {
		start := commentStart(f, ins)
		lines = append(lines, f.Lines[start-1:ins.StartLine-1]...)
		if words, ok := execForm[ins]; ok {
			lines = append(lines, ins.Keyword()+" "+jsonArray(words))
			return
		}
		if ins.Cmd == "healthcheck" && distroless && !strings.Contains(ins.Original, "NONE") {
			lines = append(lines, "# NOTE: distroless images have no shell or curl; point this HEALTHCHECK at a binary in the image")
		}
		lines = append(lines, f.Raw(ins)...)
	}
	for _, ins := range runtimeIns {
		if ins.Cmd == "copy" || ins.Cmd == "add" {
			emit(ins)
		}
	}
	switch {
	case strings.Contains(rw.runtime, ":nonroot"):
		// distroless :nonroot images already run as UID 65532
	case strings.Contains(rw.runtime, "dotnet/aspnet"):
		lines = append(lines, "USER app")
	default:
		lines = append(lines, "USER 65532:65532")
	}
	for _, ins := range runtimeIns {
		if ins.Cmd != "copy" && ins.Cmd != "add" {
			emit(ins)
		}
	}
	rw.lines = lines
	return rw
}

// jarArg returns the jar run by `java -jar x.jar`, or the first non-flag
// argument ending in .jar.
func jarArg(words []string) string {
	for i, w := range words {
		if w == "-jar" && i+1 < len(words) {
			return words[i+1]
		}
	}
	for _, w := range words {
		if strings.HasSuffix(w, ".jar") && !strings.HasPrefix(w, "-") {
			return w
		}
	}
	return ""
}

func flagValue(args []string, names ...string) string {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1]
			}
			if strings.HasPrefix(a, n+"=") {
				return a[len(n)+1:]
			}
		}
	}
	return ""
}

var (
	javaTwoDigit = regexp.MustCompile(`(?:^|[^0-9.])(1[1-9]|2[0-9])(?:[^0-9.]|$)`)
	javaEight    = regexp.MustCompile(`(?:^|-)8(?:-|$|u)`)
)

func javaVersion(tag string) string {
	if m := javaTwoDigit.FindStringSubmatch(tag); m != nil {
		return m[1]
	}
	if javaEight.MatchString(tag) {
		return "8"
	}
	return "21"
}

func toExecForm(cmd string) ([]string, bool) {
	if strings.ContainsAny(cmd, "$|&;<>*?(){}[]`'\"\\~") {
		return nil, false
	}
	words := strings.Fields(cmd)
	return words, len(words) > 0
}

func jsonArray(words []string) string {
	q := make([]string, len(words))
	for i, w := range words {
		q[i] = strconv.Quote(w)
	}
	return "[" + strings.Join(q, ", ") + "]"
}
