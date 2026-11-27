#!/usr/bin/env bash
set -euo pipefail

channel=${1:?expected testing or production}

push_image() {
  local repo=$1 suffix=$2
  local args=("DOCKER_IMAGE_REPO=$repo" "DOCKERFILE_SUFFIX=$suffix")
  if [[ $channel == testing ]]; then
    make build_dca_image_test "${args[@]}" DOCKER_BUILDX_CACHE_REPO="${repo}-build-cache"
  else
    make build_dca_image "${args[@]}"
  fi
}

release_brand() {
  local brand=$1 repo public_repo suffix manifest base_url
  if [[ $brand == guance ]]; then
    repo=pubrepo.guance.com/tools/dca
    public_repo=$repo
    suffix=guance
  else
    repo=pubrepo.guance.com/truewatch/dca
    public_repo=pubrepo.truewatch.com/truewatch/dca
    suffix=tw
  fi

  # Rebuild each brand's assets in dist, reusing the npm dependencies.
  make clean
  make --assume-old=dca_web_deps build_dca BRAND="$brand"
  if [[ $channel == production ]]; then
    base_url="https://${OSS_BUCKET}.${OSS_HOST}/${OSS_PATH}"
    for manifest in dca.yaml "dca-${DCA_VERSION}.yaml"; do
      curl --fail --silent --show-error --retry 3 "$base_url/$manifest" | grep -F "$public_repo:$DCA_VERSION"
    done
  fi
  push_image "$repo" "$suffix"
  if [[ $brand == guance ]]; then
    push_image "${repo}-uos" uos
  fi
}

case "$channel" in
  testing)
    DCA_VERSION=$DCA_CI_TESTING_VERSION
    if [[ ! $DCA_VERSION =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$ ]]; then
      printf 'Testing branch "%s" produces an invalid Docker image tag: %s\n' "$CI_COMMIT_BRANCH" "$DCA_VERSION" >&2
      exit 1
    fi
    export DCA_VERSION
    export OSS_HOST="$OSS_HOST_TESTING" OSS_BUCKET="$OSS_BUCKET_TESTING"
    export OSS_ACCESS_KEY="$OSS_ACCESS_KEY_TESTING" OSS_SECRET_KEY="$OSS_SECRET_KEY_TESTING"
    export OSS_PATH=dca
    ;;
  production)
    export DCA_VERSION="$DCA_CI_VERSION" OSS_PATH=datakit/dca
    export OSS_HOST="$OSS_HOST_PROD" OSS_BUCKET="$OSS_BUCKET_PROD"
    export OSS_ACCESS_KEY="$OSS_ACCESS_KEY_PROD" OSS_SECRET_KEY="$OSS_SECRET_KEY_PROD"
    ;;
  *)
    echo "Unknown DCA release channel: $channel" >&2
    exit 1
    ;;
esac

make dca_web_deps
release_brand guance

if [[ $channel == testing ]]; then
  export OSS_PATH=dca-tw
else
  export OSS_HOST="$OSS_HOST_TW" OSS_BUCKET="$OSS_BUCKET_TW"
  export OSS_ACCESS_KEY="$OSS_ACCESS_KEY_TW" OSS_SECRET_KEY="$OSS_SECRET_KEY_TW"
fi
release_brand truewatch
