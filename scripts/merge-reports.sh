#!/usr/bin/env bash
set -euo pipefail

cli=${1:?Pass the absolute path to the built tech-news CLI}
report_ref=refs/heads/report-submissions
main_ref=refs/heads/main

pending=$(git ls-remote --heads origin "$report_ref")
if [[ -z "$pending" ]]; then
  echo 'No reports have been submitted.'
  exit 0
fi
read -r incoming ref <<< "$pending"
if [[ ! "$incoming" =~ ^[0-9a-f]{40}$ || "$ref" != "$report_ref" ]]; then
  echo 'Could not determine a single report branch tip.' >&2
  exit 1
fi
git fetch --no-tags --no-recurse-submodules origin "$incoming"
main=$(git rev-parse HEAD)
if git merge-base --is-ancestor "$incoming" "$main"; then
  echo 'All submitted reports are already merged.'
  exit 0
fi

# Check every incoming commit, including changes later reverted on the branch.
commits=$(git rev-list "$main..$incoming")
while IFS= read -r commit; do
  parents=$(git show -s --format=%P "$commit")
  if [[ ! "$parents" =~ ^[0-9a-f]{40}$ ]]; then
    echo 'The submission branch contains a commit without a single parent.' >&2
    exit 1
  fi
  "$cli" validate-report-merge --base "$parents" --tree "$commit"
done <<< "$commits"

if ! git -c core.hooksPath=/dev/null merge --no-ff --no-commit "$incoming"; then
  git merge --abort || true
  echo 'Merge failed. Review and resolve the submission branch before rerunning.' >&2
  exit 1
fi
trap 'git merge --abort >/dev/null 2>&1 || true' EXIT
"$cli" validate-report-merge --base "$main" --tree "$(git write-tree)"
git -c core.hooksPath=/dev/null commit -m '[automated] Merge submitted tech news reports'
if ! git push origin "HEAD:$main_ref"; then
  echo 'main was not updated. Check permissions or retry with the latest main.' >&2
  exit 1
fi
