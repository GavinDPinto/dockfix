package rules

import (
	"fmt"
	"strings"

	"github.com/GavinDPinto/dockfix/internal/dockerfile"
)

func init() {
	register(&Rule{
		ID:       "DF001",
		Name:     "root-user",
		Category: Security,
		Severity: Warning,
		Title:    "Container runs as root",
		Explanation: "Without a USER instruction the container's main process runs as root (UID 0). " +
			"If the application is compromised, the attacker is root inside the container, which makes " +
			"container escapes and tampering with mounted volumes far more dangerous.",
		Fix:      "Create an unprivileged user and switch to it with USER before CMD/ENTRYPOINT.",
		Autofix:  SafeFix,
		FixOrder: 90,
		Check:    checkRootUser,
	})
	register(&Rule{
		ID:       "DF002",
		Name:     "unpinned-base-image",
		Category: Security,
		Severity: Warning,
		Title:    "Base image uses :latest or no tag",
		Explanation: "An image without a tag (or tagged :latest) resolves to whatever was published most recently. " +
			"Builds stop being reproducible, and a new major version can silently break the image or pull in " +
			"unreviewed changes.",
		Fix:   "Pin an explicit version tag, e.g. node:20.11-bookworm-slim.",
		Check: checkUnpinned,
	})
	register(&Rule{
		ID:       "DF003",
		Name:     "no-digest-pinning",
		Category: Security,
		Severity: Info,
		Title:    "Base image is not pinned by digest",
		Explanation: "Tags are mutable: the publisher can move node:20 to a different image at any time. " +
			"Pinning by digest (image:tag@sha256:...) guarantees every build uses exactly the same bytes; " +
			"tools like Renovate or Dependabot can keep the digest up to date.",
		Fix:   "Append the image digest: FROM image:tag@sha256:<digest> (docker buildx imagetools inspect image:tag).",
		Check: checkDigest,
	})
}

// Images whose entrypoint drops privileges itself (gosu/su-exec) or that
// need root to start; adding USER would break them.
var selfManagedUserImages = map[string]bool{
	"postgres": true, "mysql": true, "mariadb": true, "redis": true, "mongo": true,
	"rabbitmq": true, "elasticsearch": true, "memcached": true, "cassandra": true,
}

// Images that need root for their default configuration (binding to port
// 80, writing to /var/cache) and have an unprivileged variant.
var unprivilegedVariants = map[string]string{
	"nginx": "nginxinc/nginx-unprivileged",
	"httpd": "a non-root httpd configuration listening on a port above 1024",
}

func isRootUser(u string) bool {
	u = strings.TrimSpace(u)
	name, _, _ := strings.Cut(u, ":")
	return name == "root" || name == "0"
}

func checkRootUser(ctx *Context) []Finding {
	f := ctx.File
	final := f.FinalStage()
	// The last USER in the final stage, or in the nearest stage it inherits
	// from, decides who the container runs as.
	var lastUser *dockerfile.Instruction
	for _, st := range final.Chain() {
		for _, ins := range st.Instructions {
			if ins.Cmd == "user" {
				lastUser = ins
			}
		}
		if lastUser != nil {
			break
		}
	}
	base, known := final.RootBase()
	if known {
		if base.Contains("nonroot") || strings.HasPrefix(strings.ToLower(base.Name), "cgr.dev/") ||
			selfManagedUserImages[base.Repo()] || strings.Contains(base.Name, "unprivileged") ||
			strings.HasPrefix(strings.ToLower(base.Name), "bitnami/") {
			if lastUser == nil {
				return nil
			}
		}
	}
	if lastUser != nil {
		if len(lastUser.Args) == 0 || !isRootUser(lastUser.Args[0]) {
			return nil
		}
		return []Finding{{
			Line: lastUser.StartLine, EndLine: lastUser.EndLine,
			Message: fmt.Sprintf("Final stage switches to %q; the container will run as root", lastUser.Args[0]),
			Fix:     "Switch to an unprivileged user after the steps that need root, e.g. USER 65532:65532.",
		}}
	}

	fd := Finding{
		Line: final.From.StartLine, EndLine: final.From.EndLine,
		Message: "No USER instruction: the container runs as root",
	}
	if known {
		if alt, ok := unprivilegedVariants[base.Repo()]; ok {
			fd.Fix = fmt.Sprintf("%s needs root in its default configuration; use %s instead.", base.Repo(), alt)
			return []Finding{fd}
		}
	}
	if !ctx.editable() {
		return []Finding{fd}
	}
	lines, desc := nonRootUserLines(base, known)
	fd.Fix = "Add " + desc + " before CMD/ENTRYPOINT. Make sure files the app writes to are owned by that user (COPY --chown)."
	fd.Edits = []Edit{insertEdit(userInsertLine(final), lines...)}
	return []Finding{fd}
}

