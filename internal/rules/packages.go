package rules

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
	"github.com/GavinDPinto/dockfix/internal/sh"
)

func init() {
	register(&Rule{
		ID:       "DF010",
		Name:     "apt-cache-not-cleaned",
		Category: Size,
		Severity: Warning,
		Title:    "apt-get without removing /var/lib/apt/lists",
		Explanation: "apt-get update downloads package indexes into /var/lib/apt/lists (often 20-50 MB). " +
			"Unless they are deleted in the same RUN, they are baked into that layer forever; deleting them " +
			"in a later layer does not reclaim the space.",
		Fix:      "End the RUN with: && rm -rf /var/lib/apt/lists/*",
		Autofix:  SafeFix,
		FixOrder: 40,
		Check:    checkAptCleanup,
	})
	register(&Rule{
		ID:       "DF011",
		Name:     "apt-install-recommends",
		Category: Size,
		Severity: Info,
		Title:    "apt-get install without --no-install-recommends",
		Explanation: "By default apt installs every \"recommended\" package as well, which frequently doubles " +
			"the size of what you asked for. Note: some recommended packages matter (curl recommends " +
			"ca-certificates), so list those explicitly when adding the flag.",
		Fix:      "Use: apt-get install -y --no-install-recommends <packages>",
		Autofix:  UnsafeFix,
		FixOrder: 41,
		Check:    checkAptRecommends,
	})
	register(&Rule{
		ID:       "DF012",
		Name:     "apk-cache",
		Category: Size,
		Severity: Warning,
		Title:    "apk add without --no-cache",
		Explanation: "apk keeps its package index in /var/cache/apk. --no-cache fetches a fresh index for " +
			"the install and stores nothing, which also makes a separate `apk update` unnecessary.",
		Fix:      "Use: apk add --no-cache <packages>",
		Autofix:  SafeFix,
		FixOrder: 42,
		Check:    checkApk,
	})
	register(&Rule{
		ID:       "DF013",
		Name:     "yum-dnf-cache",
		Category: Size,
		Severity: Warning,
		Title:    "yum/dnf install without cleaning the cache",
		Explanation: "yum, dnf and microdnf keep metadata and downloaded RPMs under /var/cache. Without a " +
			"`clean all` in the same RUN that cache ends up in the image layer.",
		Fix:      "End the RUN with: && yum clean all (or dnf/microdnf clean all)",
		Autofix:  SafeFix,
		FixOrder: 43,
		Check:    checkYum,
	})
	register(&Rule{
		ID:       "DF014",
		Name:     "consecutive-run",
		Category: Size,
		Severity: Warning,
		Title:    "Consecutive RUN instructions should be merged",
		Explanation: "Every RUN creates a new layer. Files created in one layer and deleted in a later one still " +
			"take up space, and each layer adds overhead to pulls. Adjacent RUNs that belong together " +
			"(especially `apt-get update` followed by `apt-get install`, which also causes stale-cache bugs " +
			"when split) should be one RUN joined with &&.",
		Fix:      "Join the commands into a single RUN with && and line continuations.",
		Autofix:  SafeFix,
		FixOrder: 30,
		Check:    checkConsecutiveRuns,
	})
}

func eachRun(f *dockerfile.File, fn func(*dockerfile.Instruction)) {
	for _, st := range f.Stages {
		for _, ins := range st.Instructions {
			if ins.Cmd == "run" {
				fn(ins)
			}
		}
	}
}

func hasCacheMount(ins *dockerfile.Instruction, target string) bool {
	for _, fl := range ins.Flags {
		if strings.HasPrefix(fl, "--mount=") && strings.Contains(fl, "type=cache") && strings.Contains(fl, target) {
			return true
		}
	}
	return false
}

func removesPath(segs []sh.Segment, prefix string) bool {
	for _, s := range segs {
		if s.Name() != "rm" {
			continue
		}
		for _, a := range s.Args() {
			if strings.HasPrefix(a, prefix) {
				return true
			}
		}
	}
	return false
}

func isApt(s sh.Segment) bool {
	n := s.Name()
	return n == "apt-get" || n == "apt"
}

