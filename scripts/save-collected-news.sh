#!/usr/bin/env bash
set -euo pipefail

cli=${1:?Pass the absolute path to the built tech-news CLI}
input=${2:?Pass the downloaded artifact directory}

data_ref=refs/heads/$("$cli" data-branch)
summary_ref=refs/heads/${DEFAULT_BRANCH:?Pass the default branch name}
git check-ref-format "$data_ref"
git check-ref-format "$summary_ref"
if [[ "$data_ref" == "$summary_ref" ]]; then
  echo 'Use a separate branch for the full collection data.' >&2
  exit 1
fi

scratch=$(mktemp -d)
data="$scratch/data"
summary="$scratch/summary"
cleanup_worktrees() {
  if [[ -e "$data/.git" ]]; then
    git worktree remove --force "$data"
  fi
  if [[ -e "$summary/.git" ]]; then
    git worktree remove --force "$summary"
  fi
}
trap 'cleanup_worktrees; rmdir "$scratch"' EXIT

save_attempt() {
  local data_base=$1 summary_base=$2 status=0 file
  git worktree add --quiet --detach "$data" "$data_base"
  git worktree add --quiet --detach "$summary" "$summary_base"
  file=$("$cli" save-batch --input-dir "$input" --output-dir "$data/data" --summary-dir "$summary/summaries") || status=$?
  if [[ "$status" != 0 && "$status" != 3 ]]; then
    exit "$status"
  fi
  if [[ ! "$file" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}\.json$ ]]; then
    echo 'The save command did not return a valid date filename.' >&2
    exit 1
  fi

  git -C "$data" add -- "data/$file"
  git -C "$summary" add -- "summaries/$file"
  local -a refspecs=()
  if ! git -C "$data" diff --cached --quiet; then
    GIT_AUTHOR_NAME="$GIT_COMMITTER_NAME" GIT_AUTHOR_EMAIL="$GIT_COMMITTER_EMAIL" \
      git -C "$data" commit -m "[automated] Collect tech news for ${file%.json}"
    refspecs+=("$(git -C "$data" rev-parse HEAD):$data_ref")
  fi
  if ! git -C "$summary" diff --cached --quiet; then
    if [[ ! "${SUMMARY_AUTHOR_EMAIL:-}" =~ ^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z0-9]+$ ]]; then
      echo 'Set TECH_NEWS_COMMIT_EMAIL to a GitHub account email or GitHub noreply address.' >&2
      exit 1
    fi
    GIT_AUTHOR_NAME="$SUMMARY_AUTHOR_NAME" GIT_AUTHOR_EMAIL="$SUMMARY_AUTHOR_EMAIL" \
      git -C "$summary" commit -m "[automated] Summarize tech news for ${file%.json}"
    refspecs+=("$(git -C "$summary" rev-parse HEAD):$summary_ref")
  fi
  if [[ -n "${refspecs[*]:-}" ]]; then
    if ! git push --atomic origin "${refspecs[@]}"; then
      push_failed=true
      return
    fi
  else
    echo 'The collection results are unchanged.'
  fi
  if [[ "$status" == 3 ]]; then
    echo 'All sources failed. The fetch status was recorded in the daily JSON and summary.' >&2
    exit 3
  fi
}

data_tip=refs/tech-news-save/data
summary_tip=refs/tech-news-save/summary
for run in 1 2 3; do
  git fetch --no-tags --no-recurse-submodules origin "$data_ref:$data_tip" "$summary_ref:$summary_tip"
  data_base=$(git rev-parse "$data_tip")
  summary_base=$(git rev-parse "$summary_tip")
  push_failed=false
  save_attempt "$data_base" "$summary_base"
  if [[ "$push_failed" == false ]]; then
    exit 0
  fi
  cleanup_worktrees
  remote_tips=$(git ls-remote --heads origin "$data_ref" "$summary_ref")
  if grep -Fqx "$data_base"$'\t'"$data_ref" <<< "$remote_tips" &&
     grep -Fqx "$summary_base"$'\t'"$summary_ref" <<< "$remote_tips"; then
    echo 'Push failed without a concurrent branch update. Check branch permissions.' >&2
    exit 1
  fi
  echo "A branch advanced while saving collection results (attempt $run of 3)." >&2
done
echo 'Could not save collection results after three attempts.' >&2
exit 1
