# dockfix

**Find and fix image-size, security and build-speed problems in Dockerfiles.**

`dockfix` lints Dockerfiles with [BuildKit's own parser](https://github.com/moby/buildkit/tree/master/frontend/dockerfile/parser),
explains every problem it finds, and rewrites the Dockerfile to fix many of them. It is a single static
binary and never needs a Docker daemon.

```console
$ dockfix lint                 # colored report for ./Dockerfile
$ dockfix fix                  # preview fixes as a diff
$ dockfix fix --write          # apply them
$ dockfix lint --format sarif -o dockfix.sarif .   # for GitHub code scanning
```

- [What it checks](#what-it-checks)
- [Before and after](#before-and-after)
- [Install](#install)
- [Usage](#usage)
- [Configuration](#configuration)
- [CI: GitHub Action and code scanning](#ci-github-action-and-code-scanning)
- [pre-commit](#pre-commit)
- [How fixes work](#how-fixes-work)
- [Development](#development)

## What it checks

Every rule has an ID, a default severity, an explanation and a fix. Run `dockfix rules` for the list,
`dockfix explain DF020` for details, or see [docs/rules.md](docs/rules.md).

| ID | Rule | Severity | Autofix |
|---|---|---|---|
| DF001 | Container runs as root (no `USER`, or `USER root`) | warning | safe |
| DF002 | Base image uses `:latest` or no tag | warning | |
| DF003 | Base image not pinned by digest | info | |
| DF010 | `apt-get` without `rm -rf /var/lib/apt/lists/*` | warning | safe |
| DF011 | `apt-get install` without `--no-install-recommends` | info | unsafe |
| DF012 | `apk add` without `--no-cache` | warning | safe |
| DF013 | `yum`/`dnf`/`microdnf` install without `clean all` | warning | safe |
| DF014 | Consecutive `RUN`s that should be merged | warning | safe |
| DF020 | `COPY . .` before installing dependencies (npm/yarn/pnpm/bun, pip/pipenv/poetry/uv, Go modules, Maven, Gradle) | warning | safe* |
| DF030 | Secrets in `ENV`/`ARG` (`*_TOKEN`, `*_KEY`, `PASSWORD`, known token formats) | error | |
| DF031 | `ADD` where `COPY` is enough; `ADD <url>` without `--checksum` | warning | safe |
| DF032 | `curl … \| sh` and friends | warning | |
| DF040 | No `HEALTHCHECK` | info | |
| DF041 | No `.dockerignore` | warning | |
| DF042 | `.dockerignore` doesn't exclude `.git` / `node_modules` | warning | |
| DF050 | Single-stage build of a compiled language (Go, Rust, Java, .NET) — prints a multi-stage rewrite | warning | unsafe |

\* DF020 is autofixed when the move is provably safe (e.g. the dependency install doesn't depend on
an `ENV` set after the copy, and isn't a monorepo/workspace); otherwise you get specific instructions.

## Before and after

### A typical Node.js Dockerfile

```dockerfile
FROM node:20

RUN apt-get update
RUN apt-get install -y python3 make g++

WORKDIR /usr/src/app

# Copy the application
COPY . .
RUN npm ci && npm run build

ENV NODE_ENV=production
EXPOSE 3000
CMD ["node", "dist/server.js"]
```

`dockfix lint` (colors omitted):

```text
testdata/fixtures/node/Dockerfile
   -  warning  DF042  .dockerignore does not exclude node_modules
        ↳ Add node_modules to .dockerignore.
   1  warning  DF001  No USER instruction: the container runs as root  [fixable]
        │ FROM node:20
        ↳ Add "USER node" (the node image ships a "node" user) before CMD/ENTRYPOINT. Make sure files
          the app writes to are owned by that user (COPY --chown).
   1  info     DF003  Base image "node:20" is not pinned by digest
   ...
   3  warning  DF014  2 consecutive RUN instructions create 2 layers  [fixable]
        │ RUN apt-get update …
        ↳ Join the commands into a single RUN with && and line continuations.
   4  warning  DF010  apt-get leaves its package lists in /var/lib/apt/lists in this layer  [fixable]
        │ RUN apt-get install -y python3 make g++
        ↳ End the RUN with: && rm -rf /var/lib/apt/lists/*
   9  warning  DF020  Whole build context copied before `npm ci` (line 10); any source change re-installs all Node.js (npm) dependencies  [fixable]
        │ COPY . .
        ↳ COPY package*.json first and run `npm ci` before copying the rest of the source.

✖ 9 problems (0 errors, 6 warnings, 3 info) in 1 file
  5 fixable with dockfix fix --write (1 more with --unsafe)
```

`dockfix fix --write` shows the diff, then writes it:

```diff
--- a/testdata/fixtures/node/Dockerfile
+++ b/testdata/fixtures/node/Dockerfile
@@ -1,14 +1,18 @@
 FROM node:20

-RUN apt-get update
-RUN apt-get install -y python3 make g++
+RUN apt-get update && \
+    apt-get install -y python3 make g++ && \
+    rm -rf /var/lib/apt/lists/*

 WORKDIR /usr/src/app

+COPY package*.json ./
+RUN npm ci
 # Copy the application
 COPY . .
-RUN npm ci && npm run build
+RUN npm run build

+USER node
 ENV NODE_ENV=production
 EXPOSE 3000
 CMD ["node", "dist/server.js"]
```

One layer instead of two for system packages, no stale apt lists in the image, `npm ci` stays cached
until `package.json`/`package-lock.json` change, and the app no longer runs as root.

### A single-stage Go build

```dockerfile
FROM golang:1.22

ENV CGO_ENABLED=0
WORKDIR /src
COPY . .
RUN go build -trimpath -o /bin/api ./cmd/api

EXPOSE 8080
ENTRYPOINT ["/bin/api"]
```

DF050 prints a multi-stage rewrite in the lint report; `dockfix fix --write --unsafe` applies it together
with the safe fixes (here: caching `go mod download`):

```dockerfile
FROM golang:1.22 AS build

ENV CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -o /bin/api ./cmd/api

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /src
COPY --from=build /bin/api /bin/api
EXPOSE 8080
ENTRYPOINT ["/bin/api"]
```

The final image goes from the ~800 MB Go toolchain image to a few MB, and runs as a non-root user.
dockfix picks the runtime image from what it sees (distroless `static` when `CGO_ENABLED=0`, `base`
otherwise, `alpine` for Alpine builders, `eclipse-temurin:<version>-jre` for Java,
`mcr.microsoft.com/dotnet/aspnet` for .NET) and converts shell-form `CMD`s to exec form for distroless.

More examples, including a [deliberately terrible Dockerfile](testdata/fixtures/terrible/Dockerfile) and
its [report](testdata/golden/terrible.lint.txt) and [fix](testdata/golden/terrible.fix.txt), live in
[`testdata/`](testdata).

## Install

```bash
go install github.com/GavinDPinto/dockfix/cmd/dockfix@latest
```

Or download a binary for Linux, macOS or Windows from the
[releases page](https://github.com/GavinDPinto/dockfix/releases), or build from a clone:

```bash
make build   # produces bin/dockfix
```

## Usage

```text
dockfix lint [path...]   Report problems
dockfix fix  [path...]   Show (and with --write, apply) automatic fixes
dockfix rules            List all rules (--format markdown for docs)
dockfix explain RULE     Explain a rule, e.g. `dockfix explain DF020` or `dockfix explain root-user`
dockfix version
```

A path may be a Dockerfile, a directory (every `Dockerfile`, `Containerfile`, `Dockerfile.*` and
`*.Dockerfile` directly inside it), or `-` for stdin. The default is the current directory. The build
context (used for `.dockerignore` checks and to see which lock files exist) is the Dockerfile's
directory unless you pass `--context DIR`.

**lint**

| Flag | |
|---|---|
| `-f, --format text\|json\|sarif` | Output format (default `text`) |
| `-o, --output FILE` | Write the report to a file |
| `--fail-on error\|warning\|info\|none` | Lowest severity that makes the exit status 1 (default `warning`) |
| `--explain` | Print each rule's explanation along with the fix |
| `--context DIR` | Build context directory |

**fix**

| Flag | |
|---|---|
| `-w, --write` | Write changes (after showing the diff; asks for confirmation in a terminal) |
| `-y, --yes` | Don't ask for confirmation |
| `--unsafe` | Also apply fixes that can change behaviour (DF011, DF050) |
| `--check` | Exit 1 if any fix is available; writes nothing. Good for CI |
| `--context DIR` | Build context directory |

`dockfix fix - < Dockerfile > Dockerfile.fixed` works as a filter.

Global flags: `--config FILE`, `--no-config`, `--color auto|always|never` (also honours `NO_COLOR` and
`FORCE_COLOR`).

**Exit status:** `0` no findings at or above `--fail-on` (or nothing to fix with `--check`); `1` findings
(or fixes available with `--check`); `2` usage, I/O or parse error.

## Configuration

dockfix looks for `.dockfix.yaml` in the Dockerfile's directory and its parents, up to the repository
root. Use `--config` to point at a specific file.

```yaml
# .dockfix.yaml
# Turn rules off (IDs or names).
disable:
  - DF003            # we pin digests with Renovate instead
  - missing-healthcheck

# Per-rule overrides.
rules:
  DF014: { severity: info }
  DF030: { severity: error }
  DF001: { enabled: false }

# Lowest severity that fails `dockfix lint` (error, warning, info, none). Default: warning.
fail-on: warning
```

Unknown keys, rules and severities are rejected, so typos don't silently disable anything.

### Inline suppressions

```dockerfile
# dockfix-ignore DF002,DF003   -- applies to the next instruction
FROM internal-registry/base

# dockfix-ignore               -- all rules, next instruction
RUN curl -fsSL https://trusted.example/install.sh | sh

# dockfix-ignore-file DF040    -- anywhere in the file
```

## CI: GitHub Action and code scanning

The repository is a GitHub Action. It builds dockfix from the tagged source (so the action and the
binary always match) and runs `dockfix lint`.

Show findings as code scanning alerts and PR annotations:

```yaml
name: Dockerfile lint
on: [push, pull_request]

permissions:
  contents: read
  security-events: write   # for upload-sarif

jobs:
  dockfix:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v5
      - uses: GavinDPinto/dockfix@v1.0.0   # or a commit SHA
        with:
          path: |
            Dockerfile
            services/api
          upload-sarif: true
          fail-on: error
```

Inputs: `path` (default `.`), `format` (`text`, `json`, `sarif`), `output`, `fail-on`, `config`,
`upload-sarif`. Outputs: `report` (file path) and `exit-code`.

Plain log output that fails the job on warnings:

```yaml
      - uses: GavinDPinto/dockfix@v1.0.0
```

Without the action, any CI can run the binary directly:

```bash
dockfix lint --format sarif --output dockfix.sarif .
dockfix fix --check .   # fail if autofixes are pending
```

## pre-commit

```yaml
# .pre-commit-config.yaml
repos:
  - repo: https://github.com/GavinDPinto/dockfix
    rev: v1.0.0
    hooks:
      - id: dockfix        # lint; fails the commit on warnings or errors
      - id: dockfix-fix    # apply safe fixes; the commit fails so you can review the changes
```

The hooks build dockfix with Go (pre-commit installs Go if needed) and run on `Dockerfile`,
`Containerfile`, `Dockerfile.*` and `*.Dockerfile` files.

## How fixes work

- **Parsing:** Dockerfiles are parsed with `github.com/moby/buildkit/frontend/dockerfile/parser`, the
  parser `docker build` uses, so heredocs, parser directives, line continuations and JSON forms behave
  exactly as in a real build.
- **Edits are textual and minimal.** Fixes replace or insert specific lines, keeping your comments,
  formatting and continuation style (`&& \` at line ends or leading `&&`). Line endings (LF/CRLF) are
  preserved.
- **Passes until stable.** `fix` lints, applies every non-overlapping fix, re-parses, and repeats. That
  lets fixes compose (merge RUNs, then append apt cleanup to the merged RUN). The test suite checks
  every fixture's fixed output parses, is idempotent, and has no fixable findings left.
- **Safe vs. unsafe.** Safe fixes keep the build's behaviour: e.g. RUNs are only merged when none of the
  earlier ones changes shell state (`cd`, `export`, `set`, `exit`…) and none uses `--mount`, heredocs or
  exec form; dependency installs are only moved when nothing between the copy and the install could
  affect them. `--no-install-recommends` (DF011) can drop packages you rely on (e.g. `curl` recommends
  `ca-certificates`), and the multi-stage rewrite (DF050) changes the runtime image, so both need `--unsafe`.
- **Adding `USER` (DF001)** uses what the base image provides: `USER node` on Node images, `adduser`
  on Alpine, `useradd` on Debian/Ubuntu/RHEL-family images, and numeric `USER 65532:65532` elsewhere.
  If your app writes into directories copied as root, add `--chown` to those `COPY`s. Images that need
  root by default (nginx) or drop privileges in their entrypoint (postgres, redis, …) aren't autofixed.

Not everything can be fixed automatically: secrets, unpinned tags (dockfix can't know which version you
want), `curl | sh`, and health checks need a human, so those findings come with specific instructions.

## Development

```bash
make test     # unit + golden-file tests
make lint     # gofmt, go vet (and golangci-lint if installed)
make golden   # regenerate testdata/golden and docs/rules.md after an intended output change
make demo     # lint and preview fixes for the terrible fixture
make snapshot # local GoReleaser build
```

Layout:

```
cmd/dockfix/          main package
internal/dockerfile/  BuildKit parser wrapper: stages, instructions, image refs
internal/sh/          splits RUN shell commands into simple commands
internal/rules/       one file per rule group; each rule = check + optional edits
internal/fixer/       multi-pass fix engine
internal/report/      text, JSON and SARIF output
internal/cli/         cobra commands; golden tests live here
testdata/fixtures/    Node, Python, Go, Java, terrible and clean Dockerfiles (with build contexts)
testdata/golden/      expected lint (text/JSON/SARIF) and fix output for each fixture
```

Adding a rule: register it in `internal/rules` with an ID, explanation and fix text, add unit tests in
`rules_test.go`, then run `make golden` and review the changed golden files.
