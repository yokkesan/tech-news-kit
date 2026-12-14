#!/usr/bin/env bash
set -euo pipefail

cli=${1:?Pass the absolute path to the built tech-news CLI}
execution_ref=refs/heads/report-submissions
main_ref=refs/heads/main

if [[ -n "$(git status --porcelain)" ]]; then
  echo 'Start with a clean checkout of main.' >&2
  exit 1
fi
refs=$(git ls-remote --heads origin "$main_ref" "$execution_ref")
remote_main=
incoming=
while read -r id ref; do
  case "$ref" in
    "$main_ref") remote_main=$id ;;
    "$execution_ref") incoming=$id ;;
  esac
done <<< "$refs"
if [[ -z "$incoming" ]]; then
  echo 'The execution branch does not exist yet.'
  exit 0
fi
main=$(git rev-parse HEAD)
if [[ "$main" != "$remote_main" || ! "$incoming" =~ ^[0-9a-f]{40}$ ]]; then
  echo 'Start with the latest main and a valid execution branch tip.' >&2
  exit 1
fi
git fetch --no-tags --no-recurse-submodules origin "$incoming"
common=$(git merge-base "$main" "$incoming")

# A report-only commit records the execution tip without adding its history to main.
previous=$(git log -1 --first-parent --grep='^Tech-News-Execution-Tip: [0-9a-f]\{40\}$' \
  --format='%H %(trailers:key=Tech-News-Execution-Tip,valueonly)' "$main")
base=$common
if [[ -n "$previous" ]]; then
  read -r imported tip extra <<< "$previous"
  if [[ ! "$imported" =~ ^[0-9a-f]{40}$ || ! "$tip" =~ ^[0-9a-f]{40}$ || -n "$extra" ]] ||
    ! git merge-base --is-ancestor "$tip" "$incoming"; then
    echo 'The execution history no longer contains the last imported tip.' >&2
    exit 1
  fi
  # A sync from main after the last import gives both branches a newer common base.
  if ! git merge-base --is-ancestor "$imported" "$common"; then
    base=$tip
  fi
fi

"$cli" validate-report-merge --base "$base" --tree "$incoming" --reports-only
patch=$(mktemp)
applied=false
cleanup() {
  rm -f -- "$patch"
  if [[ "$applied" == true ]]; then
    git reset --hard "$main" >/dev/null
  fi
}
trap cleanup EXIT
git diff --no-color --no-ext-diff --no-textconv --no-renames --binary --full-index "$base" "$incoming" -- reports > "$patch"
if [[ ! -s "$patch" ]]; then
  echo 'No report changes to merge.'
  exit 0
fi

applied=true
if ! git apply --3way --index "$patch"; then
  echo 'Report merge failed. Resolve the conflict on the execution branch before rerunning.' >&2
  exit 1
fi
"$cli" validate-report-merge --base "$main" --tree "$(git write-tree)"
git -c core.hooksPath=/dev/null commit --allow-empty -m '[automated] Merge reports from the execution branch' \
  -m "Tech-News-Execution-Tip: $incoming"
if ! git push origin "HEAD:$main_ref"; then
  echo 'main was not updated. Check permissions or retry with the latest main.' >&2
  exit 1
fi
applied=false
