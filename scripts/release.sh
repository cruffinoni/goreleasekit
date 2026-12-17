#!/usr/bin/env bash
# goreleasekit release script.
#
# Tags and pushes a release only when the commit is ready: the working tree is
# clean, HEAD is on the release branch and equals its remote, the CI workflow
# succeeded for HEAD, and neither a tag nor a release exists for the version.
# It then creates an annotated tag on HEAD and pushes only that tag.
#
# Copy this file into your repository (like install.sh). Requires git, gh
# (authenticated) and jq. Usage:
#
#   scripts/release.sh [--branch NAME] [--remote NAME] [--ci-workflow FILE] vX.Y.Z[-PRERELEASE]
#
# Options (environment variable in parentheses):
#   --branch NAME       release branch         (GORELEASEKIT_BRANCH, master)
#   --remote NAME       git remote             (GORELEASEKIT_REMOTE, origin)
#   --ci-workflow FILE  CI workflow file name  (GORELEASEKIT_CI_WORKFLOW, ci.yml)
#   GITHUB_REPOSITORY   OWNER/NAME; default: the repository gh resolves.
#
# Keep the options in line with the release-branch and ci-workflow inputs of
# the release workflow, which enforces the same checks again on the tag push.
set -euo pipefail

# Keep in sync with semver.Pattern; a Go test enforces it.
SEMVER_PATTERN='^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-((0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?$'

BRANCH="${GORELEASEKIT_BRANCH:-master}"
REMOTE="${GORELEASEKIT_REMOTE:-origin}"
WORKFLOW="${GORELEASEKIT_CI_WORKFLOW:-ci.yml}"
VERSION=""

die() {
  echo "release: $1" >&2
  exit 1
}

usage() {
  echo "usage: ${0##*/} [--branch NAME] [--remote NAME] [--ci-workflow FILE] VERSION" >&2
  exit 2
}

while (($#)); do
  case "$1" in
    --branch) (($# >= 2)) || usage; BRANCH="$2"; shift 2 ;;
    --remote) (($# >= 2)) || usage; REMOTE="$2"; shift 2 ;;
    --ci-workflow) (($# >= 2)) || usage; WORKFLOW="$2"; shift 2 ;;
    -h | --help) usage ;;
    -*) usage ;;
    *)
      [[ -z "$VERSION" ]] || usage
      VERSION="$1"
      shift
      ;;
  esac
done
[[ -n "$VERSION" ]] || usage

if [[ "$VERSION" != v* || ! "$VERSION" =~ $SEMVER_PATTERN ]]; then
  die "$VERSION is not a valid release version (vMAJOR.MINOR.PATCH[-PRERELEASE], no build metadata)"
fi

if [[ -n "$(git status --porcelain)" ]]; then
  die "the working tree is not clean; commit, stash or remove your changes first"
fi

current="$(git symbolic-ref --quiet --short HEAD || true)"
if [[ "$current" != "$BRANCH" ]]; then
  die "HEAD is on '${current:-a detached HEAD}', not the release branch '$BRANCH'"
fi

git fetch --quiet --no-tags "$REMOTE" "+refs/heads/${BRANCH}:refs/remotes/${REMOTE}/${BRANCH}" ||
  die "cannot fetch $BRANCH from $REMOTE"
SHA="$(git rev-parse HEAD)"
remote_sha="$(git rev-parse "refs/remotes/${REMOTE}/${BRANCH}")"
if [[ "$SHA" != "$remote_sha" ]]; then
  if git merge-base --is-ancestor "$SHA" "$remote_sha"; then
    die "$BRANCH is behind $REMOTE/$BRANCH; pull first"
  elif git merge-base --is-ancestor "$remote_sha" "$SHA"; then
    die "$BRANCH has commits that are not on $REMOTE/$BRANCH; push them and wait for CI"
  fi
  die "$BRANCH has diverged from $REMOTE/$BRANCH"
fi

if git rev-parse --quiet --verify "refs/tags/${VERSION}" > /dev/null; then
  die "tag $VERSION already exists locally"
fi
if [[ -n "$(git ls-remote --tags "$REMOTE" "refs/tags/${VERSION}")" ]]; then
  die "tag $VERSION already exists on $REMOTE"
fi

GITHUB_REPOSITORY="${GITHUB_REPOSITORY:-$(gh repo view --json nameWithOwner --jq .nameWithOwner)}"
if gh release view "$VERSION" --repo "$GITHUB_REPOSITORY" > /dev/null 2>&1; then
  die "a release for $VERSION already exists"
fi

# The most recent run for this exact commit decides.
# goreleasekit:begin-ci-query
run="$(gh api "repos/${GITHUB_REPOSITORY}/actions/workflows/${WORKFLOW}/runs?head_sha=${SHA}&per_page=100" \
  --jq '[.workflow_runs[] | select(.event != "pull_request")] | sort_by(.created_at) | last | if . == null then "" else "\(.status)|\(.conclusion // "")|\(.html_url)" end')"
# goreleasekit:end-ci-query
IFS='|' read -r status conclusion url <<< "$run" || true
if [[ "${status:-}" != completed ]]; then
  die "CI workflow $WORKFLOW has not finished for $SHA (status: ${status:-not started}); wait for it, then retry"
fi
if [[ "$conclusion" != success ]]; then
  die "CI workflow $WORKFLOW concluded '$conclusion' for $SHA: $url"
fi
echo "CI succeeded: $url"

git tag -a "$VERSION" -m "$VERSION" "$SHA"
git push "$REMOTE" "refs/tags/${VERSION}"
echo "Pushed $VERSION; the release workflow takes over from here."