// nonRootUserLines returns the instructions that create and switch to an
// unprivileged user, chosen to work with the base image's tooling.
func nonRootUserLines(base dockerfile.ImageRef, known bool) ([]string, string) {
	if !known {
		return []string{"USER 65532:65532"}, "USER 65532:65532"
	}
	repo := base.Repo()
	switch {
	case repo == "node":
		return []string{"USER node"}, `"USER node" (the node image ships a "node" user)`
	case base.Contains("alpine"):
		return []string{
			"RUN addgroup -S app && adduser -S -G app app",
			"USER app",
		}, "an \"app\" user (addgroup/adduser) and USER app"
	case base.IsScratch() || base.Contains("distroless") || base.Contains("ubi") ||
		base.Contains("busybox") || base.Contains("static"):
		return []string{"USER 65532:65532"}, "USER 65532:65532 (numeric, no /etc/passwd entry needed)"
	case debianFamily[repo]:
		return []string{
			"RUN groupadd --system app && useradd --system --gid app --create-home app",
			"USER app",
		}, "an \"app\" user (groupadd/useradd) and USER app"
	}
	return []string{"USER 65532:65532"}, "USER 65532:65532 (numeric, no /etc/passwd entry needed)"
}

// Official images based on Debian/Ubuntu/RHEL that ship useradd.
var debianFamily = map[string]bool{
	"debian": true, "ubuntu": true, "python": true, "golang": true, "ruby": true, "php": true,
	"openjdk": true, "eclipse-temurin": true, "maven": true, "gradle": true, "rust": true,
	"perl": true, "buildpack-deps": true, "elixir": true, "erlang": true, "haskell": true,
	"centos": true, "fedora": true, "rockylinux": true, "almalinux": true, "oraclelinux": true,
	"sdk": true, "aspnet": true, "runtime": true, "julia": true, "r-base": true, "swift": true,
	"clojure": true, "groovy": true, "sapmachine": true, "ibm-semeru-runtimes": true,
}

// runtimeOnly instructions configure how the container runs rather than
// building the filesystem, so USER can go before them.
var runtimeOnly = map[string]bool{
	"cmd": true, "entrypoint": true, "expose": true, "healthcheck": true, "label": true,
	"stopsignal": true, "volume": true, "env": true, "onbuild": true, "maintainer": true,
}

// userInsertLine returns the line before which USER should be inserted: just
// before the trailing run-time configuration of the final stage.
func userInsertLine(st *dockerfile.Stage) int {
	ins := st.Instructions
	i := len(ins)
	for i > 0 && runtimeOnly[ins[i-1].Cmd] {
		i--
	}
	if i == len(ins) {
		if i == 0 {
			return st.From.EndLine + 1
		}
		return ins[i-1].EndLine + 1
	}
	// keep comments directly above the instruction attached to it
	line := ins[i].StartLine
	return line - len(ins[i].Comments)
}

func checkUnpinned(ctx *Context) []Finding {
	var out []Finding
	for _, st := range ctx.File.Stages {
		if st.Parent != nil || st.Dynamic || st.Base.IsScratch() || st.Base.Name == "" {
			continue
		}
		b := st.Base
		if b.Digest != "" {
			continue
		}
		var msg string
		switch {
		case b.Tag == "":
			msg = fmt.Sprintf("Base image %q has no tag and resolves to :latest", b.Name)
		case strings.EqualFold(b.Tag, "latest"):
			msg = fmt.Sprintf("Base image %q uses the mutable :latest tag", b.Raw)
		default:
			continue
		}
		out = append(out, Finding{
			Line: st.From.StartLine, EndLine: st.From.EndLine, Message: msg,
			Fix: fmt.Sprintf("Pin a version, e.g. %s:%s.", b.Name, exampleTag(b.Repo())),
		})
	}
	return out
}

func exampleTag(repo string) string {
	switch repo {
	case "node":
		return "20-bookworm-slim"
	case "python":
		return "3.12-slim"
	case "golang":
		return "1.22-bookworm"
	case "alpine":
		return "3.20"
	case "ubuntu":
		return "24.04"
	case "debian":
		return "12-slim"
	case "openjdk", "eclipse-temurin":
		return "21-jre"
	case "maven":
		return "3.9-eclipse-temurin-21"
	}
	return "<version>"
}

func checkDigest(ctx *Context) []Finding {
	var out []Finding
	for _, st := range ctx.File.Stages {
		if st.Parent != nil || st.Dynamic || st.Base.IsScratch() || st.Base.Name == "" || st.Base.Digest != "" {
			continue
		}
		out = append(out, Finding{
			Line: st.From.StartLine, EndLine: st.From.EndLine,
			Message: fmt.Sprintf("Base image %q is not pinned by digest", st.Base.Raw),
		})
	}
	return out
}