func checkAptCleanup(ctx *Context) []Finding {
	var out []Finding
	eachRun(ctx.File, func(ins *dockerfile.Instruction) {
		segs := ins.Segments()
		uses := false
		for _, s := range segs {
			if isApt(s) {
				switch s.Subcommand() {
				case "update", "install", "upgrade", "dist-upgrade", "full-upgrade":
					uses = true
				}
			}
		}
		if !uses || removesPath(segs, "/var/lib/apt/lists") || hasCacheMount(ins, "/var/lib/apt") {
			return
		}
		fd := Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: "apt-get leaves its package lists in /var/lib/apt/lists in this layer",
		}
		if shellRunEditable(ctx, ins) {
			fd.Edits = []Edit{replaceEdit(ins, appendToRun(ctx.File.Raw(ins), "rm -rf /var/lib/apt/lists/*"))}
		}
		out = append(out, fd)
	})
	return out
}

var aptInstallRe = regexp.MustCompile(`\b(apt-get|apt)((?:[ \t]+-[-\w=:.]+)*)[ \t]+install\b`)

func checkAptRecommends(ctx *Context) []Finding {
	var out []Finding
	eachRun(ctx.File, func(ins *dockerfile.Instruction) {
		missing := false
		for _, s := range ins.Segments() {
			if isApt(s) && s.Subcommand() == "install" &&
				!s.HasArg("--no-install-recommends") && !strings.Contains(strings.Join(s.Args(), " "), "Install-Recommends") {
				missing = true
			}
		}
		if !missing {
			return
		}
		fd := Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: "apt-get install also installs recommended packages",
		}
		if shellRunEditable(ctx, ins) {
			raw := strings.Join(ctx.File.Raw(ins), "\n")
			fixed := insertAfterMatches(raw, aptInstallRe, " --no-install-recommends", "--no-install-recommends")
			if fixed != raw {
				fd.Edits = []Edit{replaceEdit(ins, strings.Split(fixed, "\n"))}
			}
		}
		out = append(out, fd)
	})
	return out
}

// insertAfterMatches inserts text after each regexp match unless the rest
// of that shell command (up to the next &&, ;, |) already contains skipIf.
func insertAfterMatches(s string, re *regexp.Regexp, text, skipIf string) string {
	locs := re.FindAllStringIndex(s, -1)
	for i := len(locs) - 1; i >= 0; i-- {
		end := locs[i][1]
		rest := s[end:]
		if j := strings.IndexAny(rest, ";|&"); j >= 0 {
			rest = rest[:j]
		}
		if strings.Contains(rest, skipIf) {
			continue
		}
		s = s[:end] + text + s[end:]
	}
	return s
}

var (
	apkAddRe    = regexp.MustCompile(`\bapk((?:[ \t]+-[-\w=:.]+)*)[ \t]+add\b`)
	apkUpdateRe = regexp.MustCompile(`\bapk[ \t]+update(?:[ \t]|\\\n)*(?:&&|;)(?:[ \t]|\\\n)*`)
)

func checkApk(ctx *Context) []Finding {
	var out []Finding
	eachRun(ctx.File, func(ins *dockerfile.Instruction) {
		segs := ins.Segments()
		var adds, updates, others int
		missing := false
		for _, s := range segs {
			if s.Name() != "apk" {
				continue
			}
			switch s.Subcommand() {
			case "add":
				adds++
				if !s.HasArg("--no-cache") {
					missing = true
				}
			case "update":
				updates++
			default:
				others++
			}
		}
		if !missing || removesPath(segs, "/var/cache/apk") || hasCacheMount(ins, "/var/cache/apk") {
			return
		}
		fd := Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: "apk add keeps the package index in /var/cache/apk in this layer",
		}
		if shellRunEditable(ctx, ins) {
			raw := strings.Join(ctx.File.Raw(ins), "\n")
			var fixed string
			switch {
			case updates > 0 && others > 0:
				// `apk upgrade` etc. rely on the index from `apk update`; keep it and delete the cache.
				fixed = strings.Join(appendToRun(ctx.File.Raw(ins), "rm -rf /var/cache/apk/*"), "\n")
				fd.Fix = "Delete the index in the same RUN: && rm -rf /var/cache/apk/*"
			default:
				fixed = insertAfterMatches(raw, apkAddRe, " --no-cache", "--no-cache")
				if updates > 0 {
					fixed = apkUpdateRe.ReplaceAllString(fixed, "")
					fd.Fix = "Use apk add --no-cache and drop the separate `apk update`."
				}
			}
			if fixed != raw {
				fd.Edits = []Edit{replaceEdit(ins, strings.Split(fixed, "\n"))}
			}
		}
		out = append(out, fd)
	})
	return out
}

