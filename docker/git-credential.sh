#!/bin/sh
set -eu
[ "${1:-}" = get ] || exit 0
protocol=
host=
while IFS='=' read -r key value && [ -n "$key" ]; do
    case "$key" in
        protocol) protocol=$value ;;
        host) host=$value ;;
    esac
done
[ "$protocol" = https ] && [ "$host" = github.com ] || exit 0
printf 'username=x-access-token\npassword='
cat /run/secrets/github_token
printf '\n\n'
