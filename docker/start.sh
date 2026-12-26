#!/bin/sh
set -eu
: "${TECH_NEWS_REPOSITORY:?GitHub SSH URL is required}"
: "${GIT_AUTHOR_NAME:?Git name is required}"
: "${GIT_AUTHOR_EMAIL:?Git email is required}"
export GIT_COMMITTER_NAME="$GIT_AUTHOR_NAME" GIT_COMMITTER_EMAIL="$GIT_AUTHOR_EMAIL"
case "$TECH_NEWS_REPOSITORY" in
    git@github.com:*|ssh://git@github.com/*) ;;
    *)
        echo 'GitHubのSSH URLを指定してください。' >&2
        exit 1 ;;
esac
if ! ssh-keygen -y -P '' -f /run/secrets/github_deploy_key >/dev/null 2>&1; then
    echo 'GitHubのDeploy Keyを読み込めません。専用の秘密鍵とファイル権限を確認してください。' >&2
    exit 1
fi

if ! codex sandbox -- /usr/bin/true; then
    echo 'Codexの読み取り専用サンドボックスを起動できません。' >&2
    exit 1
fi

if [ ! -e /state/repository/.git ]; then
    git clone --branch report-submissions --single-branch -- "$TECH_NEWS_REPOSITORY" /state/repository
fi
if [ "$(git -C /state/repository remote get-url origin)" != "$TECH_NEWS_REPOSITORY" ]; then
    echo '保存済みの実行リポジトリと設定のURLが一致しません。' >&2
    exit 1
fi
exec python3 /opt/tech-news/daily_reports.py \
    --root /state/repository --state /state/scheduler \
    --start-time "${TECH_NEWS_START_TIME:-06:00}" "$@"