func checkYum(ctx *Context) []Finding {
	var out []Finding
	eachRun(ctx.File, func(ins *dockerfile.Instruction) {
		segs := ins.Segments()
		mgr := ""
		cleaned := false
		for _, s := range segs {
			switch s.Name() {
			case "yum", "dnf", "microdnf":
				switch s.Subcommand() {
				case "install", "groupinstall", "update", "upgrade", "reinstall":
					if mgr == "" {
						mgr = s.Name()
					}
				case "clean":
					cleaned = true
				}
			}
		}
		if mgr == "" || cleaned || removesPath(segs, "/var/cache/yum") || removesPath(segs, "/var/cache/dnf") ||
			hasCacheMount(ins, "/var/cache/") {
			return
		}
		cleanup := mgr + " clean all"
		if mgr == "yum" {
			cleanup += " && rm -rf /var/cache/yum"
		}
		fd := Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: fmt.Sprintf("%s install without `%s clean all` leaves its cache in this layer", mgr, mgr),
			Fix:     "End the RUN with: && " + cleanup,
		}
		if shellRunEditable(ctx, ins) {
			fd.Edits = []Edit{replaceEdit(ins, appendToRun(ctx.File.Raw(ins), cleanup))}
		}
		out = append(out, fd)
	})
	return out
}

// Commands whose effect would leak into later commands if RUNs were merged.
var stateChanging = map[string]bool{
	"cd": true, "pushd": true, "popd": true, "export": true, "source": true, ".": true,
	"set": true, "unset": true, "umask": true, "alias": true, "shopt": true, "ulimit": true,
	"trap": true, "exit": true, "exec": true,
}

func changesShellState(ins *dockerfile.Instruction) bool {
	for _, s := range ins.Segments() {
		if len(s.Words) > 0 && stateChanging[s.Words[0]] {
			return true
		}
	}
	return false
}

// onlyUserSetup reports whether a RUN only creates users/groups. Such a RUN
// is tiny and belongs next to its USER instruction, so it is not merged.
func onlyUserSetup(ins *dockerfile.Instruction) bool {
	for _, s := range ins.Segments() {
		switch s.Name() {
		case "useradd", "groupadd", "adduser", "addgroup", "usermod", "chown":
		default:
			return false
		}
	}
	return true
}

func checkConsecutiveRuns(ctx *Context) []Finding {
	var out []Finding
	f := ctx.File
	for _, st := range f.Stages {
		var group []*dockerfile.Instruction
		flush := func() {
			if len(group) >= 2 {
				out = append(out, mergeFinding(ctx, group))
			}
			group = nil
		}
		for _, ins := range st.Instructions {
			if ins.Cmd != "run" || !shellRunEditable(ctx, ins) || len(ins.Flags) > 0 || onlyUserSetup(ins) {
				flush()
				continue
			}
			group = append(group, ins)
			if changesShellState(ins) {
				// cd/export/... must stay last so it cannot affect merged commands.
				flush()
			}
		}
		flush()
	}
	return out
}

func mergeFinding(ctx *Context, group []*dockerfile.Instruction) Finding {
	f := ctx.File
	first, last := group[0], group[len(group)-1]
	raws := make([][]string, len(group))
	between := make([][]string, len(group)-1)
	for i, ins := range group {
		raws[i] = f.Raw(ins)
		if i > 0 {
			for ln := group[i-1].EndLine + 1; ln < ins.StartLine; ln++ {
				if t := strings.TrimSpace(f.Lines[ln-1]); strings.HasPrefix(t, "#") {
					between[i-1] = append(between[i-1], t)
				}
			}
		}
	}
	return Finding{
		Line: first.StartLine, EndLine: last.EndLine,
		Message: fmt.Sprintf("%d consecutive RUN instructions create %d layers", len(group), len(group)),
		Edits:   []Edit{{Start: first.StartLine, End: last.EndLine, Lines: mergeRuns(raws, between)}},
	}
}
