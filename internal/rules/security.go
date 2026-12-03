package rules

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

func init() {
	register(&Rule{
		ID:       "DF030",
		Name:     "secret-in-env-arg",
		Category: Security,
		Severity: Error,
		Title:    "Secret passed via ENV or ARG",
		Explanation: "ENV values are stored in the image config and visible to anyone who can pull the image " +
			"(docker inspect). ARG values are recorded in the image history (docker history) of every layer " +
			"that uses them. Neither is a safe place for passwords, tokens or keys.",
		Fix: "Use a BuildKit secret mount (RUN --mount=type=secret,id=name ...) for build-time secrets, " +
			"and inject runtime secrets from your orchestrator.",
		Check: checkSecrets,
	})
	register(&Rule{
		ID:       "DF031",
		Name:     "add-instead-of-copy",
		Category: Security,
		Severity: Warning,
		Title:    "ADD used where COPY is sufficient",
		Explanation: "ADD has implicit behaviour: it auto-extracts local tar archives and downloads remote URLs " +
			"without verification. COPY does only what it says, so it is preferred whenever you are just " +
			"copying files from the build context.",
		Fix:      "Replace ADD with COPY.",
		Autofix:  SafeFix,
		FixOrder: 50,
		Check:    checkAdd,
	})
	register(&Rule{
		ID:       "DF032",
		Name:     "curl-pipe-shell",
		Category: Security,
		Severity: Warning,
		Title:    "Remote script piped into a shell",
		Explanation: "`curl ... | sh` executes whatever the server returns, with no integrity check, as root " +
			"during the build. A compromised or spoofed server (or a truncated download) runs arbitrary code " +
			"in your image.",
		Fix: "Download the script to a file, verify its checksum (sha256sum -c), then run it; or install " +
			"the tool from a package manager or a pinned release artifact.",
		Check: checkCurlPipe,
	})
}

var (
	secretNameRe = regexp.MustCompile(`(?i)(PASSWORD|PASSWD|PASSPHRASE|SECRET|TOKEN|API_?KEY|PRIVATE_?KEY|ACCESS_?KEY|AUTH_?KEY|CREDENTIALS?|(^|_)KEY$|(^|_)PASS$|(^|_)PWD$)`)
	// Names that look secret-ish but hold a pointer or public data.
	notSecretRe = regexp.MustCompile(`(?i)(_FILE|_PATH|_DIR|_URL|_URI|_ENDPOINT|_HOST|_PORT|_USER|_USERNAME|_NAME|_ID|_TYPE|_LENGTH|_TTL|_EXPIRY|_HEADER|_VERSION)$|^GPG_KEYS?$|PUBLIC_?KEY|^KEY_?SERVER`)
	// Values that are secrets regardless of the variable name.
	secretValueRe = regexp.MustCompile(`AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36}|github_pat_[A-Za-z0-9_]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|sk_live_[A-Za-z0-9]{16,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|glpat-[A-Za-z0-9_-]{20}`)
)

func isSecretName(name string) bool {
	return secretNameRe.MatchString(name) && !notSecretRe.MatchString(name)
}

func checkSecrets(ctx *Context) []Finding {
	var out []Finding
	for _, ins := range ctx.File.Instructions {
		var pairs []dockerfile.KV
		switch ins.Cmd {
		case "env":
			pairs = ins.EnvPairs()
		case "arg":
			pairs = ins.ArgPairs()
		default:
			continue
		}
		kw := strings.ToUpper(ins.Cmd)
		for _, kv := range pairs {
			var msg string
			switch {
			case secretValueRe.MatchString(kv.Value):
				msg = fmt.Sprintf("%s %s contains what looks like a hard-coded credential", kw, kv.Key)
			case isSecretName(kv.Key) && ins.Cmd == "env" && kv.Value != "":
				msg = fmt.Sprintf("ENV %s bakes a secret into the image config (visible via docker inspect)", kv.Key)
			case isSecretName(kv.Key) && ins.Cmd == "env":
				msg = fmt.Sprintf("ENV %s looks like a secret; values set here end up in the image config", kv.Key)
			case isSecretName(kv.Key):
				msg = fmt.Sprintf("ARG %s looks like a secret; build-arg values are recorded in the image history", kv.Key)
			default:
				continue
			}
			id := strings.ToLower(kv.Key)
			out = append(out, Finding{
				Line: ins.StartLine, EndLine: ins.EndLine, Message: msg,
				Fix: fmt.Sprintf("Remove it and use `RUN --mount=type=secret,id=%s,env=%s <cmd>` at build time "+
					"(docker build --secret id=%s,env=%s), or inject it at runtime.", id, kv.Key, id, kv.Key),
			})
		}
	}
	return out
}

