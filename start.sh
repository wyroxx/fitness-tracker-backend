#!/bin/sh
set -eu
cd "$(dirname "$0")"

if [ ! -e .env ]; then
    access_secret=$(openssl rand -hex 32)
    refresh_secret=$(openssl rand -hex 32)
    (
        umask 077
        set -C
        sed -e "s/^ACCESS_SECRET=$/ACCESS_SECRET=$access_secret/" \
            -e "s/^REFRESH_SECRET=$/REFRESH_SECRET=$refresh_secret/" .env.example > .env
    )
fi

exec docker compose up -d --build
