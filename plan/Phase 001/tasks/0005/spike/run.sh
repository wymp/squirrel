#!/usr/bin/env bash
# Sets up and starts spike 0005: a Syncthing home with a GUI user and password (never used by people) and a random
# API key, framing allowed, and the session cookie scoped to /syncthing/.
set -euo pipefail
cd "$(dirname "$0")"
docker compose down -v >/dev/null 2>&1 || true
rm -rf st-home && mkdir st-home
export ST_APIKEY="$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 32)"
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD/st-home:/h" --entrypoint syncthing syncthing/syncthing:latest \
  generate --home /h --gui-user squirrel --gui-password "$(head -c 24 /dev/urandom | base64)" >/dev/null 2>&1
sed -i "s#<apikey>.*</apikey>#<apikey>${ST_APIKEY}</apikey>#; s#<sessionCookiePath>/</sessionCookiePath>#<sessionCookiePath>/syncthing/</sessionCookiePath>#" st-home/config.xml
sed -i "s#<theme>default</theme>#<theme>default</theme><insecureAllowFrameLoading>${FRAME:-true}</insecureAllowFrameLoading>#" st-home/config.xml
echo "ST_APIKEY=${ST_APIKEY}" > .env
docker compose up -d >/dev/null
echo "started; dashboard at http://127.0.0.1:18080 (password: spike-password)"
