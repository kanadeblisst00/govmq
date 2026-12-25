#!/usr/bin/env bash
set -euo pipefail
[[ "$TARGET_TAG" == v* ]]
git check-ref-format "refs/tags/$TARGET_TAG"
if [ "$EVENT_NAME" = workflow_dispatch ]; then
  git -c credential.helper= \
    -c 'credential.helper=!f() { printf "%s\n" "username=x-access-token" "password=$GITEA_TOKEN"; }; f' \
    fetch --no-tags --depth=1 origin "refs/tags/$TARGET_TAG"
  revision="$(git rev-parse 'FETCH_HEAD^{commit}')"
  git checkout --force --detach "$revision"
  git clean -ffdx
fi
echo "revision=$(git rev-parse HEAD)" >> "$GITEA_OUTPUT"
