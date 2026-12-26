# gh-actlock

`gh-actlock` is a GitHub CLI extension that improves the security of your GitHub Actions workflows by automatically pinning action references to specific commit SHAs.

## Features

- Pins GitHub Actions and shared workflows to full commit SHAs
- Handles all formats: tags, branches, and already-pinned SHAs
- Preserves original references as in-line comments
- Implements local HTTP caching to reduce API calls
- Preserves file formatting, indentation, and syntax
- Updates pinned SHAs to latest[^1] versions with `-u/--update` flag

## Why Pin GitHub Actions?

GitHub Actions are typically referenced using a tag or branch name:

```yaml
steps:
  - uses: actions/checkout@v4
  - uses: actions/setup-node@main
```

This approach has security implications:

- Tags can be moved to point to different commits
- Branches can be updated with new, potentially malicious code
- Supply chain attacks become possible if action repositories are compromised

By pinning actions to specific commit SHAs, you make your workflows more secure:

```yaml
steps:
  - uses: actions/checkout@a81bbbf8298c0fa03ea29cdc473d45769f953675  # v4
  - uses: actions/setup-node@8f152de45cc393bb48ce5d89d36b731f54556e65  # main
```

## Installation

### Prerequisites

- [GitHub CLI](https://cli.github.com/) (`gh`) installed

### Install as a GitHub CLI extension

```bash
gh ext install esacteksab/gh-actlock
```

## Usage

> [!NOTE]
> `gh-actlock` is designed to be run in the root directory of your Git repository. It expects a `.github/` or `.github/workflows/` directory containing your action or workflow files.

### Commands

- `gh actlock`: Default command to pin actions and shared workflows to the full commit SHA of the current ref.
- `gh actlock -u` or `gh actlock --update`: Update existing pinned SHAs to latest[^1] versions.
- `gh actlock -f <path>` or `gh actlock --file <path>`: Process only this file and print the result, without changing the file. See [Processing a Single File](#processing-a-single-file).
- `gh actlock -f <path> -w` or `gh actlock --file <path> --write`: Process only this file and overwrite it.
- `gh actlock clear -f` or `gh actlock clear --force`: Clear the local cache.

Navigate to your repository's root directory and run:

```bash
gh actlock
```

The extension will:

1. Find all action files in `.github/` or workflow files in `.github/workflows/`.
1. Analyze each file and identify any action or shared workflow references.
1. Resolve non-SHA references (tags, branches) to their corresponding full commit SHAs.
1. Update each action or workflow file with the full commit SHA of the existing reference, preserving the original reference as an inline comment.
1. Add the version as an inline comment to references that are already pinned to a SHA but have no comment. The SHA doesn't change. Existing comments are left alone, but a version that doesn't match the SHA is reported as a warning.

> [!IMPORTANT]
> Make sure you run the command from your repository's root directory where the `.github/` directory is located.

### Updating Pinned Actions and Shared Workflows

To update actions and shared workflows that are already pinned to SHAs to their latest[^1] versions, use the `-u` or `--update` flag:

```bash
gh actlock -u
# or
gh actlock --update
```

This will:

1. Find all action files in `.github/` or workflow files in `.github/workflows/`
1. Analyze each file and identify any action or shared workflow references
1. Check if newer versions are available
1. Update the existing full commit SHA to the latest[^1] version's full commit SHA while preserving the original reference in an inline comment

For shared workflows, it converts references like `uses: owner/.github/.github/workflows/file.yml@tag` to use the corresponding SHA while keeping the original tag as a comment.

### Processing a Single File

Use the `-f` or `--file` flag to process one file, wherever it is. It doesn't have to be in a `.github/` directory, or in the current directory.

> [!IMPORTANT]
> `gh actlock` on its own overwrites the files in `.github/`. With `-f`, it prints the result to stdout and leaves the file alone, unless you add `-w` or `--write`.

```bash
# Print the result
gh actlock -f templates/ci.yml

# Save it to another file
gh actlock -f templates/ci.yml > pinned.yml

# Preview the changes
gh actlock -f templates/ci.yml | diff templates/ci.yml -

# Update to the latest versions, and overwrite the file
gh actlock -u -f templates/ci.yml -w

# Overwrite several files
gh actlock -f templates/ci.yml -f ../other-repo/action.yml -w
```

> [!WARNING]
> Don't redirect the output to the file you are processing. With `gh actlock -f ci.yml > ci.yml`, your shell empties `ci.yml` before `actlock` can read it. Use `gh actlock -f ci.yml -w` instead.

- Only the YAML is written to stdout. Messages go to stderr, so they don't end up in a pipe or a redirected file.
- If there is nothing to change, the whole file is still printed.
- If the file can't be read or isn't valid YAML, nothing is printed and the exit code is `1`. With `-w`, any other files are still processed.
- If a single reference can't be resolved, such as a tag that doesn't exist, it is reported and left as it is. The rest of the file is still processed, and the exit code is `0`.
- More than one `-f` requires `-w`, because several files can't be printed as one.
- `-w` requires `-f`. It has no effect on `gh actlock` alone, which always overwrites, so using it there is an error.
- A file name without `-f`, as in `gh actlock ci.yml`, is an error. Nothing is processed.

### Managing Local Cache

The extension maintains a local cache to reduce API calls. You can clear this cache using the `clear` command with the required `-f` or `--force` flag:

> [!NOTE]
> The `-f/--force` flag is required as a safeguard to prevent accidental cache deletion.

```bash
gh actlock clear -f
# or
gh actlock clear --force
```

This will remove the application's cache directory located at:

- **Linux/BSD**: `$XDG_CACHE_HOME/gh-actlock` (typically `~/.cache/gh-actlock`)
- **macOS**: `~/Library/Caches/gh-actlock`
- **Windows**: `%LocalAppData%\gh-actlock` (typically `C:\Users\<username>\AppData\Local\gh-actlock`)

## Limitations

- Only GitHub-hosted actions and shared workflows are pinned (`uses: owner/repo@ref` and `uses: owner/.github/.github/workflows/file.yml@ref`)
- Local actions and Docker actions are skipped
- Requires proper GitHub authentication for higher API rate limits
- Uses the default `yamllint` comment configuration (e.g. two spaces prior to a comment (#), one space after)

## Authentication

> [!TIP]
> For higher REST API rate limits, [create a GitHub token](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens) and set `GITHUB_TOKEN` as an environment variable:

```bash
export GITHUB_TOKEN=your_token_here
gh actlock
```

### Upgrade `gh actlock`

```bash
gh ext upgrade actlock
```

### A Note About Latest

When passing the `-u/--update` flag, "latest" means the _highest full version_ (for example `v4.1.2`) among a repository's recent releases, not the release a maintainer has [set as latest](https://docs.github.com/en/repositories/releasing-projects-on-github/managing-releases-in-a-repository?tool=webui). That label can be put on any release, such as a backport to an older major version or, in the case of `github/codeql-action`, a separate `codeql-bundle-*` release. Pre-releases are skipped, and so are floating tags like `v4`, which point to a different commit after each release.

If no release has a full version, `actlock` looks for one among the repository's tags. If there isn't one there either, it falls back to the release [set as latest](https://docs.github.com/en/rest/releases/releases?apiVersion=2022-11-28#get-the-latest-release)[^2], and then to the first tag GitHub returns.

## Examples

### Pinning Actions Example

Before:

```yaml
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v3
```

After:

```yaml
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@a81bbbf8298c0fa03ea29cdc473d45769f953675  # v4
      - uses: actions/setup-node@5e21ff4d9bc1a8cf6de233a3057d20ec6b3fb69d  # v3
```

#### Pinning Shared Workflows Example

Before:

```yaml
name: Tools - Check
on:
  pull_request:
    branches:
      - "main"
    paths:
      - "**.go"
      - "**.mod"
      - "**.sum"
      - ".goreleaser.yaml"
concurrency:
  group: ${{ github.workflow }}-${{ github.ref_name }}
  cancel-in-progress: true
permissions:
  contents: read
jobs:
  goreleaser-check-reusable:
    uses: esacteksab/.github/.github/workflows/tools.yml@0.5.3
```

After:

```yaml
name: Tools - Check
on:
  pull_request:
    branches:
      - "main"
    paths:
      - "**.go"
      - "**.mod"
      - "**.sum"
      - ".goreleaser.yaml"
concurrency:
  group: ${{ github.workflow }}-${{ github.ref_name }}
  cancel-in-progress: true
permissions:
  contents: read
jobs:
  goreleaser-check-reusable:
    uses: esacteksab/.github/.github/workflows/tools.yml@7da1f735f5f18ecf049b40ab75503b1191756456  # 0.5.3
```

## Keeping Pinned Actions Updated

You can keep your pinned actions up-to-date using:

- [GitHub Dependabot](https://docs.github.com/en/code-security/dependabot/working-with-dependabot/keeping-your-actions-up-to-date-with-dependabot) - Native GitHub solution for automated updates
- [Renovate](https://docs.renovatebot.com/modules/manager/github-actions/) - Third-party solution with advanced configuration options

These tools will automatically create pull requests to update your pinned SHAs when new versions of actions are released.

## Troubleshooting

`actlock` supports an environment variable `ACTLOCK_DEBUG` being set to `"true"`, `"TRUE"`, `"True"`, or `"1"` to enable verbose logging. Ideally this verbose logging can help you diagnose and understand why something isn't working as expected. If you believe you found a bug, please open an issue. Thank you!

## License

MIT Licensed

## Contributing

Contributions welcome! Please feel free to submit a pull request.

### Similar Tools

I built `actlock` because I was manually pinning actions often, and each time I did, I told myself "One day, I will automate this.". The curse of knowing a how to write code, but not to see if someone else already did it, I didn't think to see if there was an existing tool. Only when trying to figure out what to call the tool, did I find a bunch of others. `actlock` may not be the right tool for you, but it doesn't mean that you shouldn't pin your actions to a SHA. These other tools do that (and maybe more!), I have no experience with them, so your mileage my vary.

- [pinact](https://github.com/suzuki-shunsuke/pinact)
- [ratchet](https://github.com/sethvargo/ratchet)
- [pinata](https://github.com/caarlos0/pinata)

## Development

### Update Go Version References

Use the Make target below to update all existing Go version references in this repository and refresh the Docker base image digest pin:

```bash
make update-go-version GO_VERSION=1.25.10
# also supported:
# make update-go-version version=1.25.10
```

This updates:

1. `go.mod`
1. `go.tool.mod`
1. `.golangci.yaml`
1. `.mise.toml` (`[tools].go`)
1. `Dockerfile` first `FROM` image by discovering the latest available Docker Hub dated tag for the requested Go version (for example `1.25.10-2026-05-08`) and resolving a fresh `sha256` digest

[^1]: See [Latest](#a-note-about-latest)

[^2]: [GitHub Docs | Linking to releases](https://docs.github.com/en/repositories/releasing-projects-on-github/linking-to-releases#linking-to-the-latest-release)