var archiveExt = []string{".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz", ".tbz2", ".tar.xz", ".txz", ".tar.zst", ".tzst", ".tar.lz", ".tlz"}

func isArchive(s string) bool {
	l := strings.ToLower(s)
	for _, e := range archiveExt {
		if strings.HasSuffix(l, e) {
			return true
		}
	}
	return strings.Contains(l, "*") && (strings.Contains(l, ".tar") || strings.Contains(l, ".tgz"))
}

var addKeywordRe = regexp.MustCompile(`(?i)^(\s*)add\b`)

func checkAdd(ctx *Context) []Finding {
	var out []Finding
	for _, ins := range ctx.File.Instructions {
		if ins.Cmd != "add" || len(ins.Args) < 2 {
			continue
		}
		srcs := ins.Sources()
		remote, archive := false, false
		for _, s := range srcs {
			remote = remote || dockerfile.IsRemote(s)
			archive = archive || isArchive(s)
		}
		_, checksum := ins.Flag("checksum")
		_, unpack := ins.Flag("unpack")
		_, keepGit := ins.Flag("keep-git-dir")
		switch {
		case archive || unpack || keepGit:
			continue // ADD's extraction / git features are the point here
		case remote && checksum:
			continue
		case remote:
			out = append(out, Finding{
				Line: ins.StartLine, EndLine: ins.EndLine,
				Message: "ADD downloads a remote file without verifying it",
				Fix:     "Add --checksum=sha256:<digest> to the ADD, or download with curl in a RUN and verify with sha256sum.",
			})
			continue
		}
		fd := Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: fmt.Sprintf("ADD %s copies local files; use COPY", strings.Join(srcs, " ")),
		}
		if ctx.editable() {
			raw := cloneLines(ctx.File.Raw(ins))
			raw[0] = addKeywordRe.ReplaceAllStringFunc(raw[0], func(m string) string {
				ind := indentOf(m)
				if strings.TrimSpace(m) == "add" {
					return ind + "copy"
				}
				return ind + "COPY"
			})
			fd.Edits = []Edit{replaceEdit(ins, raw)}
		}
		out = append(out, fd)
	}
	return out
}

var (
	shells           = map[string]bool{"sh": true, "bash": true, "zsh": true, "ash": true, "dash": true, "ksh": true, "python": true, "python3": true, "perl": true, "ruby": true, "node": true}
	substPipeShellRe = regexp.MustCompile(`\b(sh|bash|zsh|ash|dash)\b[^|;&]*(-c\s*)?["']?\$\(\s*(curl|wget)\b|<\(\s*(curl|wget)\b`)
)

func checkCurlPipe(ctx *Context) []Finding {
	var out []Finding
	eachRun(ctx.File, func(ins *dockerfile.Instruction) {
		segs := ins.Segments()
		hit := ""
		for i := 0; i+1 < len(segs); i++ {
			n := segs[i].Name()
			if (n == "curl" || n == "wget") && segs[i].Sep == "|" && shells[segs[i+1].Name()] {
				hit = n + " ... | " + segs[i+1].Name()
				break
			}
		}
		if hit == "" {
			if m := substPipeShellRe.FindString(ins.Command()); m != "" {
				hit = "shell executing a downloaded script"
			}
		}
		if hit == "" {
			return
		}
		out = append(out, Finding{
			Line: ins.StartLine, EndLine: ins.EndLine,
			Message: fmt.Sprintf("Remote script executed without verification (%s)", hit),
		})
	})
	return out
}
